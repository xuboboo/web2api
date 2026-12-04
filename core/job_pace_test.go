package core

import (
	"context"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

type paceTestEngine struct {
	name string
}

func (e *paceTestEngine) Name() string                  { return e.name }
func (e *paceTestEngine) IsInitialized() bool           { return true }
func (e *paceTestEngine) GetRateLimiter() *rate.Limiter { return nil }
func (e *paceTestEngine) Search(context.Context, Query) ([]SearchResult, error) {
	return nil, nil
}

func TestJobPaceForRandomRangeAndSlowestWins(t *testing.T) {
	m := &IndexJobManager{opts: IndexJobOptions{Pace: map[string]JobPaceRange{
		"so360": {Min: 60 * time.Second, Max: 180 * time.Second},
		"baidu": {Min: 5 * time.Second, Max: 8 * time.Second},
	}}}
	engines := []SearchEngine{&paceTestEngine{name: "baidu"}, &paceTestEngine{name: "so360"}}
	for i := 0; i < 50; i++ {
		d := m.jobPaceFor(engines)
		if d < 60*time.Second || d > 180*time.Second {
			t.Fatalf("pace %v outside configured [60s,180s]", d)
		}
	}
	// No override -> zero (engine token bucket governs).
	if got := m.jobPaceFor([]SearchEngine{&paceTestEngine{name: "sogou"}}); got != 0 {
		t.Fatalf("engine without pace override got %v, want 0", got)
	}
}

func TestEngineIntervalUsesPaceForETA(t *testing.T) {
	m := &IndexJobManager{
		engines: []SearchEngine{&paceTestEngine{name: "baidu"}, &paceTestEngine{name: "so360"}},
		opts: IndexJobOptions{Pace: map[string]JobPaceRange{
			"so360": {Min: 60 * time.Second, Max: 180 * time.Second},
		}},
	}
	// Midpoint 120s must dominate any token-bucket interval.
	if got := m.EngineInterval([]string{"baidu", "so360"}); got != 120*time.Second {
		t.Fatalf("ETA interval = %v, want 120s midpoint", got)
	}
}
