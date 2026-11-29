package sogou

import (
	"net/http"
	"testing"

	"github.com/xuboboo/web2api/core"
)

// TLS verification must follow the explicit server.insecure opt-in. A silent
// downgrade on x509 errors (the old newInsecureRedirectClient fallback) made
// MITM certificates acceptable without operator consent; it is removed.
func TestRedirectClientTLSFollowsInsecureOptIn(t *testing.T) {
	for _, tc := range []struct {
		name     string
		insecure bool
		wantSkip bool
	}{
		{"default verifies", false, false},
		{"opt-in skips", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newRedirectClient(core.Query{Insecure: tc.insecure})
			transport, ok := client.Transport.(*http.Transport)
			if !ok || transport.TLSClientConfig == nil {
				t.Fatalf("unexpected transport: %T", client.Transport)
			}
			if got := transport.TLSClientConfig.InsecureSkipVerify; got != tc.wantSkip {
				t.Fatalf("InsecureSkipVerify=%v want %v", got, tc.wantSkip)
			}
			// CheckRedirect must still pin the interstitial (no implicit follows).
			if err := client.CheckRedirect(nil, nil); err != http.ErrUseLastResponse {
				t.Fatalf("CheckRedirect=%v want ErrUseLastResponse", err)
			}
		})
	}
}
