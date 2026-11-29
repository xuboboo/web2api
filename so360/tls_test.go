package so360

import (
	"net/http"
	"testing"

	"github.com/xuboboo/web2api/core"
)

// TLS verification must follow the explicit server.insecure opt-in; the old
// x509-triggered newInsecureRedirectClient fallback (silent downgrade) is gone.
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
			if err := client.CheckRedirect(nil, nil); err != http.ErrUseLastResponse {
				t.Fatalf("CheckRedirect=%v want ErrUseLastResponse", err)
			}
		})
	}
}
