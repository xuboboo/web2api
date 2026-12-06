package platform

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xuboboo/web2api/core"
)

func TestAuditQueryIncludesRotations(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "[audit]")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	audit := newAuditLog(dir, 4096, 5)
	defer func() { _ = audit.Close() }()
	audit.Append(AuditEntry{TS: time.Now().Add(-2 * time.Hour), Action: "old.rotation", RequestID: "rot-1"})
	active := filepath.Join(dir, "audit.log")
	audit.mu.Lock()
	_ = audit.f.Close()
	audit.f = nil
	if err := os.Rename(active, active+".1"); err != nil {
		audit.mu.Unlock()
		t.Fatal(err)
	}
	audit.restoreAppendLocked()
	audit.mu.Unlock()
	audit.Append(AuditEntry{TS: time.Now(), Action: "new.active", RequestID: "active-1"})
	entries, total, err := audit.Query(50, 0)
	if err != nil || total != 2 || len(entries) != 2 {
		t.Fatalf("audit query: err=%v total=%d items=%d", err, total, len(entries))
	}
	if entries[0].RequestID != "active-1" || entries[1].RequestID != "rot-1" {
		t.Fatalf("wrong order/scope: %+v", entries)
	}
}

func TestActiveJSONLLogPrune(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().AddDate(0, 0, -10)

	audit := newAuditLog(dir, 4096, 5)
	defer func() { _ = audit.Close() }()
	audit.retentionDays = 1
	audit.Append(AuditEntry{TS: old, Action: "old", RequestID: "audit-old"})
	audit.Append(AuditEntry{TS: time.Now(), Action: "new", RequestID: "audit-new"})
	if removed := audit.PruneActiveExpired(); removed != 1 {
		t.Fatalf("audit pruned=%d want=1", removed)
	}
	entries, total, err := audit.Query(50, 0)
	if err != nil || total != 1 || entries[0].RequestID != "audit-new" {
		t.Fatalf("audit after prune: err=%v total=%d items=%+v", err, total, entries)
	}

	calls := newAPICallLog(dir, 4096, 5)
	defer func() { _ = calls.Close() }()
	calls.retentionDays = 1
	calls.Append(core.APICallEntry{TS: old, Method: "GET", Path: "/web-tool/api/me", Status: 200, RequestID: "call-old"})
	calls.Append(core.APICallEntry{TS: time.Now(), Method: "GET", Path: "/web-tool/api/me", Status: 200, RequestID: "call-new"})
	if removed := calls.PruneActiveExpired(); removed != 1 {
		t.Fatalf("api calls pruned=%d want=1", removed)
	}
	items, total, err := calls.Query(APICallQuery{Limit: 50})
	if err != nil || total != 1 || items[0].RequestID != "call-new" {
		t.Fatalf("calls after prune: err=%v total=%d items=%+v", err, total, items)
	}
}

func TestAPICallsExportEndpoint(t *testing.T) {
	env := newTestEnv(t, http.StatusOK, false)
	token := loginToken(t, env.app)
	env.p.RecordAPICall(core.APICallEntry{TS: time.Now(), Method: "GET",
		Path: "/web-tool/api/me", Status: 200, RequestID: "export-1"})

	status, raw := doRaw(t, env.app, http.MethodGet, "/api/api-calls/export?format=csv", nil, adminHeaders(token))
	if status != http.StatusOK || !strings.Contains(string(raw), "request_id") || !strings.Contains(string(raw), "export-1") {
		t.Fatalf("csv export: status=%d body=%s", status, string(raw)[:minLen(string(raw), 300)])
	}
	status, raw = doRaw(t, env.app, http.MethodGet, "/api/api-calls/export?format=json", nil, adminHeaders(token))
	if status != http.StatusOK || !strings.Contains(string(raw), "export-1") {
		t.Fatalf("json export: status=%d body=%s", status, string(raw)[:minLen(string(raw), 300)])
	}
	status, _ = doRaw(t, env.app, http.MethodGet, "/api/api-calls/export?format=xml", nil, adminHeaders(token))
	if status != http.StatusBadRequest {
		t.Fatalf("invalid format status=%d", status)
	}
	createConsoleUser(t, env.app, token, "export_viewer", RoleViewer)
	viewer := loginAs(t, env.app, "export_viewer", "pw-123456")
	status, _ = doRaw(t, env.app, http.MethodGet, "/api/api-calls/export?format=csv", nil, adminHeaders(viewer))
	if status != http.StatusOK {
		t.Fatalf("viewer export status=%d", status)
	}
}

func minLen(s string, n int) int {
	if len(s) < n {
		return len(s)
	}
	return n
}
