package core

import (
	"context"
	"maps"
	"time"
)

const partialJobRows = "engine-results.jsonl"
const retryJobRows = "retries.jsonl"

// The store keeps one viewed job hot. Appends update the index under the
// same mutex as the journals, bounding memory independently of job history.
type partialIndex struct {
	id     string
	order  []string
	rows   map[string]IndexCheckURLResult
	counts map[string]int
}

func (p *partialIndex) record(file string, unit IndexCheckURLResult) {
	if file == "results.jsonl" {
		for name := range p.rows[unit.URL].Engines {
			p.counts[name]--
		}
		delete(p.rows, unit.URL)
		return
	}
	if file != partialJobRows {
		return
	}
	row, found := p.rows[unit.URL]
	if !found {
		p.order = append(p.order, unit.URL)
		row = IndexCheckURLResult{URL: unit.URL, Engines: make(map[string]IndexCheckEngineOutcome)}
		p.rows[unit.URL] = row
	}
	for name, value := range unit.Engines {
		if _, seen := row.Engines[name]; !seen {
			p.counts[name]++
		}
		row.Engines[name] = value
	}
}

func (s *IndexJobStore) partialResults(id string, offset, limit int) ([]IndexCheckURLResult, error) {
	page, _, err := s.partialPage(id, offset, limit)
	return page, err
}

func (s *IndexJobStore) partialPage(id string, offset, limit int) ([]IndexCheckURLResult, map[string]int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.partial == nil || s.partial.id != id {
		index := &partialIndex{id: id, rows: make(map[string]IndexCheckURLResult), counts: make(map[string]int)}
		for _, file := range []string{partialJobRows, "results.jsonl"} {
			units, err := s.loadRowsLocked(id, file, 0, 0)
			if err != nil {
				return nil, nil, err
			}
			for _, unit := range units {
				index.record(file, unit)
			}
		}
		s.partial = index
	}
	page := make([]IndexCheckURLResult, 0)
	for _, url := range s.partial.order {
		if len(s.partial.rows) == 0 || (limit > 0 && len(page) >= limit) {
			break
		}
		row, ok := s.partial.rows[url]
		if !ok {
			continue
		}
		if offset > 0 {
			offset--
			continue
		}
		row.Engines = maps.Clone(row.Engines)
		page = append(page, row)
	}
	return page, maps.Clone(s.partial.counts), nil
}

// runMixedJob keeps unfinished engine results separate from the public
// results stream. Only the coordinator commits complete rows and counters.
func (m *IndexJobManager) runMixedJob(ctx context.Context, st *jobState, id string, engines []SearchEngine) time.Duration {
	st.mu.Lock()
	urls := append([]string(nil), st.pending...)
	if st.laneAttempts == nil {
		st.laneAttempts = make(map[string]map[string]int)
	}
	retries := st.laneAttempts
	st.mu.Unlock()
	partial, err := m.store.loadRows(id, partialJobRows, 0, 0)
	if err != nil {
		m.finish(st, IndexJobFailed, "cannot restore engine results")
		return 0
	}
	rows := make(map[string]IndexCheckURLResult, len(urls))
	for _, url := range urls {
		rows[url] = IndexCheckURLResult{URL: url, Engines: make(map[string]IndexCheckEngineOutcome)}
	}
	for _, saved := range partial {
		if row, ok := rows[saved.URL]; ok {
			for _, engine := range engines {
				if value, found := saved.Engines[engine.Name()]; found {
					row.Engines[engine.Name()] = value
				}
			}
		}
	}
	// The last engine writes directly to results.jsonl, so a partial journal
	// never contains an entire row that needs a second commit on recovery.
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	updates := make(chan IndexCheckURLResult)
	type laneResult struct {
		engine           SearchEngine
		cooling, yielded bool
		err              error
	}
	finished := make(chan laneResult, len(engines))
	yielded := false
	startLane := func(engine SearchEngine) {
		var pending []string
		for _, url := range urls {
			row, incomplete := rows[url]
			if _, done := row.Engines[engine.Name()]; incomplete && !done {
				pending = append(pending, url)
			}
		}
		attempts := retries[engine.Name()]
		if attempts == nil {
			attempts = make(map[string]int)
			retries[engine.Name()] = attempts
		}
		go func() {
			delay, err := m.runJobLane(work, id, engine, pending, attempts, updates)
			finished <- laneResult{engine: engine, cooling: delay > 0, yielded: delay < 0, err: err}
		}()
	}
	for _, engine := range engines {
		startLane(engine)
	}
	// A lane may recover while others still have hours of work left.
	cooling := make(map[string]SearchEngine)
	poll := time.NewTicker(min(time.Second, m.opts.WaitPollCap))
	defer poll.Stop()
	for active := len(engines); active > 0; {
		select {
		case result := <-finished:
			active--
			if result.err != nil {
				err = result.err
				cancel()
			}
			yielded = yielded || result.yielded
			if result.cooling {
				cooling[result.engine.Name()] = result.engine
			}
		case <-poll.C:
			for name, engine := range cooling {
				if work.Err() == nil && m.waitForEngines([]SearchEngine{engine}) == 0 {
					delete(cooling, name)
					startLane(engine)
					active++
				}
			}
		case unit := <-updates:

			st.mu.Lock()
			if err == nil && ctx.Err() == nil && !st.job.Status.Terminal() {
				row := rows[unit.URL]
				for name, value := range unit.Engines {
					row.Engines[name] = value
				}
				if len(row.Engines) == len(engines) {
					err = m.store.AppendResult(id, row)
					if err == nil {
						delete(rows, row.URL)
						m.countResult(st, row)
						st.job.UpdatedAt = time.Now().UTC()
						m.saveJobLocked(st)
					}
				} else {
					err = m.store.appendRow(id, partialJobRows, unit)
				}
				if err != nil {
					cancel()
				}
			}
			st.mu.Unlock()
		}
	}
	if ctx.Err() != nil {
		m.suspend(st)
		return 0
	}
	if err != nil {
		m.finish(st, IndexJobFailed, "cannot persist engine result")
		return 0
	}
	if len(rows) == 0 {
		m.finish(st, IndexJobDone, "")
		return 0
	}
	var wait time.Duration
	for _, engine := range cooling {
		delay := m.waitForEngines([]SearchEngine{engine})
		if delay == 0 {
			wait = time.Millisecond
			break
		}
		if wait == 0 || delay < wait {
			wait = delay
		}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.job.Status.Terminal() {
		return 0
	}
	st.pending = nil
	for _, url := range urls {
		if _, ok := rows[url]; ok {
			st.pending = append(st.pending, url)
		}
	}
	if yielded || len(cooling) == 0 {
		st.job.Status = IndexJobQueued
		st.waitRequeue = true
		m.saveJobLocked(st)
		return time.Millisecond
	}
	st.job.Status = IndexJobWaiting
	st.job.WaitSeconds = int((wait + time.Second - 1) / time.Second)
	st.job.UpdatedAt = time.Now().UTC()
	st.waitRequeue = true
	m.saveJobLocked(st)
	return min(wait, m.opts.WaitPollCap)
}

func (m *IndexJobManager) runJobLane(ctx context.Context, id string, engine SearchEngine, pending []string, attempts map[string]int, updates chan<- IndexCheckURLResult) (time.Duration, error) {
	selected := []SearchEngine{engine}
	low, high := m.jobChunkRange(selected)
	var adaptive time.Duration
	for len(pending) > 0 && ctx.Err() == nil {
		if wait := m.waitForEngines(selected); wait > 0 {
			return wait, nil
		}
		chunk, err := randomDuration(time.Duration(low), time.Duration(high))
		if err != nil {
			chunk = time.Duration(low)
		}
		count := min(len(pending), int(chunk))
		for _, url := range pending[:count] {
			if ctx.Err() != nil {
				return 0, nil
			}
			if wait := m.waitForEngines(selected); wait > 0 {
				return wait, nil
			}
			sample := &engineTiming{}
			value := runIndexCheckUnit(context.WithValue(ctx, engineTimingKey{}, sample), m.rs, engine, engineUsesTitleProbe(engine), url)
			adaptive = sample.delay(engine, adaptive, value.success != nil)
			unit := IndexCheckURLResult{URL: url, Engines: map[string]IndexCheckEngineOutcome{engine.Name(): value}}
			if m.shouldRetry(unit) && attempts[url] < m.opts.MaxUnitRetries {
				if err := m.store.appendRow(id, retryJobRows, unit); err != nil {
					return 0, err
				}
				attempts[url]++
				pending = append(pending, url)
				continue
			}
			select {
			case updates <- unit:
			case <-ctx.Done():
				return 0, nil
			}
		}
		pending = pending[count:]
		if len(pending) > 0 && m.waitForEngines(selected) == 0 {
			if delay := max(m.jobPaceFor(selected), adaptive); delay > 0 {
				WithRequestEngine(ctx, engine.Name()).WithField("delay_ms", delay.Milliseconds()).WithField("adaptive_ms", adaptive.Milliseconds()).Debug("Waiting between index chunks")
				if SleepContext(ctx, delay) != nil {
					return 0, nil
				}
			}
			if len(m.queue) > 0 {
				return -1, nil
			}
		}
	}
	return 0, nil
}

// Only add delay above the token interval. Fast errors cannot raise the
// request rate. The cooldown gate independently enforces Retry-After.
func nextJobDelay(engine SearchEngine, previous, elapsed time.Duration, ok bool) time.Duration {
	limiter := engine.GetRateLimiter()
	if limiter == nil || limiter.Limit() <= 0 {
		return 0
	}
	interval := time.Duration(float64(time.Second) / float64(limiter.Limit()))
	if interval <= 0 {
		return 0
	}
	target := min(max(elapsed-interval, 0), interval)
	if !ok {
		return min(interval, max(previous*2, target, interval/4))
	}
	return max(target, (previous+target)/2)
}
