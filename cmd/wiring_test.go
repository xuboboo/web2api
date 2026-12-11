package cmd

// 契约 A/B integration tests through the real assembly (mountPlatformAndPanel):
// cooldown management endpoints, the cooldown interception on both data paths,
// the playground mount, the optional data-plane auth switch and the raw-mode
// CheckIndexed implementation. All offline (mock engines, no network).

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/xuboboo/web2api/core"
	"github.com/xuboboo/web2api/platform"
	"golang.org/x/time/rate"
)

// countingEngineMock implements core.SearchEngine + core.IndexChecker with hit
// counters so "zero engine contact during cooldown" is observable.
type countingEngineMock struct {
	name string
	// checkFn controls CheckIndexed; nil answers "self hit".
	checkFn func(ctx context.Context, targetURL string) ([]core.SearchResult, error)

	mu         sync.Mutex
	searchHits int
	checkHits  int
}

func (m *countingEngineMock) Name() string                  { return m.name }
func (m *countingEngineMock) IsInitialized() bool           { return true }
func (m *countingEngineMock) GetRateLimiter() *rate.Limiter { return rate.NewLimiter(rate.Inf, 1) }

func (m *countingEngineMock) Search(_ context.Context, _ core.Query) ([]core.SearchResult, error) {
	m.mu.Lock()
	m.searchHits++
	m.mu.Unlock()
	return []core.SearchResult{{Rank: 1, URL: "https://example.com/serp", Title: "serp"}}, nil
}

func (m *countingEngineMock) CheckIndexed(_ context.Context, targetURL string, _ core.Query) ([]core.SearchResult, error) {
	m.mu.Lock()
	m.checkHits++
	m.mu.Unlock()
	if m.checkFn != nil {
		return m.checkFn(context.Background(), targetURL)
	}
	return []core.SearchResult{{Rank: 1, URL: targetURL, Title: "self"}}, nil
}

func (m *countingEngineMock) hits() (int, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.searchHits, m.checkHits
}

// assembleCooldownTest builds the platform assembly over two counting engines
// with the security node configured the way serve() does it.
func assembleCooldownTest(t *testing.T) (*core.Server, *countingEngineMock, *countingEngineMock) {
	t.Helper()

	previous := config
	t.Cleanup(func() { config = previous })

	config.Platform.Enabled = true
	config.Platform.DataDir = t.TempDir()
	config.Platform.AdminUsername = "admin"
	config.Platform.AdminPassword = ("admin" + "123")
	config.Platform.JWTExpireHours = 24
	config.Platform.UsageRetentionDays = 30
	config.Server.Host = "127.0.0.1"
	config.Server.Port = 7000
	config.Security = platform.SecurityConfig{
		AdminRatePerMinute: 60,
		LoginLockout:       platform.LoginLockoutConfig{Fails: 5, Minutes: 15},
	}
	config.Stability = core.DefaultStabilityConfig()

	baidu := &countingEngineMock{name: "baidu"}
	sogou := &countingEngineMock{name: "sogou"}
	serv := core.NewServerWithOptions("127.0.0.1", 7000, core.DefaultServerOptions(), baidu, sogou)

	closePlat, err := mountPlatformAndPanel(serv)
	if err != nil {
		t.Fatalf("mount platform: %v", err)
	}
	t.Cleanup(func() {
		if closePlat != nil {
			_ = closePlat()
		}
	})
	return serv, baidu, sogou
}

func TestCooldownManagementThroughAssembly(t *testing.T) {
	serv, baidu, sogou := assembleCooldownTest(t)
	app := serv.FiberApp()
	token := adminLoginToken(t, app)

	// ---- force cooldown (维护窗口) ------------------------------------------
	status, body := platformRequest(t, app, http.MethodPost, core.BasePath+"/api/engines/baidu/cooldown/force",
		`{"minutes":30}`, map[string]string{"Authorization": "Bearer " + token})
	if status != http.StatusOK || !strings.Contains(body, `"ok":true`) || !strings.Contains(body, `"engine":"baidu"`) {
		t.Fatalf("force: status=%d body=%s", status, body)
	}

	// ---- /api/engines carries the extended fields ---------------------------
	status, body = platformRequest(t, app, http.MethodGet, core.BasePath+"/api/engines", "",
		map[string]string{"Authorization": "Bearer " + token})
	if status != http.StatusOK {
		t.Fatalf("engines: status=%d body=%s", status, body)
	}
	var enginesPayload struct {
		Engines []struct {
			Engine            string  `json:"engine"`
			State             string  `json:"state"`
			Until             *string `json:"until"`
			Reason            string  `json:"reason"`
			ConsecutiveBlocks int     `json:"consecutive_blocks"`
			LastErrorAt       *string `json:"last_error_at"`
		} `json:"engines"`
	}
	if err := json.Unmarshal([]byte(body), &enginesPayload); err != nil {
		t.Fatalf("decode engines: %v\n%s", err, body)
	}
	var baiduEntry *struct {
		Engine            string  `json:"engine"`
		State             string  `json:"state"`
		Until             *string `json:"until"`
		Reason            string  `json:"reason"`
		ConsecutiveBlocks int     `json:"consecutive_blocks"`
		LastErrorAt       *string `json:"last_error_at"`
	}
	for i := range enginesPayload.Engines {
		if enginesPayload.Engines[i].Engine == "baidu" {
			baiduEntry = &enginesPayload.Engines[i]
		}
	}
	if baiduEntry == nil {
		t.Fatalf("baidu entry missing: %s", body)
	}
	if baiduEntry.State != "cooldown" || baiduEntry.Reason != "FORCED" || baiduEntry.Until == nil {
		t.Fatalf("baidu entry wrong: %+v", baiduEntry)
	}

	// ---- dedicated search fails fast, zero engine contact -------------------
	status, body = platformRequest(t, app, http.MethodGet, core.BasePath+"/baidu/search?text=golang", "", nil)
	if status != http.StatusServiceUnavailable || !strings.Contains(body, `"engine_cooldown"`) {
		t.Fatalf("cooled search: status=%d body=%s", status, body)
	}
	searchHits, _ := baidu.hits()
	if searchHits != 0 {
		t.Fatalf("engine touched while cooling: %d hits", searchHits)
	}

	// ---- batch paths --------------------------------------------------------
	// engines=[baidu] alone → whole-request 503.
	status, body = platformRequest(t, app, http.MethodGet,
		core.BasePath+"/v1/index/check?url=https://a.example.com/one&engines=baidu", "",
		map[string]string{"X-API-Key": "unused" + "-without-auth"}) // will 401 — see below
	if status != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing key first: status=%d body=%s", status, body)
	}

	// Create a real key to exercise the data paths.
	key, _ := createKey(t, app, token, "cooldown-it", 0)

	status, body = platformRequest(t, app, http.MethodGet,
		core.BasePath+"/v1/index/check?url=https://a.example.com/one&engines=baidu", "",
		map[string]string{"X-API-Key": key})
	if status != http.StatusServiceUnavailable || !strings.Contains(body, `"engine_cooldown"`) {
		t.Fatalf("all-cooldown batch: status=%d body=%s", status, body)
	}

	// engines=[baidu,sogou] → 200; baidu unit answers engine_cooldown, sogou judges.
	status, body = platformRequest(t, app, http.MethodGet,
		core.BasePath+"/v1/index/check?url=https://a.example.com/one&engines=baidu,sogou", "",
		map[string]string{"X-API-Key": key})
	if status != http.StatusOK {
		t.Fatalf("mixed batch: status=%d body=%s", status, body)
	}
	var mixed struct {
		Meta struct {
			EnginesCooldown []struct {
				Engine string `json:"engine"`
				Until  string `json:"until"`
				Reason string `json:"reason"`
			} `json:"engines_cooldown"`
		} `json:"meta"`
		Results []struct {
			Engines map[string]struct {
				Indexed bool `json:"indexed"`
				Error   *struct {
					Code              string `json:"code"`
					RetryAfterSeconds int    `json:"retry_after_seconds"`
				} `json:"error"`
			} `json:"engines"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(body), &mixed); err != nil {
		t.Fatalf("decode mixed: %v\n%s", err, body)
	}
	if len(mixed.Meta.EnginesCooldown) != 1 || mixed.Meta.EnginesCooldown[0].Engine != "baidu" {
		t.Fatalf("meta.engines_cooldown: %+v", mixed.Meta.EnginesCooldown)
	}
	if mixed.Results[0].Engines["baidu"].Error == nil || mixed.Results[0].Engines["baidu"].Error.Code != "engine_cooldown" {
		t.Fatalf("baidu unit: %+v", mixed.Results[0].Engines["baidu"])
	}
	if !mixed.Results[0].Engines["sogou"].Indexed {
		t.Fatalf("sogou unit: %+v", mixed.Results[0].Engines["sogou"])
	}
	_, checkHits := baidu.hits()
	if checkHits != 0 {
		t.Fatalf("cooling engine touched in mixed batch: %d check hits", checkHits)
	}

	// ---- reset recovers -----------------------------------------------------
	status, body = platformRequest(t, app, http.MethodPost, core.BasePath+"/api/engines/baidu/cooldown/reset",
		"", map[string]string{"Authorization": "Bearer " + token})
	if status != http.StatusOK || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("reset: status=%d body=%s", status, body)
	}
	status, body = platformRequest(t, app, http.MethodGet,
		core.BasePath+"/v1/index/check?url=https://a.example.com/one&engines=baidu", "",
		map[string]string{"X-API-Key": key})
	if status != http.StatusOK || !strings.Contains(body, `"indexed":true`) {
		t.Fatalf("post-reset check: status=%d body=%s", status, body)
	}
	if _, checkHits := baidu.hits(); checkHits != 1 {
		t.Fatalf("post-reset check hits=%d, want 1", checkHits)
	}
	_ = sogou
}

func TestPlaygroundCheckMatchesIndexCheckShape(t *testing.T) {
	serv, _, _ := assembleCooldownTest(t)
	app := serv.FiberApp()
	token := adminLoginToken(t, app)
	key, _ := createKey(t, app, token, "pg", 0)

	// Same request through both mounts must produce the same structure.
	statusPublic, bodyPublic := platformRequest(t, app, http.MethodPost, core.BasePath+"/v1/index/check",
		`{"urls":["https://a.example.com/one"],"engines":["baidu"]}`, map[string]string{"X-API-Key": key})
	statusPanel, bodyPanel := platformRequest(t, app, http.MethodPost, core.BasePath+"/api/playground/check",
		`{"urls":["https://a.example.com/one"],"engines":["baidu"]}`, map[string]string{"Authorization": "Bearer " + token})

	if statusPublic != http.StatusOK || statusPanel != http.StatusOK {
		t.Fatalf("statuses: public=%d playground=%d\n%s\n%s", statusPublic, statusPanel, bodyPublic, bodyPanel)
	}
	var pub, panel struct {
		ID        string `json:"id"`
		CreatedAt string `json:"created_at"`
		Results   []struct {
			URL     string `json:"url"`
			Engines map[string]struct {
				Indexed bool `json:"indexed"`
			} `json:"engines"`
		} `json:"results"`
		Meta struct {
			RequestID string `json:"request_id"`
			Units     int    `json:"units"`
		} `json:"meta"`
	}
	if err := json.Unmarshal([]byte(bodyPublic), &pub); err != nil {
		t.Fatalf("decode public: %v\n%s", err, bodyPublic)
	}
	if err := json.Unmarshal([]byte(bodyPanel), &panel); err != nil {
		t.Fatalf("decode playground: %v\n%s", err, bodyPanel)
	}
	if panel.Meta.Units != pub.Meta.Units || len(panel.Results) != len(pub.Results) {
		t.Fatalf("playground shape diverged: public=%+v playground=%+v", pub, panel)
	}
	if panel.Results[0].Engines["baidu"].Indexed != pub.Results[0].Engines["baidu"].Indexed {
		t.Fatalf("playground verdict diverged: %s vs %s", bodyPublic, bodyPanel)
	}

	// Playground is JWT-guarded: no token → 401.
	status, body := platformRequest(t, app, http.MethodPost, core.BasePath+"/api/playground/check",
		`{"urls":["https://a.example.com/one"]}`, nil)
	if status != http.StatusUnauthorized || !strings.Contains(body, `"unauthorized"`) {
		t.Fatalf("playground without token: status=%d body=%s", status, body)
	}
}

func TestParserFailureKeepsHealthyIndexUnitAndBilling(t *testing.T) {
	serv, _, sogou := assembleCooldownTest(t)
	sogou.checkFn = func(context.Context, string) ([]core.SearchResult, error) { return nil, core.ErrParser }
	app := serv.FiberApp()
	token := adminLoginToken(t, app)
	key, _ := createKey(t, app, token, "parser-failure", 0)
	keyHeaders := map[string]string{"X-API-Key": key}
	const body = `{"urls":["https://example.test/article/42"],"engines":["baidu","sogou"]}`
	for _, endpoint := range []struct {
		path    string
		headers map[string]string
	}{
		{"/v1/index/check", keyHeaders},
		{"/api/playground/check", map[string]string{"Authorization": "Bearer " + token}},
	} {
		status, payload := platformRequest(t, app, http.MethodPost, core.BasePath+endpoint.path, body, endpoint.headers)
		if status != http.StatusOK {
			t.Fatalf("%s: status=%d body=%s", endpoint.path, status, payload)
		}
		var result core.IndexCheckResponse
		if err := json.Unmarshal([]byte(payload), &result); err != nil || len(result.Results) != 1 {
			t.Fatalf("%s: invalid results: %v, %s", endpoint.path, err, payload)
		}
		outcomes := result.Results[0].Engines
		healthy, healthyErr := outcomes["baidu"].Verdict()
		failed, failedErr := outcomes["sogou"].Verdict()
		if healthyErr != nil || healthy == nil || !healthy.Indexed || failed != nil || failedErr == nil || failedErr.Code != "parser_failure" {
			t.Fatalf("%s: expected one hit and one parser failure: %s", endpoint.path, payload)
		}
	}
	status, payload := platformRequest(t, app, http.MethodGet, core.BasePath+"/v1/quota", "", keyHeaders)
	var quota struct {
		UsedToday int `json:"used_today"`
	}
	if err := json.Unmarshal([]byte(payload), &quota); err != nil || status != http.StatusOK || quota.UsedToday != 1 {
		t.Fatalf("expect just one synchronous unit charged: status=%d body=%s err=%v", status, payload, err)
	}
}

func TestDataPlaneAuthSwitch(t *testing.T) {
	previous := config
	t.Cleanup(func() { config = previous })

	config.Platform.Enabled = true
	config.Platform.DataDir = t.TempDir()
	config.Platform.AdminUsername = "admin"
	config.Platform.AdminPassword = ("admin" + "123")
	config.Platform.JWTExpireHours = 24
	config.Server.Host = "127.0.0.1"
	config.Server.Port = 7000
	config.Security = platform.SecurityConfig{
		AdminRatePerMinute: 60,
		DataPlaneAuth:      true, // ON
		LoginLockout:       platform.LoginLockoutConfig{Fails: 5, Minutes: 15},
	}

	corsCfg := core.DefaultCORSConfig()
	serverOpts := buildServerOptions(corsCfg, core.DefaultProxyConfig())
	serv := core.NewServerWithOptions("127.0.0.1", 7000, serverOpts, &countingEngineMock{name: "baidu"})
	closePlat, err := mountPlatformAndPanel(serv)
	if err != nil {
		t.Fatalf("mount: %v", err)
	}
	defer func() {
		if closePlat != nil {
			_ = closePlat()
		}
	}()
	app := serv.FiberApp()
	token := adminLoginToken(t, app)
	key, _ := createKey(t, app, token, "dp", 0)

	// Without a key the data plane answers 401.
	status, body := platformRequest(t, app, http.MethodGet, core.BasePath+"/baidu/search?text=golang", "", nil)
	if status != http.StatusUnauthorized || !strings.Contains(body, `"unauthorized"`) {
		t.Fatalf("data-plane auth ON without key: status=%d body=%s", status, body)
	}
	status, _ = platformRequest(t, app, http.MethodGet, core.BasePath+"/stats", "", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("stats without key while ON: status=%d", status)
	}

	// With a key the data plane works.
	status, body = platformRequest(t, app, http.MethodGet, core.BasePath+"/baidu/search?text=golang", "",
		map[string]string{"X-API-Key": key})
	if status != http.StatusOK {
		t.Fatalf("data-plane auth ON with key: status=%d body=%s", status, body)
	}

	// Health/ready stay open for orchestrator probes.
	for _, path := range []string{core.BasePath + "/health", core.BasePath + "/ready"} {
		status, _ = platformRequest(t, app, http.MethodGet, path, "", nil)
		if status != http.StatusOK {
			t.Fatalf("%s must stay public: status=%d", path, status)
		}
	}
}

func TestDataPlaneAuthOffByDefault(t *testing.T) {
	serv, _, _ := assembleCooldownTest(t)
	app := serv.FiberApp()

	// The switch defaults to false: identical to the historical behavior.
	status, _ := platformRequest(t, app, http.MethodGet, core.BasePath+"/baidu/search?text=golang", "", nil)
	if status != http.StatusOK {
		t.Fatalf("data-plane auth OFF: status=%d, want 200 (default unchanged)", status)
	}
	status, _ = platformRequest(t, app, http.MethodGet, core.BasePath+"/stats", "", nil)
	if status != http.StatusOK {
		t.Fatalf("stats with auth OFF: status=%d", status)
	}
}

func TestRawEngineCheckIndexedShapes(t *testing.T) {
	// Shape 1: a raw channel exists — the SERP query must be exactly
	// IndexCheckQuery(targetURL, runtime): URL as text, limit 10, features off.
	var captured core.Query
	engine := &rawEngine{
		name: "baidu",
		searchFn: func(ctx context.Context, q core.Query) ([]core.SearchResult, error) {
			captured = q
			return []core.SearchResult{{Rank: 1, URL: "https://a.example.com/one", Title: "self"}}, nil
		},
	}
	results, err := engine.CheckIndexed(context.Background(), "https://a.example.com/one", core.Query{})
	if err != nil {
		t.Fatalf("CheckIndexed: %v", err)
	}
	if len(results) != 1 || results[0].URL != "https://a.example.com/one" {
		t.Fatalf("results: %+v", results)
	}
	if captured.Text != "https://a.example.com/one" || captured.Limit != core.IndexCheckLimit ||
		captured.Features || captured.Filter || captured.Start != 0 {
		t.Fatalf("raw index query wrong: %+v", captured)
	}

	// Shape 2: no raw channel → not_implemented (never a fake verdict).
	engine = &rawEngine{name: "bing"} // resolveEngineSpec("bing") has no rawSearchFn
	if _, err := engine.CheckIndexed(context.Background(), "https://a.example.com/one", core.Query{}); !errors.Is(err, core.ErrNotImplemented) {
		t.Fatalf("expected ErrNotImplemented, got %v", err)
	}
}

// requestWithLocation performs one request and returns status, body and the
// Location header (platformRequest deliberately stays header-blind, so the
// 301 contract gets its own narrow helper).
func requestWithLocation(t *testing.T, app *fiber.App, method, path string) (int, string, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer closeTestResource(t, resp.Body)
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(resp.Body); err != nil {
		t.Fatalf("%s %s: read body: %v", method, path, err)
	}
	return resp.StatusCode, buf.String(), resp.Header.Get("Location")
}

// TestStaticMountContract locks the 三期 static mount layout through the real
// assembly: the marketing site (web/site) at the BasePath root, the admin
// console (web/admin) at BasePath+"/console/", the legacy no-slash console
// bookmark 301-ing to the canonical URL, and the bare root staying empty.
// API/agent-plane routes keep priority by registration order.
func TestStaticMountContract(t *testing.T) {
	serv, _, _ := assembleCooldownTest(t)
	app := serv.FiberApp()

	// 官网: GET /web-tool/ → 200 site index.html (console CTA keyword).
	status, body := platformRequest(t, app, http.MethodGet, core.BasePath+"/", "", nil)
	if status != http.StatusOK || !strings.Contains(body, "进入控制台") {
		t.Fatalf("GET %s/ status=%d (want site index.html), body head=%.120s", core.BasePath, status, body)
	}

	// Legacy bookmark: GET /web-tool/console → 301 Location /web-tool/console/.
	status, body, loc := requestWithLocation(t, app, http.MethodGet, core.BasePath+"/console")
	if status != http.StatusMovedPermanently || loc != core.BasePath+"/console/" {
		t.Fatalf("GET %s/console status=%d location=%q body=%.80s, want 301 → %s/console/",
			core.BasePath, status, loc, body, core.BasePath)
	}

	// 管理控制台: GET /web-tool/console/ → 200 panel index.html.
	status, body = platformRequest(t, app, http.MethodGet, core.BasePath+"/console/", "", nil)
	if status != http.StatusOK || !strings.Contains(body, "管理控制台") {
		t.Fatalf("GET %s/console/ status=%d (want console index.html), body head=%.120s", core.BasePath, status, body)
	}

	// Console static assets resolve under the new mount point.
	for _, asset := range []string{"/console/assets/app.js", "/console/assets/style.css"} {
		status, _ = platformRequest(t, app, http.MethodGet, core.BasePath+asset, "", nil)
		if status != http.StatusOK {
			t.Fatalf("GET %s%s status=%d, want 200", core.BasePath, asset, status)
		}
	}

	// Root paths stay empty: nothing outside the fixed prefix.
	status, _ = platformRequest(t, app, http.MethodGet, "/", "", nil)
	if status != http.StatusNotFound {
		t.Fatalf("bare root status=%d, want 404", status)
	}
	status, _ = platformRequest(t, app, http.MethodGet, "/console/assets/app.js", "", nil)
	if status != http.StatusNotFound {
		t.Fatalf("bare /console/assets/app.js status=%d, want 404", status)
	}
}

func TestStaticMountRejectsConfigPathTraversal(t *testing.T) {
	serv, _, _ := assembleCooldownTest(t)
	app := serv.FiberApp()
	paths := []string{
		core.BasePath + "/console/../config.yaml",
		core.BasePath + "/console/%2e%2e/config.yaml",
		core.BasePath + "/console/%2e%2e%2fconfig.yaml",
		core.BasePath + "/%2e%2e/config.yaml",
	}
	for _, path := range paths {
		status, body := platformRequest(t, app, http.MethodGet, path, "", nil)
		if status != http.StatusNotFound {
			t.Errorf("GET %s returned %d, want 404", path, status)
		}
		if strings.Contains(body, "admin_"+"password:") || strings.Contains(body, "platform:") {
			t.Errorf("GET %s exposed configuration content", path)
		}
	}
}

func TestIndexJobEndpointsAreScopedAcrossAPIKeysThroughAssembly(t *testing.T) {
	previous := config
	t.Cleanup(func() { config = previous })

	dataDir := t.TempDir()
	jobDir := t.TempDir()
	config.Platform.Enabled = true
	config.Platform.DataDir = dataDir
	config.Platform.AdminUsername = "admin"
	config.Platform.AdminPassword = ("admin" + "123")
	config.Platform.JWTExpireHours = 24
	config.Platform.UsageRetentionDays = 30
	config.Security = platform.SecurityConfig{
		AdminRatePerMinute: 600,
		DataPlaneAuth:      true,
		LoginLockout:       platform.LoginLockoutConfig{Fails: 5, Minutes: 15},
	}
	config.IndexJobs = IndexJobsConfig{Enabled: true, Dir: jobDir, MaxURLs: 100, Chunk: 1, MaxUnitRetries: 1}

	opts := core.DefaultServerOptions()
	opts.IndexJobDir = jobDir
	opts.IndexJobMaxURLs = 100
	opts.IndexJobChunk = 1
	opts.IndexJobMaxRetries = 1
	baidu := &countingEngineMock{name: "baidu"}
	sogou := &countingEngineMock{name: "sogou", checkFn: func(_ context.Context, target string) ([]core.SearchResult, error) {
		if target == "https://example.test/tenant-a/20" {
			return nil, core.ErrParser
		}
		return []core.SearchResult{{Rank: 1, URL: target, Title: "self"}}, nil
	}}
	serv := core.NewServerWithOptions("127.0.0.1", 7000, opts, baidu, sogou)
	closePlatform, err := mountPlatformAndPanel(serv)
	if err != nil {
		t.Fatalf("mount platform: %v", err)
	}
	t.Cleanup(func() {
		if closePlatform != nil {
			if err := closePlatform(); err != nil {
				t.Errorf("close platform: %v", err)
			}
		}
		if err := serv.Shutdown(); err != nil {
			t.Errorf("shutdown server: %v", err)
		}
	})
	app := serv.FiberApp()
	token := adminLoginToken(t, app)
	newKey := func(name string) string {
		t.Helper()
		status, body := platformRequest(t, app, http.MethodPost, core.BasePath+"/api/keys",
			`{"name":"`+name+`","daily_quota":0}`, map[string]string{"Authorization": "Bearer " + token})
		if status != http.StatusCreated && status != http.StatusOK {
			t.Fatalf("create key %s: status=%d body=%s", name, status, body)
		}
		var created struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal([]byte(body), &created); err != nil || created.Key == "" {
			t.Fatalf("create key %s returned no key: body=%s err=%v", name, body, err)
		}
		return created.Key
	}
	keyA := newKey("tenant-a")
	keyB := newKey("tenant-b")
	keyAHeaders := map[string]string{"X-API-Key": keyA}
	keyBHeaders := map[string]string{"X-API-Key": keyB}

	urls := make([]string, 21)
	for i := range urls {
		urls[i] = fmt.Sprintf("https://example.test/tenant-a/%d", i)
	}
	bodyBytes, err := json.Marshal(map[string]any{"urls": urls, "engines": []string{"baidu", "sogou"}})
	if err != nil {
		t.Fatal(err)
	}
	status, body := platformRequest(t, app, http.MethodPost, core.BasePath+"/v1/index/check", string(bodyBytes), keyAHeaders)
	if status != http.StatusAccepted {
		t.Fatalf("submit tenant A job: status=%d body=%s", status, body)
	}
	var accepted struct {
		JobID string `json:"job_id"`
		Total int    `json:"total"`
	}
	if err := json.Unmarshal([]byte(body), &accepted); err != nil || accepted.JobID == "" || accepted.Total != len(urls) {
		t.Fatalf("submit returned invalid job receipt: body=%s err=%v", body, err)
	}
	jobPath := core.BasePath + "/v1/index/check/jobs/" + accepted.JobID
	assertQuota := func() {
		t.Helper()
		status, body := platformRequest(t, app, http.MethodGet, core.BasePath+"/v1/quota", "", keyAHeaders)
		var quota struct {
			UsedToday int `json:"used_today"`
		}
		if err := json.Unmarshal([]byte(body), &quota); err != nil || status != http.StatusOK || quota.UsedToday != len(urls)*2 {
			t.Fatalf("expected one submission charge of %d units: status=%d, body=%s, err=%v", len(urls)*2, status, body, err)
		}
	}
	assertQuota()

	deadline := time.Now().Add(5 * time.Second)
	for {
		status, body = platformRequest(t, app, http.MethodGet, jobPath, "", keyAHeaders)
		if status != http.StatusOK {
			t.Fatalf("owning key cannot read job: status=%d body=%s", status, body)
		}
		var view struct {
			Status    string `json:"status"`
			Completed int    `json:"completed"`
			Indexed   int    `json:"indexed"`
			Failed    int    `json:"failed"`
			ErrorURLs int    `json:"error_urls"`
		}
		if err := json.Unmarshal([]byte(body), &view); err != nil {
			t.Fatalf("decode own job status: %v", err)
		}
		if view.Status == "done" {
			if view.Completed != len(urls) || view.Indexed != len(urls) || view.Failed != 0 || view.ErrorURLs != 1 {
				t.Fatalf("expected all URLs indexed with one mixed row: %+v", view)
			}
			break
		}
		if view.Status == "failed" || time.Now().After(deadline) {
			t.Fatalf("tenant A job did not complete: status=%s body=%s", view.Status, body)
		}
		time.Sleep(10 * time.Millisecond)
	}
	status, body = platformRequest(t, app, http.MethodGet, jobPath+"/results?offset=20&limit=1", "", keyAHeaders)
	var results core.IndexCheckResponse
	if err := json.Unmarshal([]byte(body), &results); err != nil || status != http.StatusOK || len(results.Results) != 1 {
		t.Fatalf("invalid result page: status=%d, body=%s, err=%v", status, body, err)
	}
	row := results.Results[0]
	verdict, baiduErr := row.Engines["baidu"].Verdict()
	_, sogouErr := row.Engines["sogou"].Verdict()
	if row.URL != urls[20] || verdict == nil || !verdict.Indexed || baiduErr != nil || sogouErr == nil || sogouErr.Code != "parser_failure" {
		t.Fatalf("unexpected result after pagination: %s", body)
	}
	status, body = platformRequest(t, app, http.MethodGet, jobPath+"/results?format=csv&lang=en", "", keyAHeaders)
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, "\ufeff"))).ReadAll()
	if err != nil || status != http.StatusOK || len(rows) != len(urls)+1 || strings.Count(body, "parser_failure") != 1 {
		t.Fatalf("CSV did not preserve all rows and parser errors: status=%d, rows=%d, err=%v, body=%s", status, len(rows), err, body)
	}
	if _, calls := sogou.hits(); calls != len(urls) {
		t.Fatalf("parser failures should not be retried: got %d attempts, want %d", calls, len(urls))
	}
	assertQuota()

	for _, route := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, jobPath},
		{http.MethodGet, jobPath + "/results"},
		{http.MethodDelete, jobPath},
	} {
		status, body = platformRequest(t, app, route.method, route.path, "", keyBHeaders)
		if status != http.StatusNotFound {
			t.Errorf("tenant B %s %s returned %d, want 404 (body=%s)", route.method, route.path, status, body)
		}
		if strings.Contains(body, "tenant-a/") || strings.Contains(body, accepted.JobID) {
			t.Errorf("tenant B %s %s leaked job data: %s", route.method, route.path, body)
		}
	}
	status, body = platformRequest(t, app, http.MethodGet, core.BasePath+"/v1/index/check/jobs", "", keyBHeaders)
	if status != http.StatusOK || strings.Contains(body, accepted.JobID) {
		t.Fatalf("tenant B list exposed tenant A job: status=%d body=%s", status, body)
	}
}
