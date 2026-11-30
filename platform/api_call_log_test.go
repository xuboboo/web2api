package platform

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xuboboo/web2api/core"
)

func TestAPICallLogAppendQueryRotationAndRetention(t *testing.T) {
	dir := t.TempDir()
	log := newAPICallLog(dir, 4096, 2)
	t.Cleanup(func() { _ = log.Close() })

	secret := "sk-w2a-" + strings.Repeat("b", 32)
	prefix := "sk-w2a-" + strings.Repeat("a", 6)
	base := time.Now().Add(-2 * time.Hour)
	log.Append(core.APICallEntry{TS: base, Method: "GET", Path: "/web-tool/v1/engines", Status: 200, TookMS: 11, IP: "127.0.0.1", KeyPrefix: prefix, RequestID: "req-1"})
	log.Append(core.APICallEntry{TS: base.Add(time.Minute), Method: "POST", Path: "/web-tool/v1/index/check", Status: 401, TookMS: 3, IP: "127.0.0.1", KeyPrefix: prefix, RequestID: "req-2"})
	log.Append(core.APICallEntry{TS: base.Add(2 * time.Minute), Method: "POST", Path: "/web-tool/v1/index/check", Status: 200, TookMS: 47, IP: "127.0.0.1", KeyPrefix: prefix, RequestID: "req-3"})

	entries, total, err := log.Query(APICallQuery{Limit: 10})
	if err != nil || total != 3 || len(entries) != 3 {
		t.Fatalf("query all: err=%v total=%d items=%d", err, total, len(entries))
	}
	if entries[0].RequestID != "req-3" || entries[2].RequestID != "req-1" {
		t.Fatalf("newest-first order broken: %+v", entries)
	}
	for _, q := range []struct {
		name string
		q    APICallQuery
		want int
	}{
		{"method", APICallQuery{Method: "get", Limit: 10}, 1},
		{"request_id", APICallQuery{RequestID: "req-2", Limit: 10}, 1},
		{"path", APICallQuery{Path: "index/check", Limit: 10}, 2},
		{"status", APICallQuery{Status: 401, Limit: 10}, 1},
		{"prefix", APICallQuery{KeyPrefix: prefix, Limit: 10}, 3},
		{"since", APICallQuery{Since: base.Add(30 * time.Second), Limit: 10}, 2},
		{"paging", APICallQuery{Limit: 1, Offset: 1}, 3},
	} {
		got, tot, err := log.Query(q.q)
		if err != nil || tot != q.want {
			t.Fatalf("filter %s: err=%v total=%d want=%d", q.name, err, tot, q.want)
		}
		if q.name == "paging" && (len(got) != 1 || got[0].RequestID != "req-2") {
			t.Fatalf("paging item = %+v", got)
		}
	}

	raw, err := os.ReadFile(filepath.Join(dir, "api_calls.log"))
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatal("API call log leaked full secret material")
	}
	quote := string(rune(34))
	for _, field := range []string{"method", "path", "status", "took_ms", "request_id"} {
		if !strings.Contains(string(raw), quote+field+quote) {
			t.Fatalf("log line missing %s", field)
		}
	}

	// Size rotation: enough entries force the active file to roll to .1.
	rotDir := t.TempDir()
	rot := newAPICallLog(rotDir, 240, 2)
	for i := 0; i < 12; i++ {
		rot.Append(core.APICallEntry{Method: "GET", Path: "/web-tool/api/me", Status: 200, RequestID: fmt.Sprintf("r-%02d", i)})
	}
	if _, err := os.Stat(filepath.Join(rotDir, "api_calls.log.1")); err != nil {
		t.Fatalf("rotation did not create .1: %v", err)
	}
	rotated, rotatedTotal, err := rot.Query(APICallQuery{Limit: 50})
	if err != nil || rotatedTotal < 3 || rotatedTotal > 12 {
		t.Fatalf("rotated query: err=%v total=%d", err, rotatedTotal)
	}
	if len(rotated) == 0 || rotated[0].RequestID != "r-11" {
		t.Fatalf("newest rotated entry missing: %+v", rotated)
	}
	_ = rot.Close()

	// Retention: an aged rotation is pruned; a fresh one is kept.
	retDir := t.TempDir()
	ret := newAPICallLog(retDir, 4096, 2)
	aged := filepath.Join(retDir, "api_calls.log.1")
	if err := os.WriteFile(aged, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().AddDate(0, 0, -10)
	if err := os.Chtimes(aged, old, old); err != nil {
		t.Fatal(err)
	}
	ret.retentionDays = 1
	if removed := ret.PruneExpired(); removed != 1 {
		t.Fatalf("pruned %d rotations, want 1", removed)
	}
	if _, err := os.Stat(aged); !os.IsNotExist(err) {
		t.Fatalf("aged rotation still present: %v", err)
	}
	_ = ret.Close()
}

func TestAPICallsEndpointAuthAndFilters(t *testing.T) {
	env := newTestEnv(t, 200, false)
	status, _ := doJSON(t, env.app, http.MethodGet, "/api/api-calls?limit=10", nil, nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("anonymous API call log query status=%d", status)
	}

	secret := "sk-w2a-" + strings.Repeat("c", 32)
	prefix := "sk-w2a-" + strings.Repeat("a", 6)
	now := time.Now()
	env.p.RecordAPICall(core.APICallEntry{TS: now.Add(-time.Minute), Method: "POST", Path: "/web-tool/v1/index/check", Status: 401, KeyPrefix: prefix, IP: "127.0.0.1", RequestID: "e-1"})
	env.p.RecordAPICall(core.APICallEntry{TS: now, Method: "GET", Path: "/web-tool/v1/engines", Status: 200, Actor: "admin", IP: "127.0.0.1", RequestID: "e-2"})

	token := loginToken(t, env.app)
	status, body := doJSON(t, env.app, http.MethodGet, "/api/api-calls?limit=10", nil, adminHeaders(token))
	if status != http.StatusOK {
		t.Fatalf("authenticated query status=%d body=%v", status, body)
	}
	if Number(body["total"]) < 2 {
		t.Fatalf("endpoint total=%v", body["total"])
	}
	items, ok := body["items"].([]any)
	if !ok || len(items) < 2 {
		t.Fatalf("endpoint items=%v", body["items"])
	}
	first := items[0].(map[string]any)
	for _, field := range []string{"ts", "method", "path", "status", "took_ms", "ip", "request_id"} {
		if _, ok := first[field]; !ok {
			t.Fatalf("item missing %s: %v", field, first)
		}
	}
	if strings.Contains(fmt.Sprint(body), secret) {
		t.Fatal("endpoint response leaked full key material")
	}

	status, _ = doJSON(t, env.app, http.MethodGet, "/api/api-calls?since=not-a-time", nil, adminHeaders(token))
	if status != http.StatusBadRequest {
		t.Fatalf("invalid since status=%d", status)
	}
	status, filtered := doJSON(t, env.app, http.MethodGet, "/api/api-calls?method=GET&status=200", nil, adminHeaders(token))
	if status != http.StatusOK || Number(filtered["total"]) != 1 {
		t.Fatalf("filtered status=%d body=%v", status, filtered)
	}
}

func Number(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int:
		return int64(n)
	case int64:
		return n
	default:
		return -1
	}
}
