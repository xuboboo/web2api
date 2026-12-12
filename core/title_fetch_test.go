package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestReadPageTitle(t *testing.T) {
	for _, tc := range []struct{ html, want string }{
		{`<!-- <title>ignore</title> --><script>const fake = "<title>ignore</title>";</script><TITLE> A &amp; B </TITLE><title>later</title>`, "A & B"},
		{`<title>raw <b>tag</b></title>`, "raw <b>tag</b>"},
		{`<title>partial title`, "partial title"},
		{`<title/>self-closing title</title>`, "self-closing title"},
		{`<p>No title</p>`, ""},
	} {
		title, err := readPageTitle(strings.NewReader(tc.html))
		if err != nil || title != tc.want {
			t.Errorf("title for %q = %q, %v, want %q", tc.html, title, err, tc.want)
		}
	}
}

func TestReadPageTitleStopsBeforeResponseTail(t *testing.T) {
	prefix, err := simplifiedchinese.GBK.NewEncoder().String(`<meta charset="gbk"><title>网页标题 &amp; 测试</title>`)
	if err != nil {
		t.Fatal(err)
	}
	input := strings.NewReader(prefix + strings.Repeat(" ", 128<<10))
	reader, err := charset.NewReader(io.LimitReader(input, pageTitleMaxBytes), "text/html")
	if err != nil {
		t.Fatal(err)
	}
	title, err := readPageTitle(reader)
	if err != nil || title != "网页标题 & 测试" {
		t.Fatalf("title = %q, %v", title, err)
	}
	bytesRead := int(input.Size()) - input.Len()
	t.Logf("read %d of %d response bytes", bytesRead, input.Size())
	if bytesRead >= 8<<10 {
		t.Fatalf("read %d bytes for a title at the start of a %d-byte response", bytesRead, input.Size())
	}
}

type testNetIPResolver func(context.Context, string, string) ([]netip.Addr, error)

func (f testNetIPResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	return f(ctx, network, host)
}

func TestNormalizePageTitle(t *testing.T) {
	cases := []struct{ in, want string }{
		{"CrowdStrike 收购 Zscaler：439亿美元，1.135换1股_华军软件园", "CrowdStrike 收购 Zscaler：439亿美元，1.135换1股"},
		{"某标题 - 站点名", "某标题"},
		{"标题A | 站点B", "标题A"},
		{"  多  空格  标题  ", "多 空格 标题"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := normalizePageTitle(tc.in); got != tc.want {
			t.Errorf("normalizePageTitle(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPageTitleCacheRespectsTTLAndNegatives(t *testing.T) {
	ResetPageTitleCache()
	secure := pageTitleKey{url: "https://example.test/a"}
	insecure := pageTitleKey{url: secure.url, insecure: true}
	negative := pageTitleKey{url: "https://example.test/b"}
	pageTitleCache.Lock()
	storePageTitleLocked(secure, pageTitleEntry{title: "标题甲", ok: true, at: time.Now()})
	storePageTitleLocked(negative, pageTitleEntry{at: time.Now(), reason: "probe failed"})
	gotPositive, positiveFound := cachedPageTitleLocked(secure)
	gotNegative, negativeFound := cachedPageTitleLocked(negative)
	_, insecureFound := cachedPageTitleLocked(insecure)
	pageTitleCache.Unlock()
	if !positiveFound || !gotPositive.ok || gotPositive.title != "标题甲" {
		t.Fatalf("positive cache miss: %+v found=%v", gotPositive, positiveFound)
	}
	if !negativeFound || gotNegative.ok {
		t.Fatal("negative cache entry must be a cached miss")
	}
	if insecureFound {
		t.Fatal("TLS modes should not share a title cache entry")
	}
	ResetPageTitleCache()
	pageTitleCache.Lock()
	_, stillCached := cachedPageTitleLocked(secure)
	pageTitleCache.Unlock()
	if stillCached {
		t.Fatal("reset must clear the cache")
	}
}

func TestFetchPageTitleReusesNegativeResultUntilExpiry(t *testing.T) {
	ResetPageTitleCache()
	t.Cleanup(ResetPageTitleCache)

	const target = "https://negative.web2api.test/article"
	lookups := 0
	ctx := context.WithValue(t.Context(), guardedNetworkHooksKey{}, guardedNetworkHooks{
		resolver: testNetIPResolver(func(context.Context, string, string) ([]netip.Addr, error) {
			lookups++
			return nil, errors.New("DNS unavailable")
		}),
	})
	for i := 0; i < 2; i++ {
		if title, ok := FetchPageTitle(ctx, target, Query{}); ok || title != "" {
			t.Fatalf("negative probe returned title %q, ok %v", title, ok)
		}
	}
	// A failed probe is retried once before the negative result is cached.
	if lookups != pageTitleProbeAttempts {
		t.Fatalf("DNS lookups = %d, want %d", lookups, pageTitleProbeAttempts)
	}
	pageTitleCache.Lock()
	key := pageTitleKey{url: target}
	entry := pageTitleCache.entries[key]
	entry.at = time.Now().Add(-pageTitleNegativeTTL - time.Second)
	pageTitleCache.entries[key] = entry
	pageTitleCache.Unlock()
	FetchPageTitle(ctx, target, Query{})
	if lookups != 2*pageTitleProbeAttempts {
		t.Fatalf("DNS lookups after expiry = %d, want %d", lookups, 2*pageTitleProbeAttempts)
	}
}

func TestFetchPageTitleSharesConcurrentProbeAndHonorsCallerCancellation(t *testing.T) {
	ResetPageTitleCache()
	t.Cleanup(ResetPageTitleCache)
	firstLookup := make(chan struct{})
	release := make(chan struct{})
	var lookups atomic.Int32
	ctx := context.WithValue(t.Context(), guardedNetworkHooksKey{}, guardedNetworkHooks{
		resolver: testNetIPResolver(func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
			if lookups.Add(1) == 1 {
				close(firstLookup)
			}
			select {
			case <-release:
				return nil, errors.New("upstream DNS unavailable")
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}),
	})
	const target = "https://parallel-title.web2api.test/article"
	var probes sync.WaitGroup
	probes.Go(func() { FetchPageTitle(ctx, target, Query{}) })
	select {
	case <-firstLookup:
	case <-time.After(time.Second):
		t.Fatal("expected the shared probe to start")
	}
	for range 12 {
		probes.Go(func() { FetchPageTitle(ctx, target, Query{}) })
	}
	cancelled, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if title, ok := FetchPageTitle(cancelled, target, Query{}); ok || title != "" {
		t.Error("cancelled caller should stop waiting")
	}
	if got := lookups.Load(); got != 1 {
		t.Errorf("while the first lookup is pending, got %d DNS lookups, want one", got)
	}
	close(release)
	probes.Wait()
	if got := lookups.Load(); got != pageTitleProbeAttempts {
		t.Fatalf("all callers should share one retry budget, got %d DNS lookups", got)
	}
}

func TestCancelledTitleProbeDoesNotCacheAMiss(t *testing.T) {
	ResetPageTitleCache()
	t.Cleanup(ResetPageTitleCache)
	firstLookup := make(chan struct{})
	var lookups atomic.Int32
	ctx := context.WithValue(t.Context(), guardedNetworkHooksKey{}, guardedNetworkHooks{
		resolver: testNetIPResolver(func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
			if lookups.Add(1) == 1 {
				close(firstLookup)
				<-ctx.Done()
			}
			return nil, errors.New("upstream DNS unavailable")
		}),
	})
	const target = "https://cancelled-title.web2api.test/article"
	ownerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var probes sync.WaitGroup
	probes.Go(func() { FetchPageTitle(ownerCtx, target, Query{}) })
	select {
	case <-firstLookup:
	case <-time.After(time.Second):
		t.Fatal("expected the shared probe to start")
	}
	probes.Go(func() { FetchPageTitle(ctx, target, Query{}) })
	cancel()
	probes.Wait()
	if got := lookups.Load(); got != 1+pageTitleProbeAttempts {
		t.Fatalf("surviving caller should get a fresh retry budget, got %d DNS lookups", got)
	}
}

func TestFetchPageTitleStopsOnPublisherRateLimit(t *testing.T) {
	ResetPageTitleCache()
	t.Cleanup(ResetPageTitleCache)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "180")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(upstream.Close)
	ctx := context.WithValue(t.Context(), guardedNetworkHooksKey{}, guardedNetworkHooks{
		resolver: testNetIPResolver(func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
		}),
		dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
		},
	})
	target := "http://limited-title.web2api.test/article"
	started := time.Now()
	for range 2 {
		if title, ok := FetchPageTitle(ctx, target, Query{}); ok || title != "" {
			t.Fatalf("rate-limited page returned a title: %q, %v", title, ok)
		}
	}
	pageTitleCache.Lock()
	entry, found := cachedPageTitleLocked(pageTitleKey{url: target})
	pageTitleCache.Unlock()
	if !found || entry.ok || entry.until.Sub(started) < 3*time.Minute || calls.Load() != 1 {
		t.Fatalf("expected one publisher request and a three-minute wait, got %+v, found=%v, calls=%d", entry, found, calls.Load())
	}
}

// A transient DNS failure must not turn into a false "not indexed": the probe
// retries once and uses the successfully fetched title for the SERP query.
func TestFetchPageTitleRetriesTransientFailure(t *testing.T) {
	ResetPageTitleCache()
	t.Cleanup(ResetPageTitleCache)

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html><head><title>retried article title</title></head></html>"))
	}))
	defer target.Close()
	publicURL, err := url.Parse(target.URL)
	if err != nil {
		t.Fatal(err)
	}
	var lookups atomic.Int32
	resolver := testNetIPResolver(func(context.Context, string, string) ([]netip.Addr, error) {
		if lookups.Add(1) == 1 {
			return nil, errors.New("transient DNS failure")
		}
		return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
	})
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if host != "1.1.1.1" {
			return nil, fmt.Errorf("unexpected dial address %q", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, target.Listener.Addr().String())
	}
	ctx := context.WithValue(t.Context(), guardedNetworkHooksKey{}, guardedNetworkHooks{
		resolver: resolver, dial: dial,
	})
	title, ok := FetchPageTitle(ctx, "http://retry.web2api.test:"+publicURL.Port()+"/article", Query{})
	if !ok || title != "retried article title" {
		t.Fatalf("retry probe = %q, %v; want the real title", title, ok)
	}
	if lookups.Load() < 2 {
		t.Fatalf("DNS lookups = %d, want a retry after the transient failure", lookups.Load())
	}
}

func TestFetchPageTitleEmptyURL(t *testing.T) {
	if _, ok := FetchPageTitle(t.Context(), "   ", Query{}); ok {
		t.Fatal("empty target URL must not produce a title")
	}
}

func TestGuardedTitleProbeDoesNotUseRemoteProxy(t *testing.T) {
	q := guardedTitleProbeQuery(Query{
		ProxyURL: "http://proxy.example:8080",
		Text:     "must not leak into the target GET",
	})
	if q.ProxyURL != "" || !q.GuardPrivateNetworks || q.Text != "" {
		t.Fatalf("unsafe title-probe query: proxy=%q guarded=%v text=%q", q.ProxyURL, q.GuardPrivateNetworks, q.Text)
	}
}

// Exercise the full title-probe path with an isolated DNS answer, HTTP target,
// and proxy. The first lookup passes validation as public; the second lookup
// rebinds to loopback. The guarded transport must refuse before dialing, and
// neither the private target nor the configured proxy may receive a request.
func TestFetchPageTitleDNSRebindingCannotReachPrivateTargetOrProxy(t *testing.T) {
	ResetPageTitleCache()
	t.Cleanup(ResetPageTitleCache)

	var publicHits, privateHits, proxyHits atomic.Int32
	publicTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		publicHits.Add(1)
		_, _ = w.Write([]byte("<html><head><title>public article title</title></head></html>"))
	}))
	defer publicTarget.Close()
	privateTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		privateHits.Add(1)
		_, _ = w.Write([]byte("<html><head><title>internal admin title</title></head></html>"))
	}))
	defer privateTarget.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyHits.Add(1)
		_, _ = w.Write([]byte("<html><head><title>proxy response must not be used</title></head></html>"))
	}))
	defer proxy.Close()

	publicURL, err := url.Parse(publicTarget.URL)
	if err != nil {
		t.Fatal(err)
	}
	targetURL := "http://rebind.web2api.test:" + publicURL.Port() + "/article"
	publicIP := netip.MustParseAddr("1.1.1.1")
	privateIP := netip.MustParseAddr("127.0.0.1")
	var lookups atomic.Int32
	resolver := testNetIPResolver(func(context.Context, string, string) ([]netip.Addr, error) {
		if lookups.Add(1) == 1 {
			return []netip.Addr{publicIP}, nil
		}
		return []netip.Addr{privateIP}, nil
	})

	var dials atomic.Int32
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		dials.Add(1)
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if host != publicIP.String() {
			return nil, fmt.Errorf("transport tried to dial unvetted address %q", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, publicTarget.Listener.Addr().String())
	}
	ctx := context.WithValue(t.Context(), guardedNetworkHooksKey{}, guardedNetworkHooks{
		resolver: resolver,
		dial:     dial,
	})
	if title, ok := FetchPageTitle(ctx, targetURL, Query{ProxyURL: proxy.URL}); ok {
		t.Fatalf("DNS rebinding probe returned title %q; it must fail closed", title)
	}
	if got := lookups.Load(); got < 2 {
		t.Fatalf("expected validation and dial-time DNS lookups, got %d", got)
	}
	if got := dials.Load(); got != 0 {
		t.Fatalf("transport dialed %d time(s) after the address rebound to loopback", got)
	}
	if got := publicHits.Load(); got != 0 {
		t.Fatalf("public fixture received %d request(s) after rebinding", got)
	}
	if got := privateHits.Load(); got != 0 {
		t.Fatalf("private fixture received %d guarded request(s)", got)
	}
	if got := proxyHits.Load(); got != 0 {
		t.Fatalf("remote proxy received %d title-probe request(s)", got)
	}
}

// The same isolated transport must still fetch a title when DNS remains
// public, proving the rebinding protection does not disable normal probes.
// The original query keeps its proxy for the URL-phrase SERP fallback.
func TestGuardedTitleProbePublicPathAndFallbackRemainUsable(t *testing.T) {
	ResetPageTitleCache()
	t.Cleanup(ResetPageTitleCache)

	var publicHits, proxyHits atomic.Int32
	publicTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		publicHits.Add(1)
		_, _ = w.Write([]byte("<html><head><title>public article title</title></head></html>"))
	}))
	defer publicTarget.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()

	publicURL, err := url.Parse(publicTarget.URL)
	if err != nil {
		t.Fatal(err)
	}
	targetURL := "http://public.web2api.test:" + publicURL.Port() + "/article"
	publicIP := netip.MustParseAddr("1.1.1.1")
	resolver := testNetIPResolver(func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{publicIP}, nil
	})
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if host != publicIP.String() {
			return nil, fmt.Errorf("transport tried to dial %q, want the validated public IP", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, publicTarget.Listener.Addr().String())
	}
	ctx := context.WithValue(t.Context(), guardedNetworkHooksKey{}, guardedNetworkHooks{
		resolver: resolver,
		dial:     dial,
	})
	runtime := Query{ProxyURL: proxy.URL}
	if title, ok := FetchPageTitle(ctx, targetURL, runtime); !ok || title != "public article title" {
		t.Fatalf("public path title = %q, ok=%v", title, ok)
	}
	if got := publicHits.Load(); got != 1 {
		t.Fatalf("public fixture hits = %d, want 1", got)
	}
	if got := proxyHits.Load(); got != 0 {
		t.Fatalf("proxy hits = %d, want 0 for title probe", got)
	}
	if runtime.ProxyURL != proxy.URL {
		t.Fatalf("FetchPageTitle mutated the caller query proxy to %q", runtime.ProxyURL)
	}
	fallback := IndexCheckQuery(targetURL, runtime)
	if fallback.ProxyURL != proxy.URL || fallback.Text != targetURL {
		t.Fatalf("URL-phrase fallback query lost its proxy or target: %+v", fallback)
	}
}

// The title probe target comes from the API caller, so the probe must refuse
// loopback/private/link-local destinations (SSRF). Without this the server would
// happily GET its own admin API or a cloud metadata endpoint on the caller's
// behalf.
func TestFetchPageTitleRejectsPrivateTargets(t *testing.T) {
	ResetPageTitleCache()
	t.Cleanup(ResetPageTitleCache)

	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write([]byte("<html><head><title>internal-admin</title></head></html>"))
	}))
	defer srv.Close()

	cases := []string{
		srv.URL, // 127.0.0.1
		"http://169.254.169.254/latest/meta-data/", // link-local / cloud metadata
		"http://10.0.0.1/",                         // RFC1918
		"http://[::1]/",                            // IPv6 loopback
	}
	for _, target := range cases {
		title, ok := FetchPageTitle(t.Context(), target, Query{})
		if ok {
			t.Errorf("FetchPageTitle(%q) returned %q; private targets must be refused", target, title)
		}
	}
	if hits != 0 {
		t.Fatalf("guarded probe still reached the loopback server %d time(s)", hits)
	}

	// A blocked probe must be remembered as a negative result, not retried on
	// every unit of a batch.
	pageTitleCache.Lock()
	got, found := cachedPageTitleLocked(pageTitleKey{url: srv.URL})
	pageTitleCache.Unlock()
	if !found || got.ok {
		t.Fatal("blocked probe must cache a miss")
	}
}
