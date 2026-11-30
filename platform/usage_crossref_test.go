package platform

import (
	"net/http"
	"testing"
	"time"

	"github.com/xuboboo/web2api/core"
)

func TestUsageRecordExposesRequestID(t *testing.T) {
	env := newTestEnv(t, http.StatusOK, false)
	token := loginToken(t, env.app)

	rec := &UsageRecord{
		Time: time.Now(), KeyID: "k-cross", KeyName: "cross",
		Endpoint: "/web-tool/v1/index/check", Units: 1, Status: http.StatusOK,
		RequestID: "cross-request-1", Outcome: OutcomeBilled,
	}
	if err := env.p.recordUsage(rec, "k-cross", 1, true, rec.Time); err != nil {
		t.Fatalf("recordUsage: %v", err)
	}

	status, body := doJSON(t, env.app, http.MethodGet, "/api/usage?limit=10", nil, adminHeaders(token))
	if status != http.StatusOK {
		t.Fatalf("usage status=%d body=%v", status, body)
	}
	items, _ := body["items"].([]any)
	if len(items) == 0 {
		t.Fatal("usage items empty")
	}
	found := false
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		if item["request_id"] == "cross-request-1" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("usage response missing request_id: %v", items[0])
	}

	// The same id can be used to find the operational log entry.
	env.p.RecordAPICall(core.APICallEntry{Method: "POST", Path: "/web-tool/v1/index/check",
		Status: http.StatusOK, RequestID: "cross-request-1"})
	status, calls := doJSON(t, env.app, http.MethodGet,
		"/api/api-calls?request_id=cross-request-1", nil, adminHeaders(token))
	if status != http.StatusOK || Number(calls["total"]) != 1 {
		t.Fatalf("cross lookup: status=%d body=%v", status, calls)
	}
}
