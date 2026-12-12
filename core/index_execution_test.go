package core

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/time/rate"
)

func TestIndependentJobPacing(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		var engines []SearchEngine
		for _, name := range []string{"baidu", "bing"} {
			engines = append(engines, &indexEngineMock{name: name, initialized: true, serpFn: func(ctx context.Context, target string, _ Query) ([]SearchResult, error) {
				// Alternate the slower engine so the old chunk barrier paid both costs.
				if (name == "baidu") == (target[len(target)-1]%2 == 0) {
					time.Sleep(3 * time.Second)
				} else {
					time.Sleep(time.Second)
				}
				return []SearchResult{{URL: target}}, nil
			}})
		}
		rs := NewResilientSearcher(engines, DefaultResilientConfig())
		m := NewIndexJobManager(dir, engines, rs, IndexJobOptions{Chunk: 1})
		m.Start(t.Context())
		defer m.Stop()
		var urls []string
		for i := range 22 {
			urls = append(urls, fmt.Sprintf("https://example.test/%d", i))
		}
		start := time.Now()
		job, err := m.Submit(t.Context(), urls, []string{"baidu", "bing"})
		if err != nil {
			t.Fatal(err)
		}
		done := waitForJob(t, m, job.ID, 70*time.Second)
		elapsed := time.Since(start)
		if done.Completed != 22 || done.Indexed != 22 || elapsed > 45*time.Second {
			t.Fatalf("mixed job: %+v after %s", done, elapsed)
		}
		t.Logf("22 rows, 44 engine units, simulated time %s", elapsed)
	})
}

func TestIndexFlightIsolation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		engine := &indexEngineMock{name: "bing", initialized: true, serpFn: func(ctx context.Context, target string, _ Query) ([]SearchResult, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return []SearchResult{{URL: target}}, nil
			}
		}}
		rs := NewResilientSearcher([]SearchEngine{engine}, DefaultResilientConfig())
		results := make(chan IndexCheckEngineOutcome, 12)
		lookup := func(ctx context.Context) {
			results <- runIndexCheckUnit(ctx, rs, engine, false, "https://example.test/page")
		}
		owner := WithJobOwner(t.Context(), "a")
		for range 10 {
			go lookup(owner)
		}
		synctest.Wait()
		if len(engine.calls()) != 1 {
			t.Fatalf("duplicate requests: %d", len(engine.calls()))
		}
		go lookup(WithJobOwner(t.Context(), "b"))
		waiter, cancel := context.WithCancel(owner)
		go lookup(waiter)
		synctest.Wait()
		cancel()
		synctest.Wait()
		if len(engine.calls()) != 2 || len(results) != 1 || (<-results).err == nil {
			t.Fatal("owner isolation or waiter cancellation failed")
		}
		close(release)
		for range 11 {
			if outcome := <-results; outcome.success == nil || !outcome.success.Indexed {
				t.Fatalf("missing hit: %+v", outcome)
			}
		}
	})
}

func TestMixedJobResumesOnlyMissingEngine(t *testing.T) {
	dir := t.TempDir()
	blocked := &indexEngineMock{name: "baidu", initialized: true}
	healthy := &indexEngineMock{name: "bing", initialized: true}
	engines := []SearchEngine{blocked, healthy}
	rs := NewResilientSearcher(engines, DefaultResilientConfig())
	rs.ForceCooldown("baidu", 10)
	manager := NewIndexJobManager(dir, engines, rs, IndexJobOptions{Chunk: 1})
	manager.Start(t.Context())
	t.Cleanup(manager.Stop)
	urls := []string{"https://example.test/a", "https://example.test/b", "https://example.test/c"}
	job, err := manager.Submit(t.Context(), urls, []string{"baidu", "bing"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		status, _ := manager.Get(job.ID, "")
		if status.Status == IndexJobWaiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("did not yield: %+v", status)
		}
		time.Sleep(5 * time.Millisecond)
	}
	manager.Stop()
	partial, readErr := manager.Store().partialResults(job.ID, 1, 1)
	if readErr != nil || len(partial) != 1 || partial[0].URL != urls[1] || len(partial[0].Engines) != 1 || partial[0].Engines["bing"].success == nil {
		t.Fatalf("partial page: %+v %v", partial, readErr)
	}
	if len(healthy.calls()) != 3 || len(blocked.calls()) != 0 {
		t.Fatalf("unexpected calls: %v %v", healthy.calls(), blocked.calls())
	}
	restored, _ := newTestJobManager(t, dir, engines)
	complete := waitForJob(t, restored, job.ID, 3*time.Second)
	rows, _ := restored.Results(job.ID)
	if left, err := restored.Store().partialResults(job.ID, 0, 0); err != nil || len(left) != 0 {
		t.Fatalf("stale partial results: %v %v", left, err)
	}
	if complete.Completed != 3 || len(rows) != 3 || len(healthy.calls()) != 3 || len(blocked.calls()) != 3 {
		t.Fatalf("unexpected resume: %+v %v %v", complete, healthy.calls(), blocked.calls())
	}
	for _, row := range rows {
		if len(row.Engines) != 2 || !row.Engines["bing"].success.Indexed || !row.Engines["baidu"].success.Indexed {
			t.Fatalf("missing verdict: %+v", row)
		}
	}
}

func TestAdaptiveJobDelay(t *testing.T) {
	engine := &indexEngineMock{limiter: rate.NewLimiter(rate.Every(8*time.Second), 1)}
	slow := nextJobDelay(engine, 0, 12*time.Second, true)
	failed := nextJobDelay(engine, slow, time.Millisecond, false)
	recovered := nextJobDelay(engine, failed, time.Second, true)
	if slow != 4*time.Second || failed != 8*time.Second || recovered != 4*time.Second {
		t.Fatalf("delays: %v %v %v", slow, failed, recovered)
	}
}
