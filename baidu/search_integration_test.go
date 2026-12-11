//go:build integration
// +build integration

package baidu

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/xuboboo/web2api/core"
	"github.com/xuboboo/web2api/testutil"
	"github.com/xuboboo/web2api/testutil/ithelper"
)

func TestSearchBaidu(t *testing.T) {
	ithelper.RunEngineTests(t, func(b *core.Browser) core.SearchEngine {
		return New(*b, ithelper.EngineOptions())
	})
}

// TestBaiduRawIndexQueryPilot compares query strategies for one pre-verified
// sample. An unavailable response is recorded as an error, not a negative.
func TestBaiduRawIndexQueryPilot(t *testing.T) {
	testutil.RequireIntegration(t)
	target := testutil.RequireEnv(t, "WEB2API_BAIDU_RAW_PILOT_URL")
	parsed, err := url.Parse(target)
	if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		t.Fatal("WEB2API_BAIDU_RAW_PILOT_URL must be an absolute HTTP(S) URL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	runtime := core.Query{}
	run := func(strategy string, lookup func() ([]core.SearchResult, error), title string) error {
		started := time.Now()
		rows, err := lookup()
		if err != nil {
			t.Logf("strategy=%s error=%v elapsed_ms=%d", strategy, err, time.Since(started).Milliseconds())
			return err
		}
		verdict := core.EvaluateIndexSERP(ctx, target, rows, core.IndexResolveOptions{Query: runtime, Title: title, TitleMatch: title != ""})
		t.Logf("strategy=%s indexed=%t match=%s organic=%d elapsed_ms=%d", strategy, verdict.Indexed, verdict.Match, verdict.TotalResults, time.Since(started).Milliseconds())
		return nil
	}
	// Match the repository's default 5 requests/minute with burst 1.
	const interval = 12 * time.Second
	if err := run("raw_url", func() ([]core.SearchResult, error) {
		return SearchRaw(ctx, core.IndexCheckQuery(target, runtime))
	}, ""); core.IsProxyChallengeError(err) {
		t.Skip("upstream restricted the request, stopping the live pilot")
	}
	title, titleOK := core.FetchPageTitle(ctx, target, runtime)
	if !titleOK {
		t.Skip("the target page did not provide a usable title")
	}
	if err := core.SleepContext(ctx, interval); err != nil {
		t.Fatal(err)
	}
	if err := run("raw_title", func() ([]core.SearchResult, error) {
		return SearchRaw(ctx, core.IndexCheckQuery(title, runtime))
	}, title); core.IsProxyChallengeError(err) {
		t.Skip("upstream restricted the request, stopping the live pilot")
	}
	if err := core.SleepContext(ctx, interval); err != nil {
		t.Fatal(err)
	}
	engine := New(*ithelper.CreateBrowser(t), ithelper.EngineOptions())
	engine.IndexTitleProbe = true
	if err := run("browser", func() ([]core.SearchResult, error) {
		return engine.CheckIndexed(ctx, target, runtime)
	}, title); core.IsProxyChallengeError(err) {
		t.Skip("upstream restricted the browser baseline")
	}
}
