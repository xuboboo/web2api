package platform

import (
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/xuboboo/web2api/core"
)

// CSRF defence-in-depth: the console is same-origin and the admin session
// lives in an httpOnly cookie. A cross-site write must be refused even if a
// browser ignores SameSite; Bearer clients (no Origin/Sec-Fetch-Site) and GET
// requests are unaffected. Each case uses a fresh env so quota/rate limits
// and prior writes cannot influence the result.
func TestCSRFGuardOnAdminWrites(t *testing.T) {
	cases := []struct {
		name, origin, site string
		want               int
		wantReason         string
	}{
		{"bearer without Origin", "", "", 200, ""},
		{"same-origin browser", "http://example.com", "same-origin", 200, ""},
		{"cross-site Sec-Fetch-Site", "https://evil.example", "cross-site", 403, "csrf"},
		{"cross-origin Origin", "https://evil.example", "", 403, "csrf"},
		{"same-site different origin", "https://console.example.com", "same-site", 403, "csrf"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t, http.StatusOK, false)
			app := fiber.New(fiber.Config{ErrorHandler: core.JSONErrorMiddleware()})
			env.p.RegisterAdmin(app, nil, nil)
			token := login(t, app)
			headers := adminHeaders(token)
			if tc.origin != "" {
				headers["Origin"] = tc.origin
			}
			if tc.site != "" {
				headers["Sec-Fetch-Site"] = tc.site
			}
			status, body := doJSON(t, app, http.MethodPost, "/api/blacklist", map[string]any{
				"kind": "ip", "value": "203.0.113.55", "reason": "csrf probe", "force": true,
			}, headers)
			if status != tc.want {
				t.Fatalf("%s: status=%d want %d body=%v", tc.name, status, tc.want, body)
			}
			if tc.wantReason != "" && body["reason"] != tc.wantReason {
				t.Fatalf("%s: reason=%v want csrf", tc.name, body["reason"])
			}
		})
	}
}

// GET is never CSRF-checked: a cross-site probe still reads normally.
func TestCSRFGuardSkipsReads(t *testing.T) {
	env := newTestEnv(t, http.StatusOK, false)
	app := fiber.New()
	env.p.RegisterAdmin(app, nil, nil)
	token := login(t, app)
	headers := adminHeaders(token)
	headers["Origin"] = "https://evil.example"
	headers["Sec-Fetch-Site"] = "cross-site"
	status, body := doJSON(t, app, http.MethodGet, "/api/me", nil, headers)
	requireStatus(t, status, http.StatusOK, body, "GET unaffected by CSRF guard")
}

// Login must also reject cross-site requests: an attacker-style form post to
// /api/auth/login could otherwise bind the victim's browser to a chosen account.
func TestCSRFGuardOnLogin(t *testing.T) {
	env := newTestEnv(t, http.StatusOK, false)
	app := fiber.New(fiber.Config{ErrorHandler: core.JSONErrorMiddleware()})
	env.p.RegisterAdmin(app, nil, nil)
	status, body := doJSON(t, app, http.MethodPost, "/api/auth/login",
		map[string]string{"username": "admin", "password": "pw-123"},
		map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"})
	requireStatus(t, status, http.StatusForbidden, body, "cross-site login")
}
