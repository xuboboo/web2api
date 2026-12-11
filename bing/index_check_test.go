package bing

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/xuboboo/web2api/core"
)

func mustFailFetch(t *testing.T) core.IndexCheckFetcher {
	t.Helper()
	return func(ctx context.Context, wrapped string, q core.Query) (*http.Response, error) {
		t.Errorf("unexpected network fetch for %q", wrapped)
		return nil, errors.New("network disabled in tests")
	}
}

func TestIndexVariantsRequireCompleteEvidenceForMiss(t *testing.T) {
	const target = "https://www.example.test/article/42"
	for _, finalHit := range []bool{false, true} {
		calls := 0
		results, err := checkIndexVariants(t.Context(), target, core.Query{}, func(context.Context, core.Query) ([]core.SearchResult, error) {
			calls++
			if calls == 2 {
				return nil, core.ErrParser
			}
			if calls == 3 && finalHit {
				return []core.SearchResult{{URL: target}}, nil
			}
			return []core.SearchResult{{URL: "https://www.example.test/other"}}, nil
		})
		if calls != 3 {
			t.Fatalf("searched %d query forms, want 3", calls)
		}
		if finalHit {
			if _, hit := core.IndexSERPContains(target, results); err != nil || !hit {
				t.Fatalf("later exact evidence should win: results=%v error=%v", results, err)
			}
		} else if !errors.Is(err, core.ErrParser) {
			t.Fatalf("incomplete negative lookup = %v, want parser failure", err)
		}
	}
}

func TestIndexVariantsStopOnChallenge(t *testing.T) {
	const target = "https://www.example.test/article/42"
	calls := 0
	_, err := checkIndexVariants(t.Context(), target, core.Query{}, func(context.Context, core.Query) ([]core.SearchResult, error) {
		calls++
		if calls == 1 {
			return nil, nil
		}
		return []core.SearchResult{{URL: target}}, core.ErrRateLimited
	})
	if calls != 2 || !errors.Is(err, core.ErrRateLimited) {
		t.Fatalf("calls=%d err=%v, want two calls and the rate limit", calls, err)
	}
}

func TestIndexVariantsPartialPageRequiresExactMatch(t *testing.T) {
	const target = "https://www.example.test/article/42"
	for _, url := range []string{target, "https://www.example.test/article/other"} {
		t.Run(url, func(t *testing.T) {
			rows, err := checkIndexVariants(t.Context(), target, core.Query{}, func(context.Context, core.Query) ([]core.SearchResult, error) {
				return []core.SearchResult{{URL: url}}, core.ErrParser
			})
			if url == target {
				if _, found := core.IndexSERPContains(target, rows); !found || err != nil {
					t.Fatalf("expected exact hit from partial page, got %v, %v", rows, err)
				}
			} else if !errors.Is(err, core.ErrParser) {
				t.Fatalf("expected parser failure from incomplete miss, got %v", err)
			}
		})
	}
}

func TestIndexVariantsTryFallbackAfterPrimaryResultsTimeout(t *testing.T) {
	const target = "https://www.example.test/article/42"
	attempts := 0
	results, err := checkIndexVariants(t.Context(), target, core.Query{}, func(context.Context, core.Query) ([]core.SearchResult, error) {
		attempts++
		if attempts == 1 {
			return nil, core.ErrSearchTimeout
		}
		return []core.SearchResult{{URL: target}}, nil
	})
	if _, hit := core.IndexSERPContains(target, results); err != nil || !hit || attempts != 2 {
		t.Fatalf("fallback after primary timeout: hit=%t attempts=%d err=%v", hit, attempts, err)
	}
}

func TestVerifyIndexByTitleRequiresExactDestination(t *testing.T) {
	const target = "https://www.example.test/article/42"
	const title = "A useful article title"
	other := core.SearchResult{URL: "https://www.example.test/article/43", Title: title}
	for _, tc := range []struct {
		name      string
		firstRows []core.SearchResult
		firstErr  error
		probeRows []core.SearchResult
		wantHit   bool
		wantProbe bool
		wantErr   error
	}{
		{"first pass hit", []core.SearchResult{{URL: target}}, nil, nil, true, false, nil},
		{"title finds exact URL", []core.SearchResult{other}, nil, []core.SearchResult{{URL: target, Title: title}}, true, true, nil},
		{"title recovers timeout", nil, core.ErrSearchTimeout, []core.SearchResult{{URL: target}}, true, true, nil},
		{"identical headline at different URL", nil, core.ErrSearchTimeout, []core.SearchResult{other}, false, true, core.ErrSearchTimeout},
		{"captcha stays an error", nil, core.ErrCaptcha, nil, false, false, core.ErrCaptcha},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probed := false
			results, err := verifyIndexByTitle(t.Context(), target, core.Query{}, tc.firstRows, tc.firstErr,
				func(_ context.Context, gotURL string, _ core.Query) (string, bool) {
					if gotURL != target {
						t.Fatalf("title URL = %s, want %s", gotURL, target)
					}
					return title, true
				},
				func(_ context.Context, q core.Query) ([]core.SearchResult, error) {
					probed = true
					if q.Text != title || q.Site != "www.example.test" {
						t.Fatalf("query = %+v", q)
					}
					return tc.probeRows, nil
				})
			_, hit := core.IndexSERPContains(target, results)
			if hit != tc.wantHit || probed != tc.wantProbe || !errors.Is(err, tc.wantErr) {
				t.Fatalf("hit=%t probe=%t err=%v", hit, probed, err)
			}
		})
	}
}

func TestVerifyIndexByTitleFindsShortHeadlineAfterFullHeadlineMiss(t *testing.T) {
	const target = "https://www.onlinedown.net/article/10049927.htm"
	const short = "NVDRIVER启动Windows版"
	const full = short + "，GTX750到RTX50的4项限制"
	const quoted = `site:onlinedown.net "` + short + `"`
	const siteAndID = `site:www.onlinedown.net "10049927" NVDRIVER`
	var searched []string
	fetch := func(context.Context, string, core.Query) (string, bool) { return full, true }
	search := func(_ context.Context, q core.Query) ([]core.SearchResult, error) {
		searched = append(searched, q.Text)
		if q.Text == quoted {
			return []core.SearchResult{{URL: target}}, nil
		}
		return []core.SearchResult{{URL: "https://www.onlinedown.net/article/10049926.htm"}}, nil
	}
	rows, err := verifyIndexByTitle(t.Context(), target, core.Query{}, nil, nil, fetch, search)
	if _, hit := core.IndexSERPContains(target, rows); err != nil || !hit || strings.Join(searched, "|") != siteAndID+"|"+full+"|"+quoted {
		t.Fatalf("short-headline lookup: hit=%t searched=%v err=%v", hit, searched, err)
	}
}

func TestVerifyIndexByTitleContinuesAfterProbeTimeout(t *testing.T) {
	const target = "https://www.onlinedown.net/article/10049927.htm"
	const title = "NVDRIVER启动Windows版，GTX750到RTX50的4项限制"
	var count int
	rows, err := verifyIndexByTitle(t.Context(), target, core.Query{}, nil, nil,
		func(context.Context, string, core.Query) (string, bool) { return title, true },
		func(_ context.Context, q core.Query) ([]core.SearchResult, error) {
			count++
			if count == 1 {
				return nil, core.ErrSearchTimeout
			}
			return []core.SearchResult{{URL: target}}, nil
		})
	if _, hit := core.IndexSERPContains(target, rows); err != nil || !hit || count != 2 {
		t.Fatalf("probe after timeout: hit=%t calls=%d err=%v", hit, count, err)
	}
}

func TestVerifyIndexByTitlePreservesIncompleteLookupErrors(t *testing.T) {
	const target = "https://www.onlinedown.net/article/10049927.htm"
	const title = "NVDRIVER启动Windows版，GTX750到RTX50的4项限制"
	other := core.SearchResult{URL: "https://www.onlinedown.net/article/10049926.htm"}
	for _, probeErr := range []error{core.ErrCaptcha, core.ErrSearchTimeout} {
		t.Run(probeErr.Error(), func(t *testing.T) {
			calls := 0
			_, err := verifyIndexByTitle(t.Context(), target, core.Query{}, []core.SearchResult{other}, nil,
				func(context.Context, string, core.Query) (string, bool) { return title, true },
				func(_ context.Context, _ core.Query) ([]core.SearchResult, error) {
					calls++
					if calls == 1 {
						return nil, probeErr
					}
					return []core.SearchResult{other}, nil
				})
			if !errors.Is(err, probeErr) {
				t.Fatalf("incomplete lookup = %v, want %v", err, probeErr)
			}
			if probeErr == core.ErrCaptcha && calls != 1 {
				t.Fatalf("searched %d times after captcha, want 1", calls)
			}
		})
	}
}

// TestBingIndexQueryStripsScheme locks in bing's SERP query form: the scheme
// is dropped because cn.bing.com mis-parses "https://" as a keyword (10-site
// probe: full URL hit 4/10 vs scheme-less 7/10). No "url:" operator either.
func TestBingIndexQueryStripsScheme(t *testing.T) {
	t.Parallel()

	cases := []struct{ in, want string }{
		{"https://example.com/post/1", "example.com/post/1"},
		{"http://go.dev", "go.dev"},
		{"example.com", "example.com"}, // already scheme-less
		{"https://www.python.org/", "www.python.org/"},
	}
	for _, tc := range cases {
		if got := bingIndexQuery(tc.in); got != tc.want {
			t.Errorf("bingIndexQuery(%q)=%q, want %q", tc.in, got, tc.want)
		}
		if strings.HasPrefix(bingIndexQuery(tc.in), "url:") {
			t.Errorf("bing query must not use retired url: operator: %q", tc.in)
		}
	}

	// The SERP query itself stays plain (limit 10, no filters/features).
	q := core.IndexCheckQuery(bingIndexQuery("https://example.com/post/1"), core.Query{})
	if q.Text != "example.com/post/1" || q.Limit != core.IndexCheckLimit || q.Start != 0 || q.Features {
		t.Fatalf("index SERP query must be scheme-less plain with limit %d, got %+v", core.IndexCheckLimit, q)
	}
}

// TestBingIndexQueriesCoversBothForms verifies the multi-query fallback tries
// the full URL first (needed for www.* deep links like onlinedown.net) and the
// scheme-less form second (needed for bare domains like go.dev).
func TestBingIndexQueriesCoversBothForms(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in        string
		wantFirst string
		wantAll   []string
	}{
		{
			in:        "https://www.onlinedown.net/article/10047660.htm",
			wantFirst: "\"https://www.onlinedown.net/article/10047660.htm\"",
			wantAll: []string{
				"\"https://www.onlinedown.net/article/10047660.htm\"",
				"https://www.onlinedown.net/article/10047660.htm",
				"www.onlinedown.net/article/10047660.htm",
			},
		},
		{
			in:        "https://go.dev",
			wantFirst: "\"https://go.dev\"",
			wantAll: []string{
				"\"https://go.dev\"",
				"https://go.dev",
				"go.dev",
			},
		},
		{
			in:        "example.com",
			wantFirst: "\"example.com\"",
			wantAll: []string{
				"\"example.com\"",
				"example.com",
			},
		},
	}
	for _, tc := range cases {
		got := bingIndexQueries(tc.in)
		if len(got) == 0 || got[0] != tc.wantFirst {
			t.Errorf("bingIndexQueries(%q) first=%q, want %q", tc.in, got, tc.wantFirst)
		}
		if len(got) != len(tc.wantAll) {
			t.Errorf("bingIndexQueries(%q) len=%d, want %d (%v)", tc.in, len(got), len(tc.wantAll), got)
			continue
		}
		for i, want := range tc.wantAll {
			if got[i] != want {
				t.Errorf("bingIndexQueries(%q)[%d]=%q, want %q", tc.in, i, got[i], want)
			}
		}
	}
}

// TestCheckIndexedRejectsEmptyTarget keeps the engine entry point honest.
func TestCheckIndexedRejectsEmptyTarget(t *testing.T) {
	t.Parallel()

	bing := &Bing{}
	if _, err := bing.CheckIndexed(context.Background(), "", core.Query{}); !errors.Is(err, core.ErrEngineInternal) {
		t.Fatalf("expected ErrEngineInternal for empty target, got %v", err)
	}
}

// TestCheckIndexedImplementsIndexChecker is the compile-time interface guard.
func TestCheckIndexedImplementsIndexChecker(t *testing.T) {
	t.Parallel()

	var _ core.IndexChecker = (*Bing)(nil)
}

// TestIndexVerdictFromFixtureSERP runs the platform matching over the real
// Bing SERP fixture with case-folded host and trailing-slash variants. No
// network I/O.
func TestIndexVerdictFromFixtureSERP(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("testdata/search_results.html")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	results, err := ParseHTML(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("ParseHTML() error = %v", err)
	}
	if len(results) == 0 {
		t.Fatal("fixture produced no results")
	}

	// Pick the first usable organic URL; the fixture rows point at
	// http://test.test, so a case/trailing-slash variant must hit exactly.
	var firstOrganic string
	for _, r := range results {
		if r.Ad || r.URL == "" || !core.IsUsableResultURL(r.URL) {
			continue
		}
		firstOrganic = r.URL
		break
	}
	if firstOrganic == "" {
		t.Fatalf("fixture has no usable organic URL: %+v", results)
	}
	// Uppercase scheme and host, append a trailing slash: normalization must
	// fold all of that away.
	rest := firstOrganic
	scheme := ""
	if i := strings.Index(rest, "://"); i >= 0 {
		scheme = strings.ToUpper(rest[:i+3])
		rest = rest[i+3:]
	}
	host := rest
	if j := strings.Index(rest, "/"); j >= 0 {
		host = rest[:j]
	}
	upper := scheme + strings.ToUpper(host) + "/"

	hit := core.EvaluateIndexSERP(context.Background(), upper, results, core.IndexResolveOptions{Fetch: mustFailFetch(t)})
	if !hit.Indexed || hit.Match != core.IndexMatchExact {
		t.Fatalf("expected exact hit for %q against fixture, got %+v", upper, hit)
	}
	if hit.MatchedResultURL == "" {
		t.Fatal("matched_result_url must be recorded on a hit")
	}
	if want := core.CountOrganicResults(results); hit.TotalResults != want {
		t.Fatalf("total_results=%d, want %d", hit.TotalResults, want)
	}

	miss := core.EvaluateIndexSERP(context.Background(), "http://absent.example.cn/never-crawled", results,
		core.IndexResolveOptions{Fetch: mustFailFetch(t)})
	if miss.Indexed || miss.Match != core.IndexMatchNone {
		t.Fatalf("expected none verdict, got %+v", miss)
	}
}
