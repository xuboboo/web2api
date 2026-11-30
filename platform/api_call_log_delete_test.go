package platform

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/xuboboo/web2api/core"
)

func TestAPICallLogClearAndDeleteByRequestID(t *testing.T) {
	dir := t.TempDir()
	log := newAPICallLog(dir, 240, 2)
	t.Cleanup(func() { _ = log.Close() })

	for i := 0; i < 8; i++ {
		log.Append(core.APICallEntry{
			TS:     time.Now().Add(time.Duration(i) * time.Second),
			Method: "GET", Path: "/web-tool/api/me", Status: 200,
			RequestID: fmt.Sprintf("req-%d", i%2),
		})
	}
	_, total, err := log.Query(APICallQuery{Limit: 50})
	if err != nil || total < 3 {
		t.Fatalf("seed query: err=%v total=%d", err, total)
	}

	if removed := log.DeleteByRequestID("req-0"); removed == 0 {
		t.Fatal("DeleteByRequestID removed nothing")
	}
	entries, _, err := log.Query(APICallQuery{Limit: 50})
	if err != nil {
		t.Fatalf("query after delete: %v", err)
	}
	for _, e := range entries {
		if e.RequestID == "req-0" {
			t.Fatalf("deleted request still present: %+v", e)
		}
	}
	if removed := log.DeleteByRequestID("missing"); removed != 0 {
		t.Fatalf("missing request removed %d", removed)
	}

	cleared, archives := log.Clear()
	if cleared == 0 || archives == 0 {
		t.Fatalf("clear: entries=%d archives=%d", cleared, archives)
	}
	_, total, err = log.Query(APICallQuery{Limit: 50})
	if err != nil || total != 0 {
		t.Fatalf("query after clear: err=%v total=%d", err, total)
	}
	// The writer must remain usable after a clear.
	log.Append(core.APICallEntry{Method: "GET", Path: "/web-tool/api/me", Status: 200, RequestID: "after-clear"})
	entries, _, err = log.Query(APICallQuery{Limit: 50})
	if err != nil || len(entries) != 1 || entries[0].RequestID != "after-clear" {
		t.Fatalf("append after clear: err=%v entries=%+v", err, entries)
	}
}

func TestAPICallLogDeleteEndpoints(t *testing.T) {
	env := newTestEnv(t, http.StatusOK, false)
	token := loginToken(t, env.app)
	createConsoleUser(t, env.app, token, "log_deleter", RoleViewer)
	viewer := loginAs(t, env.app, "log_deleter", "pw-123456")

	status, _ := doJSON(t, env.app, http.MethodDelete, "/api/api-calls", nil, adminHeaders(viewer))
	if status != http.StatusForbidden {
		t.Fatalf("viewer clear status=%d", status)
	}
	status, _ = doJSON(t, env.app, http.MethodDelete, "/api/api-calls/some-id", nil, adminHeaders(viewer))
	if status != http.StatusForbidden {
		t.Fatalf("viewer delete status=%d", status)
	}

	env.p.RecordAPICall(core.APICallEntry{Method: "GET", Path: "/web-tool/api/me", Status: 200, RequestID: "del-1"})
	status, body := doJSON(t, env.app, http.MethodDelete, "/api/api-calls/del-1", nil, adminHeaders(token))
	if status != http.StatusOK || Number(body["removed"]) < 1 {
		t.Fatalf("delete by id: status=%d body=%v", status, body)
	}
	status, body = doJSON(t, env.app, http.MethodDelete, "/api/api-calls/del-1", nil, adminHeaders(token))
	if status != http.StatusOK || Number(body["removed"]) != 0 {
		t.Fatalf("idempotent delete: status=%d body=%v", status, body)
	}
	status, _ = doJSON(t, env.app, http.MethodDelete, "/api/api-calls/"+strings.Repeat("x", 200), nil, adminHeaders(token))
	if status != http.StatusBadRequest {
		t.Fatalf("oversized id status=%d", status)
	}

	env.p.RecordAPICall(core.APICallEntry{Method: "GET", Path: "/web-tool/api/me", Status: 200, RequestID: "clear-1"})
	status, body = doJSON(t, env.app, http.MethodDelete, "/api/api-calls", nil, adminHeaders(token))
	if status != http.StatusOK || Number(body["cleared"]) < 1 {
		t.Fatalf("clear: status=%d body=%v", status, body)
	}
	status, body = doJSON(t, env.app, http.MethodGet, "/api/api-calls?limit=10", nil, adminHeaders(token))
	if status != http.StatusOK || Number(body["total"]) != 0 {
		t.Fatalf("clear not reflected in query: status=%d body=%v", status, body)
	}

	// Destructive operations are recorded in the audit trail.
	audit := env.p.auditLog()
	entries, _, err := audit.Query(50, 0)
	if err != nil {
		t.Fatalf("audit query: %v", err)
	}
	var hasClear, hasDelete bool
	for _, e := range entries {
		if e.Action == AuditActionAPICallClear {
			hasClear = true
		}
		if e.Action == AuditActionAPICallDelete {
			hasDelete = true
		}
	}
	if !hasClear || !hasDelete {
		t.Fatalf("audit missing destructive actions: clear=%v delete=%v", hasClear, hasDelete)
	}

	status, body = doJSON(t, env.app, http.MethodPost, "/api/logs/cleanup", nil, adminHeaders(token))
	if status != http.StatusOK || body["ok"] != true {
		t.Fatalf("cleanup: status=%d body=%v", status, body)
	}
	if _, ok := body["removed_api_calls"]; !ok {
		t.Fatalf("cleanup missing removed_api_calls: %v", body)
	}
	status, body = doJSON(t, env.app, http.MethodGet, "/api/logs/config", nil, adminHeaders(token))
	if status != http.StatusOK {
		t.Fatalf("logs config status=%d", status)
	}
	if _, ok := body["api_call_retention_days"]; !ok {
		t.Fatalf("logs config missing api_call_retention_days: %v", body)
	}
}
