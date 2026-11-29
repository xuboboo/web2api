package platform

import (
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/xuboboo/web2api/core"
)

// Dedicated-search metering: the REST /{engine}/search routes must be priced
// exactly like the MCP web_search tool (1 unit per completed 200, zero units
// for any error), be subject to the per-key rate limiter and the daily quota,
// and record a usage row per call. Previously REST search was a quota bypass:
// same key, same capability, zero cost.
func TestDataPlaneSearchMetering(t *testing.T) {
	env := newTestEnv(t, http.StatusOK, false)
	// The production app renders *core.APIError through core's JSON error
	// middleware; mirror that here so status codes match the real assembly.
	app := fiber.New(fiber.Config{ErrorHandler: core.JSONErrorMiddleware()})

	p := env.p
	guard := p.DataPlaneSearchAuth()
	meter := p.FinishDataPlaneSearch()
	handler := func(c *fiber.Ctx) error {
		if c.Query("fail") == "1" {
			// An engine-level failure: the unit must not bill.
			return &core.APIError{HTTPStatus: fiber.StatusBadGateway, ErrorCode: "engine_internal", Message: "engine internal error"}
		}
		// Mimic the envelope the core search endpoint writes.
		return c.JSON(fiber.Map{"query": fiber.Map{"text": "x"}, "results": []fiber.Map{{"url": "https://example.test/a"}}})
	}
	app.Get("/web-tool/baidu/search", func(c *fiber.Ctx) error {
		if err := guard(c); err != nil {
			return err
		}
		var hErr error
		defer func() { _ = meter(c, hErr) }()
		hErr = handler(c)
		return hErr
	})

	adminToken := login(t, env.app)
	status, body := doJSON(t, env.app, http.MethodPost, "/api/keys", map[string]any{"name": "meter"}, adminHeaders(adminToken))
	requireStatus(t, status, http.StatusOK, body, "create key")
	keyID, _ := body["id"].(string)
	fullKey, _ := body["key"].(string)
	if fullKey == "" || keyID == "" {
		t.Fatalf("create key response missing id/full key: %v", body)
	}
	headers := map[string]string{"X-API-Key": fullKey}

	// A completed search bills exactly 1 unit and records a usage row.
	status, body = doJSON(t, app, http.MethodGet, "/web-tool/baidu/search", nil, headers)
	requireStatus(t, status, http.StatusOK, body, "metered search")
	recs, err := env.p.store.AllUsage()
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].Units != 1 || recs[0].Status != 200 {
		t.Fatalf("usage after one search: %+v", recs)
	}
	if key, err := env.p.store.GetKeyByID(keyID); err != nil || key == nil || key.UsedTotal != 1 {
		t.Fatalf("key counters after one search: key=%+v err=%v", key, err)
	}

	// An engine-level failure (handler error) journals a zero-unit row with
	// the engine_failed outcome (P-01 有效调用口径: reached but not billed),
	// exactly like a failed index unit.
	status, _ = doJSON(t, app, http.MethodGet, "/web-tool/baidu/search?fail=1", nil, headers)
	requireStatus(t, status, http.StatusBadGateway, body, "failed search")
	recs, err = env.p.store.AllUsage()
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || recs[1].Units != 0 || recs[1].Outcome != OutcomeEngineFailed {
		t.Fatalf("failed search usage: %+v", recs)
	}

	// Exhaust the daily quota: a second key with quota 1 bills on the first
	// call and blocks the second with the contract 429 envelope.
	status, body = doJSON(t, env.app, http.MethodPost, "/api/keys", map[string]any{"name": "capped", "daily_quota": 1}, adminHeaders(adminToken))
	requireStatus(t, status, http.StatusOK, body, "create capped key")
	cappedKey, _ := body["key"].(string)
	if cappedKey == "" {
		t.Fatalf("create capped key response missing full key: %v", body)
	}
	cappedHeaders := map[string]string{"X-API-Key": cappedKey}
	status, _ = doJSON(t, app, http.MethodGet, "/web-tool/baidu/search", nil, cappedHeaders)
	if status != http.StatusOK {
		t.Fatalf("first capped search: status=%d", status)
	}
	status, body = doJSON(t, app, http.MethodGet, "/web-tool/baidu/search", nil, cappedHeaders)
	requireStatus(t, status, http.StatusTooManyRequests, body, "second capped search")
	if body["error"] != "quota_exceeded" {
		t.Fatalf("quota envelope: %v", body)
	}

	// Missing key → 401 value error (rendered by the error middleware).
	status, body = doJSON(t, app, http.MethodGet, "/web-tool/baidu/search", nil, nil)
	requireStatus(t, status, http.StatusUnauthorized, body, "search without key")
}
