//go:build integration

package baidu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/xuboboo/web2api/core"
	"github.com/xuboboo/web2api/testutil"
	"github.com/xuboboo/web2api/testutil/ithelper"
	"golang.org/x/time/rate"
)

type rawStudySample struct {
	URL        string `json:"url"`
	Label      string `json:"label"`
	VerifiedAt string `json:"verified_at"`
	Source     string `json:"source"`
}

type rawStudyObservation struct {
	Verdict     *core.IndexCheckSuccess `json:"verdict,omitempty"`
	Error       string                  `json:"error,omitempty"`
	RetryAfter  int                     `json:"retry_after_seconds,omitempty"`
	Searches    int                     `json:"serp_queries"`
	ElapsedMS   int64                   `json:"elapsed_ms"`
	URLFallback bool                    `json:"url_fallback,omitempty"`
}

type rawStudyRow struct {
	Sample     rawStudySample                 `json:"sample"`
	Order      [3]string                      `json:"planned_order"`
	TitleFound *bool                          `json:"title_found,omitempty"`
	TitleMS    int64                          `json:"title_ms"`
	Results    map[string]rawStudyObservation `json:"results"`
}

type rawStudyReport struct {
	StartedAt time.Time       `json:"started_at"`
	Requested int             `json:"requested"`
	Stop      string          `json:"stop,omitempty"`
	Rows      []rawStudyRow   `json:"rows"`
	Summary   rawStudySummary `json:"summary"`
}

func readRawStudySamples(r io.Reader, now time.Time) ([]rawStudySample, error) {
	const maxManifestBytes = 128 << 10
	input := &io.LimitedReader{R: r, N: maxManifestBytes + 1}
	decoder := json.NewDecoder(input)
	decoder.DisallowUnknownFields()
	var samples []rawStudySample
	if err := decoder.Decode(&samples); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) || input.N == 0 {
		return nil, errors.New("expected a single manifest of at most 128 KiB")
	}
	if len(samples) == 0 {
		return nil, errors.New("manifest requires at least one sample")
	}
	seen := make(map[string]bool, len(samples))
	for i, sample := range samples {
		parsed, err := url.Parse(sample.URL)
		if err != nil || parsed.Hostname() == "" || parsed.User != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return nil, fmt.Errorf("sample %d requires an absolute HTTP(S) URL without credentials", i+1)
		}
		if seen[sample.URL] {
			return nil, fmt.Errorf("sample %d repeats a URL", i+1)
		}
		seen[sample.URL] = true
		switch sample.Label {
		case "positive", "negative", "unknown":
		default:
			return nil, fmt.Errorf("sample %d requires a positive, negative or unknown label", i+1)
		}
		if sample.Label != "unknown" || sample.VerifiedAt != "" {
			verified, err := time.Parse(time.RFC3339, sample.VerifiedAt)
			if err != nil || verified.After(now) || sample.Source == "" {
				return nil, fmt.Errorf("sample %d requires a verification timestamp and evidence source", i+1)
			}
		}
	}
	return samples, nil
}

type rawStudyEngine struct {
	*Baidu
	search func(context.Context, core.Query) ([]core.SearchResult, error)
	title  string
	calls  int
}

func (e *rawStudyEngine) IndexUsesTitleProbe() bool { return e.title != "" }

func (*rawStudyEngine) GetRateLimiter() *rate.Limiter { return nil }

func (e *rawStudyEngine) CheckIndexed(ctx context.Context, target string, runtime core.Query) ([]core.SearchResult, error) {
	phrase := target
	if e.title != "" {
		phrase = e.title
		core.RecordIndexProbeTitle(ctx, e.title)
	}
	e.calls++
	return e.search(ctx, core.IndexCheckQuery(phrase, runtime))
}

func runRawStudyArm(ctx context.Context, rs *core.ResilientSearcher, arm *rawStudyEngine, target string) rawStudyObservation {
	started := time.Now()
	units := core.RunIndexCheckUnits(ctx, rs, []core.SearchEngine{arm}, []string{target})
	result := rawStudyObservation{Searches: arm.calls, ElapsedMS: time.Since(started).Milliseconds()}
	var failure *core.IndexCheckEngineError
	result.Verdict, failure = units[0].Engines[arm.Name()].Verdict()
	if failure != nil {
		result.Error = failure.Code
		result.RetryAfter = failure.RetryAfterSeconds
	}
	return result
}

func TestReadRawStudySamples(t *testing.T) {
	const known = `{"url":"https://example.org/answer","label":"positive","verified_at":"2026-12-11T15:00:00Z","source":"independent evidence"}`
	const unknown = `{"url":"https://example.org/unknown","label":"unknown"}`
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name, input string
		valid       bool
	}{
		{"labeled and exploratory", "[" + known + "," + unknown + "]", true},
		{"repeated URL", "[" + known + "," + known + "]", false},
		{"unverified negative", `[{"url":"https://example.org/answer","label":"negative"}]`, false},
		{"future timestamp", "[" + strings.Replace(known, "2026-12-11", "2026-12-13", 1) + "]", false},
		{"credentials", "[" + strings.Replace(known, "example.org", "token@example.org", 1) + "]", false},
		{"trailing data", "[" + known + "]{}", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := readRawStudySamples(strings.NewReader(tc.input), now)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v, manifest error=%v", tc.valid, err)
			}
		})
	}
}

func TestRawStudyArmKeepsUnavailableSeparateFromMiss(t *testing.T) {
	engine := &Baidu{}
	const target = "https://example.org/answer"
	for _, tc := range []struct {
		name, code string
		rows       []core.SearchResult
		err        error
		indexed    bool
	}{
		{name: "hit", rows: []core.SearchResult{{URL: target}}, indexed: true},
		{name: "miss"},
		{name: "restricted", code: "blocked", err: core.ErrRateLimited},
		{name: "parser error", code: "parser_failure", err: core.ErrParser},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := core.DefaultResilientConfig()
			cfg.IndexRetry.MaxRetries = 0
			rs := core.NewResilientSearcher([]core.SearchEngine{engine}, cfg)
			arm := &rawStudyEngine{Baidu: engine, title: "Article headline", search: func(_ context.Context, query core.Query) ([]core.SearchResult, error) {
				if query.Text != "Article headline" {
					t.Errorf("arm did not use the verified title: %q", query.Text)
				}
				return tc.rows, tc.err
			}}
			got := runRawStudyArm(t.Context(), rs, arm, target)
			if got.Searches != 1 || got.Error != tc.code {
				t.Fatalf("unexpected study outcome: %+v", got)
			}
			if tc.err != nil {
				if got.Verdict != nil || rawStudyShouldStop(got.Error) != (tc.err == core.ErrRateLimited) {
					t.Fatalf("error must have no verdict and rate limits must stop: %+v", got)
				}
			} else if got.Verdict == nil || got.Verdict.Indexed != tc.indexed {
				t.Fatalf("unexpected verdict: %+v", got.Verdict)
			}
		})
	}
}

func rawStudyShouldStop(errorCode string) bool {
	switch errorCode {
	case "blocked", "captcha_detected", "engine_cooldown", "rate_limited", "circuit_open":
		return true
	default:
		return false
	}
}

// TestBaiduRawIndexStudy is opt-in and serial. Its browser arm uses the
// production browser parser without the automatic raw retry on a challenge.
func TestBaiduRawIndexStudy(t *testing.T) {
	testutil.RequireIntegration(t)
	file := testutil.RequireEnv(t, "WEB2API_BAIDU_RAW_STUDY_MANIFEST")
	manifest, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer manifest.Close()
	started := time.Now().UTC()
	samples, err := readRawStudySamples(manifest, started)
	if err != nil {
		t.Fatal(err)
	}
	report := rawStudyReport{StartedAt: started, Requested: len(samples), Rows: make([]rawStudyRow, 0, len(samples))}
	t.Cleanup(func() {
		report.Summary = summarizeRawStudy(report.Rows)
		data, err := json.Marshal(report)
		if err != nil {
			t.Error(err)
			return
		}
		t.Logf("study_report=%s", data)
	})
	engine := New(*ithelper.CreateBrowser(t), ithelper.EngineOptions())
	cfg := core.DefaultResilientConfig()
	cfg.IndexRetry.MaxRetries = 0
	rs := core.NewResilientSearcher([]core.SearchEngine{engine}, cfg)
	pace := rate.NewLimiter(rate.Every(12*time.Second), 1)
	for i, sample := range samples {
		row := runRawStudySample(t.Context(), sample, rawStudyOrder(i), engine, rs, pace, &report.Stop)
		report.Rows = append(report.Rows, row)
		if report.Stop != "" {
			t.Skipf("study stopped before completion: %s", report.Stop)
		}
	}
}

func rawStudyOrder(index int) [3]string {
	orders := [...][3]string{
		{"raw_url", "raw_title", "browser"},
		{"raw_title", "browser", "raw_url"},
		{"browser", "raw_url", "raw_title"},
		{"raw_url", "browser", "raw_title"},
		{"browser", "raw_title", "raw_url"},
		{"raw_title", "raw_url", "browser"},
	}
	return orders[index%len(orders)]
}

func runRawStudySample(ctx context.Context, sample rawStudySample, order [3]string, engine *Baidu, rs *core.ResilientSearcher, pace *rate.Limiter, stop *string) rawStudyRow {
	row := rawStudyRow{Sample: sample, Order: order, Results: make(map[string]rawStudyObservation, len(order))}
	observe := func(name string, arm *rawStudyEngine, fallback bool) bool {
		if err := pace.Wait(ctx); err != nil {
			*stop = "pacing_interrupted"
			return false
		}
		armCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		result := runRawStudyArm(armCtx, rs, arm, sample.URL)
		result.URLFallback = fallback
		row.Results[name] = result
		if rawStudyShouldStop(result.Error) {
			*stop = result.Error
			return false
		}
		return true
	}
	var title string
	for _, name := range order {
		if name != "raw_url" && row.TitleFound == nil {
			started := time.Now()
			var found bool
			title, found = core.FetchPageTitle(ctx, sample.URL, core.Query{})
			row.TitleMS = time.Since(started).Milliseconds()
			row.TitleFound = &found
		}
		arm := &rawStudyEngine{Baidu: engine, search: SearchRaw}
		switch name {
		case "raw_title":
			if title == "" {
				row.Results[name] = rawStudyObservation{Error: "title_unavailable"}
				continue
			}
			arm.title = title
		case "browser":
			arm.search = engine.searchBrowser
			arm.title = title
		}
		if !observe(name, arm, name == "browser" && title == "") {
			break
		}
	}
	return row
}

func TestRawStudyOrderBalancesPositions(t *testing.T) {
	seen := make(map[[3]string]bool)
	var positions [3]map[string]int
	for i := range positions {
		positions[i] = make(map[string]int)
	}
	for i := range 6 {
		order := rawStudyOrder(i)
		if seen[order] || rawStudyOrder(i+6) != order {
			t.Fatalf("invalid six-sample order cycle at %d: %v", i, order)
		}
		seen[order] = true
		for pos, name := range order {
			positions[pos][name]++
		}
	}
	for _, counts := range positions {
		if counts["raw_url"] != 2 || counts["raw_title"] != 2 || counts["browser"] != 2 {
			t.Fatalf("unbalanced strategy positions: %v", counts)
		}
	}
}
