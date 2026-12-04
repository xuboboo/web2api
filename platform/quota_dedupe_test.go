package platform

import (
	"net/http"
	"testing"
)

// The quota pre-check must count DISTINCT URLs with the same normalization
// core uses. Submitting 5 equivalent spellings of one page used to reserve 5
// units (and could 429) while only 1 was actually queried and billed.
func TestAPIKeyGuardQuotaPrecheckDedupesNormalizedURLs(t *testing.T) {
	env := newTestEnv(t, http.StatusOK, false)
	token := login(t, env.app)
	_, key := createKey(t, env, token, "dedupe", 1)

	body := map[string]any{
		"urls": []string{
			"https://example.test/a",
			"https://EXAMPLE.TEST/a/",
			"https://example.test:443/a",
			" https://example.test/a ",
			"http://example.test/a", // scheme is ignored by the normalization key → still one page
		},
		"engines": []string{"baidu"},
	}
	status, resp := doJSON(t, env.app, http.MethodPost, "/v1/index/check", body, keyHeaders(key))
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d: %v", status, resp)
	}
	meta, _ := resp["meta"].(map[string]any)
	if meta == nil || meta["units"] != float64(1) {
		t.Fatalf("all 5 spellings normalize to 1 page, units should be 1, got %v", resp)
	}

	_, q := doJSON(t, env.app, http.MethodGet, "/v1/quota", nil, keyHeaders(key))
	if q["used_today"] != float64(1) {
		t.Fatalf("used_today should be 1 (not 5), got %v", q)
	}
}
