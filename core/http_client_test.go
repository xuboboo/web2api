package core

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type trackingBody struct {
	io.Reader
	closed bool
}

func (b *trackingBody) Close() error {
	b.closed = true
	return nil
}

func TestDrainAndCloseResponseDrainsAndCloses(t *testing.T) {
	body := &trackingBody{Reader: strings.NewReader("unread payload")}
	resp := &http.Response{Body: body}

	DrainAndCloseResponse(resp)

	if !body.closed {
		t.Fatal("expected body to be closed")
	}

	n, err := body.Read(make([]byte, 1))
	if err != io.EOF || n != 0 {
		t.Fatalf("expected body drained to EOF, got n=%d err=%v", n, err)
	}
}

func TestDrainAndCloseResponseStopsAtBudgetOrRateLimit(t *testing.T) {
	for _, tc := range []struct {
		status        int
		contentLength int64
		wantRead      int
	}{
		{http.StatusOK, -1, maxResponseDrainBytes},
		{http.StatusOK, maxResponseDrainBytes + 1024, 0},
		{http.StatusTooManyRequests, -1, 0},
	} {
		reader := strings.NewReader(strings.Repeat("x", maxResponseDrainBytes+1024))
		body := &trackingBody{Reader: reader}
		DrainAndCloseResponse(&http.Response{Body: body, StatusCode: tc.status, ContentLength: tc.contentLength})
		if got := int(reader.Size()) - reader.Len(); got != tc.wantRead || !body.closed {
			t.Errorf("status=%d length=%d read=%d (want %d), closed=%t", tc.status, tc.contentLength, got, tc.wantRead, body.closed)
		}
	}
}

func TestReadRawSearchBodyRejectsOversizeWithoutReturningPartialHTML(t *testing.T) {
	payload := strings.Repeat("x", maxRawSearchBodyBytes+2)
	for _, tc := range []struct {
		name          string
		contentLength int64
		payload       string
		wantRead      int
		wantErr       error
	}{
		{"declared oversize", int64(len(payload)), payload, 0, ErrParser},
		{"streamed oversize", -1, payload, maxRawSearchBodyBytes + 1, ErrParser},
		{"decompressed oversize", 256, payload, maxRawSearchBodyBytes + 1, ErrParser},
		{"at limit", -1, payload[:maxRawSearchBodyBytes], maxRawSearchBodyBytes, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := strings.NewReader(tc.payload)
			body, err := ReadRawSearchBody(&http.Response{Body: io.NopCloser(reader), StatusCode: http.StatusOK, ContentLength: tc.contentLength})
			if !errors.Is(err, tc.wantErr) || int(reader.Size())-reader.Len() != tc.wantRead {
				t.Fatalf("got %d bytes and error %v, want %d bytes and error %v", int(reader.Size())-reader.Len(), err, tc.wantRead, tc.wantErr)
			}
			if err != nil && len(body) != 0 {
				t.Fatalf("oversize response leaked %d bytes of partial HTML", len(body))
			}
			if err == nil && len(body) != tc.wantRead {
				t.Fatalf("received %d bytes of body, want %d", len(body), tc.wantRead)
			}
		})
	}
}

func TestRawSearchRequestBoundsDecodedHTTPBody(t *testing.T) {
	var compressed bytes.Buffer
	zip := gzip.NewWriter(&compressed)
	if _, err := io.WriteString(zip, strings.Repeat("x", maxRawSearchBodyBytes+1)); err != nil {
		t.Fatal(err)
	}
	if err := zip.Close(); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.Itoa(compressed.Len()))
		_, _ = w.Write(compressed.Bytes())
	}))
	t.Cleanup(upstream.Close)
	resp, err := RawSearchRequest(t.Context(), upstream.URL, Query{})
	if err != nil {
		t.Fatal(err)
	}
	defer DrainAndCloseResponse(resp)
	body, err := ReadRawSearchBody(resp)
	if !errors.Is(err, ErrParser) || len(body) != 0 {
		t.Fatalf("decoded body should exceed the search limit: received %d bytes, err=%v", len(body), err)
	}
}

func TestClassifySearchHTTPStatus(t *testing.T) {
	tests := []struct {
		name   string
		status int
		want   error
	}{
		{name: "unknown browser status", status: 0, want: nil},
		{name: "ok", status: http.StatusOK, want: nil},
		{name: "blocked", status: http.StatusForbidden, want: ErrBlocked},
		{name: "rate limited", status: http.StatusTooManyRequests, want: ErrRateLimited},
		{name: "server error", status: http.StatusBadGateway, want: ErrBlocked},
		{name: "unexpected status", status: http.StatusNotFound, want: ErrParser},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ClassifySearchHTTPStatus(tt.status)
			if tt.want == nil {
				if err != nil {
					t.Fatalf("expected nil error, got %v", err)
				}
				return
			}
			if !errors.Is(err, tt.want) {
				t.Fatalf("expected %v, got %v", tt.want, err)
			}
		})
	}
}

func TestReadRawSearchBodyCaptchaRedirect(t *testing.T) {
	cases := []struct {
		name     string
		location string
		want     error
	}{
		{name: "360 captcha", location: "http://qcaptcha.so.com/?ret=...", want: ErrCaptcha},
		{name: "sogou captcha", location: "https://www.sogou.com/captcha/?m=1", want: ErrCaptcha},
		{name: "antispider", location: "https://www.so.com/antispider", want: ErrCaptcha},
		{name: "normal redirect is parser failure in raw mode", location: "https://www.example.com/search?q=x", want: ErrParser},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": []string{tc.location}},
				Body:       io.NopCloser(strings.NewReader("")),
			}
			_, err := ReadRawSearchBody(resp)
			if tc.want == nil {
				if err != nil {
					t.Fatalf("expected nil error, got %v", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("expected %v, got %v", tc.want, err)
			}
		})
	}
}

func TestDrainAndCloseResponseNilSafe(t *testing.T) {
	DrainAndCloseResponse(nil)
	DrainAndCloseResponse(&http.Response{})
}

func TestRawHTTPClientTracksNetworkBytes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("payload"))
	}))
	defer server.Close()

	client, err := NewRawHTTPClient(Query{})
	if err != nil {
		t.Fatalf("new raw client: %v", err)
	}

	ctx := WithNetworkUsage(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer DrainAndCloseResponse(resp)

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if string(body) != "payload" {
		t.Fatalf("unexpected body: %q", string(body))
	}
	if got := NetworkBytesFromContext(ctx); got < int64(len(body)) {
		t.Fatalf("expected tracked bytes >= body length, got %d", got)
	}
}

func TestRawHTTPClientAppliesBrowserHeaderDefaults(t *testing.T) {
	resetRawHTTPClientCache(t)

	var userAgent, acceptLanguage, secCHUA string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userAgent = r.Header.Get("User-Agent")
		acceptLanguage = r.Header.Get("Accept-Language")
		secCHUA = r.Header.Get("Sec-CH-UA")
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	client, err := NewRawHTTPClient(Query{LangCode: "fr", Region: "FR"})
	if err != nil {
		t.Fatalf("new raw client: %v", err)
	}

	ctx := WithBrowserProfileUsage(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	DrainAndCloseResponse(resp)

	if userAgent == "" || strings.Contains(userAgent, "Go-http-client") {
		t.Fatalf("unexpected User-Agent %q", userAgent)
	}
	if want := BuildAcceptLanguageHeader("fr-FR"); acceptLanguage != want {
		t.Fatalf("Accept-Language = %q, want %q", acceptLanguage, want)
	}
	if secCHUA == "" {
		t.Fatal("expected Sec-CH-UA to be set")
	}
	if ids := BrowserProfileIDsFromContext(ctx); len(ids) != 1 || ids[0] == "" {
		t.Fatalf("expected one recorded profile id, got %v", ids)
	}
}

func TestRawHTTPClientGuardRejectsInitialPrivateURLWithProxy(t *testing.T) {
	client, err := NewRawHTTPClient(Query{
		ProxyURL:             "http://127.0.0.1:1",
		GuardPrivateNetworks: true,
	})
	if err != nil {
		t.Fatalf("new raw client: %v", err)
	}

	resp, err := client.Get("http://127.0.0.1/")
	DrainAndCloseResponse(resp)
	if !errors.Is(err, ErrTargetNotAllowed) {
		t.Fatalf("expected target guard error, got %v", err)
	}
}

func TestRawHTTPClientProxyAuthError(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusProxyAuthRequired)
		_, _ = w.Write([]byte("proxy auth required"))
	}))
	defer proxy.Close()

	client, err := NewRawHTTPClient(Query{ProxyURL: proxy.URL})
	if err != nil {
		t.Fatalf("new raw client: %v", err)
	}

	ctx := WithNetworkUsage(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://example.com/", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := client.Do(req)
	DrainAndCloseResponse(resp)
	if !errors.Is(err, ErrProxyAuth) {
		t.Fatalf("expected proxy auth error, got %v", err)
	}
}

// TestRawSearchRequestReusesPooledClient checks that same-profile calls share
// one connection and a stable Chrome UA. Bytes/headers are covered elsewhere.
func TestRawSearchRequestReusesPooledClient(t *testing.T) {
	resetRawHTTPClientCache(t)

	var connCount atomic.Int32
	var mu sync.Mutex
	var userAgents []string

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		userAgents = append(userAgents, r.Header.Get("User-Agent"))
		mu.Unlock()
		_, _ = w.Write([]byte("ok"))
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connCount.Add(1)
		}
	}
	server.Start()
	defer server.Close()

	query := Query{LangCode: "de", Region: "DE"}
	for i := 0; i < 2; i++ {
		ctx := WithEngine(WithBrowserProfileUsage(context.Background()), "google")
		readRawSearchBodyForTest(t, ctx, server.URL, query)
		if ids := BrowserProfileIDsFromContext(ctx); len(ids) != 1 || ids[0] == "" {
			t.Fatalf("request %d recorded profile ids %v, want exactly one", i, ids)
		}
	}

	if got := connCount.Load(); got != 1 {
		t.Fatalf("expected one reused TCP connection, got %d", got)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(userAgents) != 2 {
		t.Fatalf("expected two captured User-Agents, got %d", len(userAgents))
	}
	if userAgents[0] == "" || strings.Contains(userAgents[0], "Go-http-client") || userAgents[0] != userAgents[1] {
		t.Fatalf("expected stable Chrome User-Agent, got %q then %q", userAgents[0], userAgents[1])
	}
}

// TestRawRequestProfilesRoundRobinCoherently checks rotation hits every Chrome
// major and keeps UA major == Sec-CH-UA major == TLS fingerprint.
func TestRawRequestProfilesRoundRobinCoherently(t *testing.T) {
	tlsByMajor := map[int]string{}
	for _, p := range rawChromeProfiles {
		tlsByMajor[p.major] = p.tls.GetClientHelloStr()
	}

	seen := map[int]bool{}
	for i := 0; i < 200; i++ {
		ctx := WithProxyLaneKey(WithEngine(context.Background(), "google"),
			ProxyLaneKey{Engine: "google", SessionID: "sid-" + strconv.Itoa(i)})

		profile := rawRequestProfileFor(ctx, Query{Region: "US"})
		major, err := strconv.Atoi(chromeMajorVersion(extractChromeVersion(profile.userAgent)))
		if err != nil {
			t.Fatalf("raw User-Agent has no Chrome major: %q", profile.userAgent)
		}
		wantTLS, ok := tlsByMajor[major]
		if !ok {
			t.Fatalf("UA major %d has no configured tls-client profile", major)
		}
		if profile.tlsProfile.GetClientHelloStr() != wantTLS {
			t.Fatalf("major %d: TLS fingerprint does not match UA", major)
		}
		if !strings.Contains(profile.secCHUA, `;v="`+strconv.Itoa(major)+`"`) {
			t.Fatalf("Sec-CH-UA %q does not match UA major %d", profile.secCHUA, major)
		}
		seen[major] = true
	}

	for _, p := range rawChromeProfiles {
		if !seen[p.major] {
			t.Fatalf("configured Chrome major %d never selected; seen=%v", p.major, seen)
		}
	}
}

func readRawSearchBodyForTest(t *testing.T, ctx context.Context, searchURL string, query Query) string {
	t.Helper()

	resp, err := RawSearchRequest(ctx, searchURL, query)
	if err != nil {
		t.Fatalf("raw search request: %v", err)
	}
	defer DrainAndCloseResponse(resp)

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read raw search body: %v", err)
	}
	return string(body)
}

func resetRawHTTPClientCache(t *testing.T) {
	t.Helper()

	rawHTTPClientCache.Lock()
	entries := rawHTTPClientCache.clients
	rawHTTPClientCache.clients = map[rawHTTPClientKey]*rawHTTPClientEntry{}
	rawHTTPClientCache.Unlock()

	for _, entry := range entries {
		entry.client.CloseIdleConnections()
	}
}

func TestRawClickRequestDoesNotFollowRedirects(t *testing.T) {
	resetRawHTTPClientCache(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/goto" {
			t.Error("destination page was fetched")
		}
		if r.Header.Get("Referer") != "http://"+r.Host+"/" || r.Header.Get("Sec-Fetch-Site") != "same-origin" {
			t.Errorf("unexpected click headers: %v", r.Header)
		}
		w.Header().Set("Location", "/destination")
		w.WriteHeader(http.StatusFound)
	}))
	defer server.Close()
	ctx := WithBrowserProfileUsage(context.Background())
	resp, err := rawClickRequest(ctx, server.URL+"/goto?url=token", Query{})
	if err != nil {
		t.Fatal(err)
	}
	DrainAndCloseResponse(resp)
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/destination" || calls.Load() != 1 {
		t.Fatalf("redirect followed: status=%d calls=%d location=%q", resp.StatusCode, calls.Load(), resp.Header.Get("Location"))
	}
	if ids := BrowserProfileIDsFromContext(ctx); len(ids) != 0 {
		t.Fatalf("click request changed SERP profile metadata: %v", ids)
	}
}
