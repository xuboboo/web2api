package core

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
)

type fakeAPICallRecorder struct {
	mu      sync.Mutex
	entries []APICallEntry
}

func (f *fakeAPICallRecorder) RecordAPICall(e APICallEntry) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries = append(f.entries, e)
}

func (f *fakeAPICallRecorder) snapshot() []APICallEntry {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]APICallEntry(nil), f.entries...)
}

func TestMaskedKeyPrefixNeverLeaksSecret(t *testing.T) {
	full := "sk-w2a-" + strings.Repeat("a", 32)
	if got := maskedKeyPrefix(full); got != "sk-w2a-aaaaaa" {
		t.Fatalf("masked prefix = %q", got)
	}
	if got := maskedKeyPrefix("Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig"); got != "" {
		t.Fatalf("JWT must not be logged, got %q", got)
	}
	if got := maskedKeyPrefix("   "); got != "" {
		t.Fatalf("empty credential = %q", got)
	}
	if got := maskedKeyPrefix("X-API-Key " + full); got != "sk-w2a-aaaaaa" {
		t.Fatalf("field scan = %q", got)
	}
}

func TestIsRecordedAPICallPath(t *testing.T) {
	cases := map[string]bool{
		"/web-tool/v1/engines":     true,
		"/web-tool/v1/index/check": true,
		"/web-tool/api/me":         true,
		"/web-tool/api/api-calls":  true,
		"/web-tool/mcp":            true,
		"/web-tool/health":         false,
		"/web-tool/console/":       false,
		"/":                        false,
	}
	for path, want := range cases {
		if got := isRecordedAPICallPath(path); got != want {
			t.Fatalf("path %q: got %v want %v", path, got, want)
		}
	}
}

func TestAPICallRecorderRefBinding(t *testing.T) {
	ref := &APICallRecorderRef{}
	if ref.Load() != nil {
		t.Fatal("fresh ref must be unbound")
	}
	rec := &fakeAPICallRecorder{}
	ref.Set(rec)
	if ref.Load() != rec {
		t.Fatal("ref not bound")
	}
	ref.Set(nil)
	if ref.Load() != nil {
		t.Fatal("ref not unbound")
	}
}

func TestAPICallLogMiddlewareRecordsCompletedCalls(t *testing.T) {
	rec := &fakeAPICallRecorder{}
	ref := &APICallRecorderRef{}
	ref.Set(rec)

	app := fiber.New()
	app.Use(APICallLogMiddleware(ref))
	app.Use(RequestContextMiddleware())
	app.Get(BasePath+"/api/ping", func(c *fiber.Ctx) error { return c.SendStatus(http.StatusOK) })
	app.Get(BasePath+"/v1/fail", func(c *fiber.Ctx) error { return c.SendStatus(http.StatusInternalServerError) })
	app.Get(BasePath+"/health", func(c *fiber.Ctx) error { return c.SendStatus(http.StatusOK) })

	for _, path := range []string{BasePath + "/api/ping", BasePath + "/v1/fail", BasePath + "/health"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if path == BasePath+"/api/ping" {
			req.Header.Set("X-API-Key", "sk-w2a-"+strings.Repeat("a", 32))
		}
		resp, err := app.Test(req, -1)
		if err != nil {
			t.Fatalf("request %s: %v", path, err)
		}
		_ = resp.Body.Close()
	}

	entries := rec.snapshot()
	if len(entries) != 2 {
		t.Fatalf("expected 2 API entries (health excluded), got %d: %+v", len(entries), entries)
	}
	if entries[0].Status != http.StatusOK || entries[0].KeyPrefix != "sk-w2a-aaaaaa" || entries[0].RequestID == "" {
		t.Fatalf("ping entry = %+v", entries[0])
	}
	if entries[1].Status != http.StatusInternalServerError {
		t.Fatalf("fail entry = %+v", entries[1])
	}
	for _, e := range entries {
		if e.TookMS < 0 || e.TS.IsZero() || e.IP == "" {
			t.Fatalf("incomplete entry = %+v", e)
		}
	}

	// Unbound recorder: the middleware is a transparent pass-through.
	unbound := fiber.New()
	unbound.Use(APICallLogMiddleware(&APICallRecorderRef{}))
	unbound.Get(BasePath+"/api/ping", func(c *fiber.Ctx) error { return c.SendStatus(http.StatusOK) })
	resp, err := unbound.Test(httptest.NewRequest(http.MethodGet, BasePath+"/api/ping", nil), -1)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("unbound pass-through: err=%v status=%v", err, resp)
	}
	_ = resp.Body.Close()
	if len(rec.snapshot()) != 2 {
		t.Fatal("unbound middleware recorded an entry")
	}
}
