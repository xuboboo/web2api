package platform

// Regression coverage for the console "最后登录" column: a successful login
// must persist LastLoginAt and expose it through /api/users. Before the fix
// the field existed in the model and the UI but was never written, so every
// account rendered as 从未登录 no matter how many times it logged in.

import (
	"net/http"
	"testing"
	"time"
)

func findStoredAdmin(t *testing.T, p *Platform) *User {
	t.Helper()
	users, err := p.store.ListUsers()
	if err != nil {
		t.Fatal(err)
	}
	for i := range users {
		if users[i].Username == "admin" {
			return &users[i]
		}
	}
	t.Fatal("bootstrap admin not found in store")
	return nil
}

func TestLoginRecordsLastLoginAt(t *testing.T) {
	env := newTestEnv(t, http.StatusOK, false)

	// Fresh install: the bootstrap admin has never logged in.
	if before := findStoredAdmin(t, env.p); before.LastLoginAt != nil {
		t.Fatalf("unexpected pre-login timestamp: %v", before.LastLoginAt)
	}

	start := time.Now()
	token := login(t, env.app)
	end := time.Now()

	// The store now carries a timestamp from this login.
	after := findStoredAdmin(t, env.p)
	if after.LastLoginAt == nil {
		t.Fatal("last login time was not persisted")
	}
	if after.LastLoginAt.Before(start.Add(-time.Second)) || after.LastLoginAt.After(end.Add(time.Second)) {
		t.Fatalf("last login time out of login window: got %v, want within [%v, %v]",
			*after.LastLoginAt, start, end)
	}

	// And it reaches the console through the public user projection.
	status, body := doJSON(t, env.app, http.MethodGet, "/api/users", nil, adminHeaders(token))
	if status != http.StatusOK {
		t.Fatalf("list users: status=%d body=%v", status, body)
	}
	items, _ := body["items"].([]any)
	found := false
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		if item["username"] != "admin" {
			continue
		}
		found = true
		if item["last_login_at"] == nil {
			t.Fatalf("last_login_at missing from /api/users: %v", item)
		}
	}
	if !found {
		t.Fatalf("admin missing from /api/users: %v", body)
	}

	// A later login refreshes the timestamp rather than leaving the first one.
	first := *after.LastLoginAt
	time.Sleep(3 * time.Millisecond)
	_ = login(t, env.app)
	second := findStoredAdmin(t, env.p).LastLoginAt
	if second == nil || !second.After(first) {
		t.Fatalf("last login time not refreshed: first=%v second=%v", first, second)
	}
}
