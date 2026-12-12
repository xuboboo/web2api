package core

import (
	"context"
	"net/http"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

func TestIndexCacheOwnerAndPartialCooldown(t *testing.T) {
	a := &indexEngineMock{name: "baidu", initialized: true}
	b := &indexEngineMock{name: "bing", initialized: true}
	opts := DefaultServerOptions()
	opts.IndexCheckCacheTTL = time.Minute
	s := NewServerWithOptions("127.0.0.1", 0, opts, a, b)
	defer s.Shutdown()
	lookup := func(owner string) IndexCheckResponse {
		payload, err := s.CheckIndexBatch(WithJobOwner(t.Context(), owner), []string{"https://example.test/page"}, []string{"baidu", "bing"})
		if err != nil {
			t.Fatal(err)
		}
		return payload.(IndexCheckResponse)
	}
	lookup("A")
	if lookup("A").Meta.Cache != "hit" || lookup("B").Meta.Cache != "" || len(a.calls()) != 2 {
		t.Fatal("cache did not respect request ownership")
	}
	s.resilient.ForceCooldown("baidu", 5)
	r := lookup("A")
	if r.Meta.Cache != "" || r.Results[0].Engines["baidu"].err.Code != "engine_cooldown" || len(a.calls()) != 2 || len(b.calls()) != 3 {
		t.Fatalf("unexpected cooldown results: %+v", r)
	}
}

func TestIndexIncompleteRedirect(t *testing.T) {
	original := indexRedirectFetch
	t.Cleanup(func() { indexRedirectFetch = original })
	const target = "https://example.test/page"
	engine := &indexEngineMock{name: "baidu", initialized: true, serpFn: func(context.Context, string, Query) ([]SearchResult, error) {
		return []SearchResult{{URL: "https://www.baidu.com/link?url=a"}, {URL: "https://www.baidu.com/link?url=b"}}, nil
	}}
	for _, scenario := range []string{"timeout", "later_hit", "limited"} {
		t.Run(scenario, func(t *testing.T) {
			calls := 0
			indexRedirectFetch = func(context.Context, string, Query) (*http.Response, error) {
				calls++
				if scenario == "limited" {
					return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"2700"}}, Body: http.NoBody}, nil
				}
				if scenario == "later_hit" && calls == 2 {
					return &http.Response{StatusCode: 302, Header: http.Header{"Location": {target}}, Body: http.NoBody}, nil
				}
				return nil, context.DeadlineExceeded
			}
			rs := NewResilientSearcher([]SearchEngine{engine}, DefaultResilientConfig())
			result := runIndexCheckUnit(t.Context(), rs, engine, false, target)
			switch scenario {
			case "timeout":
				if result.err == nil || result.err.Code != "verification_incomplete" {
					t.Fatal("timeout treated as a verdict")
				}
			case "later_hit":
				if result.success == nil || !result.success.Indexed {
					t.Fatal("later confirmed destination lost")
				}
			case "limited":
				if calls != 1 || result.err == nil || result.err.RetryAfterSeconds < 2695 || !rs.EngineCooldownStatus("baidu").InCooldown {
					t.Fatalf("limit lost: %d %+v", calls, result.err)
				}
			}
		})
	}
}

func TestRetryBudgetAcrossRestarts(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		dir := t.TempDir()
		a := &indexEngineMock{name: "baidu", initialized: true, serpFn: func(context.Context, string, Query) ([]SearchResult, error) { return nil, ErrRateLimited }}
		b := &indexEngineMock{name: "bing", initialized: true}
		engines := []SearchEngine{a, b}
		names := []string{"baidu"}
		if mixed {
			names = append(names, "bing")
		}
		start := func() *IndexJobManager {
			rs := NewResilientSearcher(engines, DefaultResilientConfig())
			m := NewIndexJobManager(dir, engines, rs, IndexJobOptions{MaxUnitRetries: 2})
			m.Start(t.Context())
			t.Cleanup(m.Stop)
			return m
		}
		m := start()
		job, err := m.Submit(t.Context(), []string{"https://example.test/page"}, names)
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			deadline := time.Now().Add(3 * time.Second)
			for {
				st, _ := m.Get(job.ID, "")
				if st.Status == IndexJobWaiting {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("expected waiting: %+v", st)
				}
				time.Sleep(time.Millisecond)
			}
			m.Stop()
			m = start()
		}
		done := waitForJob(t, m, job.ID, 3*time.Second)
		if done.Status != IndexJobDone || len(a.calls()) != 3 || (mixed && len(b.calls()) != 1) {
			t.Fatalf("restart budget: %+v %v %v", done, a.calls(), b.calls())
		}
	}
}

func TestJobRotation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	a := &indexEngineMock{name: "baidu", initialized: true, serpFn: func(ctx context.Context, url string, _ Query) ([]SearchResult, error) {
		if url == "https://example.test/1" {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return []SearchResult{{URL: url}}, nil
	}}
	m, _ := newTestJobManager(t, t.TempDir(), []SearchEngine{a})
	first, err := m.Submit(t.Context(), []string{"https://example.test/1", "https://example.test/2", "https://example.test/3"}, []string{"baidu"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("first job stalled")
	}
	second, err := m.Submit(t.Context(), []string{"https://example.test/small"}, []string{"baidu"})
	if err != nil {
		t.Fatal(err)
	}
	close(release)
	waitForJob(t, m, second.ID, 3*time.Second)
	waitForJob(t, m, first.ID, 3*time.Second)
	if calls := a.calls(); len(calls) != 4 || calls[2] != "https://example.test/small" {
		t.Fatalf("unexpected order %v", calls)
	}
}

func TestJobTimingExcludesQueue(t *testing.T) {
	a := &indexEngineMock{name: "bing", initialized: true, limiter: rate.NewLimiter(rate.Every(time.Second), 1)}
	timing := &engineTiming{}
	rs := NewResilientSearcher([]SearchEngine{a}, DefaultResilientConfig())
	ctx := context.WithValue(t.Context(), engineTimingKey{}, timing)
	a.limiter.Allow()
	started := time.Now()
	result := runIndexCheckUnit(ctx, rs, a, false, "https://example.test/a")
	if result.success == nil || time.Since(started) < 900*time.Millisecond || timing.attempts.Load() != 1 || timing.nanos.Load() > int64(500*time.Millisecond) {
		t.Fatalf("attempt timing includes queue or is missing: %v", timing.nanos.Load())
	}
}
