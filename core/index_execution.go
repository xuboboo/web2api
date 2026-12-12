package core

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/sirupsen/logrus"
)

type engineTimingKey struct{}
type engineTiming struct {
	nanos    atomic.Int64
	attempts atomic.Int64
}

func (t *engineTiming) delay(engine SearchEngine, previous time.Duration, healthy bool) time.Duration {
	count := t.attempts.Load()
	if count == 0 {
		return previous
	}
	return nextJobDelay(engine, previous, time.Duration(t.nanos.Load()/count), healthy)
}

// TraceStage measures a named stage without recording URLs or search phrases.
// Stage durations may overlap when a variant includes a browser navigation.
func TraceStage(ctx context.Context, stage string) func() {
	if !logrus.IsLevelEnabled(logrus.DebugLevel) {
		return func() {}
	}
	logger := WithRequest(ctx)
	started := time.Now()
	return func() {
		logger.WithField("stage", stage).WithField("elapsed_us", time.Since(started).Microseconds()).Debug("Query stage completed")
	}
}

type indexFlightKey struct {
	owner, user, tenant, engine, target string
	titleMatch                          bool
}

type indexFlight struct {
	done      chan struct{}
	result    IndexCheckEngineOutcome
	cancelled bool
}

// Share only overlapping lookups scoped to an authenticated owner. Each
// caller retains its own billing, cancellation and output row.
func runIndexCheckUnit(ctx context.Context, rs *ResilientSearcher, engine SearchEngine, titleMatch bool, url string) IndexCheckEngineOutcome {
	ctx = WithEngine(ctx, engine.Name())
	ctx = WithQueryHash(ctx, QueryHash(url))
	defer TraceStage(ctx, "index_unit")()
	key := indexFlightKey{JobOwner(ctx), jobUser(ctx), TenantFromContext(ctx), engine.Name(), url, titleMatch}
	if key.owner == "" {
		return executeIndexUnit(ctx, rs, engine, titleMatch, url)
	}
	for {
		if err := ctx.Err(); err != nil {
			return indexCheckErrorOutcome(ctx, err)
		}
		flight := &indexFlight{done: make(chan struct{})}
		active, loaded := rs.indexFlights.LoadOrStore(key, flight)
		if !loaded {
			defer close(flight.done)
			defer rs.indexFlights.Delete(key)
			flight.result = executeIndexUnit(ctx, rs, engine, titleMatch, url)
			flight.cancelled = ctx.Err() != nil && flight.result.success == nil
			return flight.result
		}
		pending := active.(*indexFlight)
		stop := TraceStage(ctx, "shared_lookup_wait")
		select {
		case <-ctx.Done():
			stop()
			return indexCheckErrorOutcome(ctx, ctx.Err())
		case <-pending.done:
			stop()
			if !pending.cancelled {
				return pending.result
			}
		}
	}
}
