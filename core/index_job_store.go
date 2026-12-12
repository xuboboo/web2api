package core

// Index-check jobs: large URL batches submitted once and executed by the
// server at the engine's safe pace.
//
// Why a job exists at all: a full onlinedown export is ~800 URLs, and at the
// measured-safe Baidu pace (one token per 12s) that is ~2.7 hours. No HTTP
// request can hold that open, and letting the caller pace 20-URL chunks means
// the caller re-implements the backoff we measured. A job keeps the accepted
// batch on disk, drains it at the engine's rate, waits out cooldowns instead of
// burning units against a challenged IP, and survives a restart.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// IndexJobStatus is the lifecycle state of one index-check job.
type IndexJobStatus string

const (
	// IndexJobBillingPending is durable but cannot execute until charged.
	IndexJobBillingPending IndexJobStatus = "billing_pending"
	// IndexJobQueued waits for the runner.
	IndexJobQueued IndexJobStatus = "queued"
	// IndexJobRunning is draining URLs.
	IndexJobRunning IndexJobStatus = "running"
	// IndexJobWaiting deliberately pauses while every selected engine cools.
	IndexJobWaiting IndexJobStatus = "waiting"
	// IndexJobDone finished; every URL has a verdict or a final error.
	IndexJobDone IndexJobStatus = "done"
	// IndexJobCancelled was cancelled by the caller.
	IndexJobCancelled IndexJobStatus = "cancelled"
	// IndexJobFailed aborted for a reason that is not per-URL.
	IndexJobFailed IndexJobStatus = "failed"
)

// Terminal reports whether the status will not change again.
func (s IndexJobStatus) Terminal() bool {
	switch s {
	case IndexJobDone, IndexJobCancelled, IndexJobFailed:
		return true
	}
	return false
}

// IndexJob is the persisted metadata of one batch (results are stored
// separately, append-only, so a crash loses at most the row in flight).
type IndexJob struct {
	ID         string         `json:"job_id"`
	Status     IndexJobStatus `json:"status"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
	FinishedAt *time.Time     `json:"finished_at,omitempty"`
	// OwnerKeyID is the API key that submitted the batch. Job state is
	// tenant-scoped: another key can neither read nor cancel it. Empty means an
	// admin (JWT) submission, which is allowed to see every job.
	OwnerKeyID string `json:"owner_key_id,omitempty"`
	// OwnerUserID scopes console-created jobs independently of the billing key.
	OwnerUserID        string   `json:"owner_user_id,omitempty"`
	BillingMarker      string   `json:"billing_marker,omitempty"`
	BillingFingerprint string   `json:"billing_fingerprint,omitempty"`
	BillingUnits       int64    `json:"billing_units,omitempty"`
	Engines            []string `json:"engines"`
	Total              int      `json:"total"`
	Completed          int      `json:"completed"`
	Indexed            int      `json:"indexed"`
	NotIndexed         int      `json:"not_indexed"`
	Failed             int      `json:"failed"`
	ErrorURLs          int      `json:"error_urls,omitempty"`
	Retrying           int      `json:"retrying"`
	// WaitSeconds is the remaining cooldown the runner is waiting out.
	WaitSeconds int    `json:"wait_seconds,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	// URLs is persisted so a restart can resume the same batch.
	URLs []string `json:"urls"`
}

// Progress percent of finished URLs.
func (j *IndexJob) Progress() float64 {
	if j == nil || j.Total == 0 {
		return 0
	}
	done := j.Completed
	if done > j.Total {
		done = j.Total
	}
	return float64(done) / float64(j.Total)
}

// ETA estimates the remaining wall-clock time from the observed pace.
func (j *IndexJob) ETA(interval time.Duration) time.Duration {
	return j.eta(interval, 1, 1)
}

func (j *IndexJob) eta(interval time.Duration, minChunk, maxChunk int) time.Duration {
	if j == nil || interval <= 0 {
		return 0
	}
	remaining := j.Total - j.Completed
	if remaining <= 0 {
		return 0
	}
	chunkSum := max(1, minChunk) + max(1, maxChunk)
	return time.Duration(1+(2*remaining-1)/chunkSum) * interval
}

// IndexJobStore persists jobs under one directory:
//
//	<job_id>/job.json       metadata (atomic replace)
//	<job_id>/results.jsonl  one finished row per line, append-only
type IndexJobStore struct {
	dir string
	mu  sync.Mutex
	// summaries caches parsed job.json by directory with its stat stamp, so
	// listMeta does not re-read and re-parse every historical job per request.
	// With thousands of retained jobs a full scan cost ~750ms; the cache turns
	// repeated list calls into stat calls. SaveMeta/Delete keep it coherent.
	summaries map[string]jobSummaryEntry
	partial   *partialIndex
}

type jobSummaryEntry struct {
	modTime time.Time
	size    int64
	job     *IndexJob
}

// NewIndexJobStore returns a store rooted at dir (created on first save).
func NewIndexJobStore(dir string) *IndexJobStore {
	return &IndexJobStore{dir: dir, summaries: map[string]jobSummaryEntry{}}
}

// Dir reports the store root.
func (s *IndexJobStore) Dir() string { return s.dir }

// ProbeIndexJobDir verifies dir can be created and written. The serve command
// calls it at startup so a misconfigured state directory fails fast instead of
// surfacing as a 500 on the first large batch, hours after the deploy looked
// healthy.
func ProbeIndexJobDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("index job dir is empty")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".probe-*")
	if err != nil {
		return err
	}
	name := f.Name()
	if closeErr := f.Close(); closeErr != nil {
		_ = os.Remove(name)
		return closeErr
	}
	return os.Remove(name)
}

func (s *IndexJobStore) jobDir(id string) string {
	return filepath.Join(s.dir, sanitizeJobID(id))
}

// sanitizeJobID keeps an id from escaping the store directory.
func sanitizeJobID(id string) string {
	id = strings.TrimSpace(id)
	var b strings.Builder
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		}
	}
	out := b.String()
	if out == "" || len(out) > 64 {
		return "invalid"
	}
	return out
}

// SaveMeta atomically writes job metadata.
func (s *IndexJobStore) SaveMeta(job *IndexJob) error {
	if job == nil {
		return errors.New("nil job")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := s.jobDir(job.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	payload, err := json.Marshal(job)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "job.json.tmp")
	if err := os.WriteFile(tmp, payload, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, "job.json")); err != nil {
		return err
	}
	// Keep the list cache coherent with the new content.
	if s.summaries != nil {
		if st, statErr := os.Stat(filepath.Join(dir, "job.json")); statErr == nil {
			cachedCopy := *job
			s.summaries[job.ID] = jobSummaryEntry{modTime: st.ModTime(), size: st.Size(), job: &cachedCopy}
		} else {
			delete(s.summaries, job.ID)
		}
	}
	return nil
}

// AppendResult appends one finished row.
func (s *IndexJobStore) AppendResult(jobID string, row IndexCheckURLResult) error {
	return s.appendRow(jobID, "results.jsonl", row)
}

func (s *IndexJobStore) appendRow(jobID, file string, row IndexCheckURLResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := s.jobDir(jobID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	payload, err := json.Marshal(row)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, file), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return errors.Join(err, f.Close())
	}
	if info.Size() > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], info.Size()-1); err != nil {
			return errors.Join(err, f.Close())
		}
		// Isolate a torn line so it cannot swallow the next complete result.
		if last[0] != '\n' {
			payload = append([]byte{'\n'}, payload...)
		}
	}
	if _, err := f.Write(append(payload, '\n')); err != nil {
		return errors.Join(err, f.Close())
	}
	if err := f.Sync(); err != nil {
		return errors.Join(err, f.Close())
	}
	if err := f.Close(); err != nil {
		return err
	}
	if s.partial != nil && s.partial.id == jobID {
		s.partial.record(file, row)
	}
	return nil
}

// LoadResults returns every finished row in completion order.
func (s *IndexJobStore) LoadResults(jobID string) ([]IndexCheckURLResult, error) {
	return s.LoadResultsPage(jobID, 0, 0)
}

// LoadResultsPage reads only the requested valid rows in completion order.
// A zero limit retains the existing unbounded result contract.
func (s *IndexJobStore) LoadResultsPage(jobID string, offset, limit int) ([]IndexCheckURLResult, error) {
	return s.loadRows(jobID, "results.jsonl", offset, limit)
}

func (s *IndexJobStore) loadRows(jobID, file string, offset, limit int) ([]IndexCheckURLResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadRowsLocked(jobID, file, offset, limit)
}

func (s *IndexJobStore) loadRowsLocked(jobID, file string, offset, limit int) ([]IndexCheckURLResult, error) {
	f, err := os.Open(filepath.Join(s.jobDir(jobID), file))
	if err != nil {
		if os.IsNotExist(err) {
			return []IndexCheckURLResult{}, nil
		}
		return nil, err
	}
	rows := make([]IndexCheckURLResult, 0, 64)
	if offset < 0 {
		offset = 0
	}
	seen := 0
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var row IndexCheckURLResult
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			// A torn tail line from a crash is the only expected corruption.
			continue
		}
		if seen < offset {
			seen++
			continue
		}
		rows = append(rows, row)
		if limit > 0 && len(rows) >= limit {
			break
		}
	}
	return rows, errors.Join(scanner.Err(), f.Close())
}

func verdictChanged(old, current IndexCheckURLResult) bool {
	if len(old.Engines) != len(current.Engines) {
		return true
	}
	for engine, next := range current.Engines {
		previous, ok := old.Engines[engine]
		if !ok {
			return true
		}
		a, ae := previous.Verdict()
		b, be := next.Verdict()
		if (ae == nil) != (be == nil) {
			return true
		}
		if ae != nil && be != nil {
			if ae.Code != be.Code {
				return true
			}
			continue
		}
		if a == nil || b == nil || a.Indexed != b.Indexed || a.Match != b.Match || a.MatchedResultURL != b.MatchedResultURL {
			return true
		}
	}
	return false
}

func JobVerdictChanged(old, current IndexCheckURLResult) bool { return verdictChanged(old, current) }

// OpenResultsSnapshot opens a stable prefix while appends continue. The caller
// closes the file after reading; no store lock is held during the download.
func (s *IndexJobStore) OpenResultsSnapshot(jobID string) (*os.File, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.Open(filepath.Join(s.jobDir(jobID), "results.jsonl"))
	if os.IsNotExist(err) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		return nil, 0, errors.Join(err, f.Close())
	}
	return f, info.Size(), nil
}

// StreamJobCSV writes a page from a fixed result snapshot in completion order.
func StreamJobCSV(w io.Writer, f *os.File, size int64, engines []string, offset, limit int, style ...CSVStyle) error {
	if _, err := w.Write(WriteCSV(nil, engines, style...)); err != nil {
		return err
	}
	if f == nil {
		return nil
	}
	scanner := bufio.NewScanner(io.NewSectionReader(f, 0, size))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	seen, written := 0, 0
	for scanner.Scan() {
		var row IndexCheckURLResult
		if json.Unmarshal(scanner.Bytes(), &row) != nil {
			continue
		}
		if seen < offset {
			seen++
			continue
		}
		if _, err := io.WriteString(w, csvJobRow(row, engines, style...)); err != nil {
			return err
		}
		written++
		if limit > 0 && written >= limit {
			break
		}
	}
	return scanner.Err()
}

// LoadMeta reads one job's metadata.
func (s *IndexJobStore) LoadMeta(jobID string) (*IndexJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	payload, err := os.ReadFile(filepath.Join(s.jobDir(jobID), "job.json"))
	if err != nil {
		return nil, err
	}
	var job IndexJob
	if err := json.Unmarshal(payload, &job); err != nil {
		return nil, err
	}
	return &job, nil
}

// ListMeta returns every stored job, newest first.
func (s *IndexJobStore) ListMeta() ([]*IndexJob, error) {
	return s.listMeta(true)
}

// ListMetaSummaries discards URL lists before retaining each entry, keeping
// history scans bounded by metadata rather than all submitted URL lists.
func (s *IndexJobStore) ListMetaSummaries() ([]*IndexJob, error) {
	return s.listMeta(false)
}

func (s *IndexJobStore) listMeta(includeURLs bool) ([]*IndexJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	jobs := make([]*IndexJob, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		metaPath := filepath.Join(s.dir, entry.Name(), "job.json")
		st, statErr := os.Stat(metaPath)
		var job *IndexJob
		if statErr == nil {
			if cached, ok := s.summaries[entry.Name()]; ok &&
				cached.modTime.Equal(st.ModTime()) && cached.size == st.Size() {
				clone := *cached.job
				if !includeURLs {
					clone.URLs = nil
				} else if clone.URLs != nil {
					clone.URLs = append([]string(nil), clone.URLs...)
				}
				jobs = append(jobs, &clone)
				continue
			}
		}
		payload, err := os.ReadFile(metaPath)
		if err != nil {
			continue
		}
		var parsed IndexJob
		if err := json.Unmarshal(payload, &parsed); err != nil {
			continue
		}
		if parsed.ID != entry.Name() || sanitizeJobID(parsed.ID) != parsed.ID {
			continue
		}
		// Cache a full copy (URLs included); the returned value strips them
		// per the caller's contract. SaveMeta/Delete keep the cache coherent.
		cachedCopy := parsed
		modTime := time.Time{}
		size := int64(len(payload))
		if statErr == nil {
			modTime, size = st.ModTime(), st.Size()
		}
		s.summaries[entry.Name()] = jobSummaryEntry{modTime: modTime, size: size, job: &cachedCopy}
		job = &parsed
		if !includeURLs {
			job.URLs = nil
		}
		jobs = append(jobs, job)
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].CreatedAt.After(jobs[j].CreatedAt) })
	return jobs, nil
}

// Delete removes a job directory.
func (s *IndexJobStore) Delete(jobID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.summaries, sanitizeJobID(jobID))
	if s.partial != nil && s.partial.id == jobID {
		s.partial = nil
	}
	return os.RemoveAll(s.jobDir(jobID))
}

// WriteCSV renders job rows as an Excel-friendly CSV (UTF-8 BOM, CRLF).
func WriteCSV(rows []IndexCheckURLResult, engines []string, style ...CSVStyle) []byte {
	selected := csvStyleFrom(style)
	var b strings.Builder
	b.WriteString("\ufeff")
	header := csvRawHeader(engines)
	if selected == CSVChinese {
		header = csvChineseHeader(engines)
	}
	b.WriteString(strings.Join(header, ","))
	b.WriteString("\r\n")
	for _, row := range rows {
		b.WriteString(csvJobRow(row, engines, selected))
	}
	return []byte(b.String())
}

func csvJobRow(row IndexCheckURLResult, engines []string, style ...CSVStyle) string {
	selected := csvStyleFrom(style)
	fields := []string{SpreadsheetCSVCell(row.URL)}
	for _, engine := range engines {
		outcome, ok := row.Engines[engine]
		if !ok {
			if selected == CSVChinese {
				fields = append(fields, "未查询", "—", "—", "—", "—")
			} else {
				fields = append(fields, "", "", "", "", "")
			}
			continue
		}
		success, engineErr := outcome.Verdict()
		if engineErr != nil {
			if selected == CSVChinese {
				fields = append(fields, "查询失败", "—", "—", "—", SpreadsheetCSVCell(csvErrorLabel(engineErr.Code)))
			} else {
				fields = append(fields, "", "", "", "", SpreadsheetCSVCell(engineErr.Code))
			}
			continue
		}
		if success == nil {
			if selected == CSVChinese {
				fields = append(fields, "未知", "—", "—", "—", "—")
			} else {
				fields = append(fields, "", "", "", "", "")
			}
			continue
		}
		if selected == CSVChinese {
			indexed := "本次未命中"
			if success.Indexed {
				indexed = "已收录"
			}
			hit := "—"
			if success.MatchedResultURL != "" {
				hit = SpreadsheetCSVCell(success.MatchedResultURL)
			}
			fields = append(fields,
				indexed,
				SpreadsheetCSVCell(csvMatchLabel(success.Match)),
				hit,
				fmt.Sprintf("%d", success.TotalResults),
				"—",
			)
			continue
		}
		fields = append(fields,
			fmt.Sprintf("%t", success.Indexed),
			SpreadsheetCSVCell(success.Match),
			SpreadsheetCSVCell(success.MatchedResultURL),
			fmt.Sprintf("%d", success.TotalResults),
			"")
	}
	return strings.Join(fields, ",") + "\r\n"
}

// SpreadsheetCSVCell quotes a text field and prevents spreadsheet formula
// interpretation. JSON exports keep the original value.
func SpreadsheetCSVCell(s string) string {
	first, _ := utf8.DecodeRuneInString(strings.TrimSpace(s))
	switch {
	case strings.HasPrefix(s, "\t"), strings.HasPrefix(s, "\r"), strings.HasPrefix(s, "\n"):
		s = "'" + s
	case strings.ContainsRune("=+-@＝＋－＠", first):
		s = "'" + s
	}
	if strings.ContainsAny(s, ",\"\r\n") {
		return "\"" + strings.ReplaceAll(s, "\"", "\"\"") + "\""
	}
	return s
}
