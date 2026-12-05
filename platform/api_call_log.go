package platform

// API 调用日志：结构化 JSON Lines，落盘于 <data_dir>/api_calls.log。
//
//   - 每条记录来自 core 的 APICallLogMiddleware，字段见 core.APICallEntry。
//   - 大小触发轮转（api_calls.log → .1 → .2 …），与审计/服务日志同一套机制。
//   - 天数保留清理过期归档；写入失败只记服务日志，绝不影响请求结果。
//   - 查询走 JWT 保护的 GET /api/api-calls，支持方法/路径/状态/前缀/时间筛选。

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/sirupsen/logrus"
	"github.com/xuboboo/web2api/core"
)

const (
	defaultAPICallMaxBytes = int64(10 * 1024 * 1024)
	defaultAPICallBackups  = 5
	// maxAPICallScanLines bounds one query so a large archive can never exhaust
	// the process. The returned total covers this scanned window only.
	maxAPICallScanLines = 200000
)

// APICallLog is the append-only JSON Lines writer + query reader.
type APICallLog struct {
	mu               sync.Mutex
	path             string
	f                *os.File
	size             int64
	maxBytes         int64
	backups          int
	retentionDays    int
	retentionStarted bool
	stopCh           chan struct{}
	stopOnce         sync.Once
}

func newAPICallLog(dataDir string, maxBytes int64, backups int) *APICallLog {
	if maxBytes <= 0 {
		maxBytes = defaultAPICallMaxBytes
	}
	if backups <= 0 {
		backups = defaultAPICallBackups
	}
	a := &APICallLog{
		path:     dataDir + string(os.PathSeparator) + "api_calls.log",
		maxBytes: maxBytes,
		backups:  backups,
		stopCh:   make(chan struct{}),
	}
	f, err := os.OpenFile(a.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err == nil {
		a.f = f
		if info, serr := f.Stat(); serr == nil {
			a.size = info.Size()
		}
	} else {
		logAPICallFailure(err)
	}
	return a
}

// RecordAPICall implements core.APICallRecorder.
func (p *Platform) RecordAPICall(e core.APICallEntry) {
	p.apiCallsMu.Lock()
	log := p.apiCalls
	p.apiCallsMu.Unlock()
	if log != nil {
		log.Append(e)
	}
}

// Append writes one JSON line; best-effort and never fails the caller.
func (a *APICallLog) Append(e core.APICallEntry) {
	if e.TS.IsZero() {
		e.TS = time.Now()
	}
	line, err := json.Marshal(e)
	if err != nil {
		return
	}
	line = append(line, '\n')

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.f == nil {
		a.restoreAppendLocked()
		if a.f == nil {
			return
		}
	}
	if a.size > 0 && a.size+int64(len(line)) > a.maxBytes {
		if err := a.rotateLocked(); err != nil {
			logAPICallFailure(err)
		} else {
			a.pruneLocked()
		}
	}
	if a.f == nil {
		a.restoreAppendLocked()
		if a.f == nil {
			return
		}
	}
	n, err := a.f.Write(line)
	a.size += int64(n)
	if err != nil {
		logAPICallFailure(err)
	}
}

func (a *APICallLog) rotateLocked() error {
	if a.f != nil {
		if err := a.f.Close(); err != nil {
			a.f = nil
			return err
		}
	}
	a.f = nil
	oldest := fmt.Sprintf("%s.%d", a.path, a.backups)
	_ = os.Remove(oldest)
	for i := a.backups - 1; i >= 1; i-- {
		if err := os.Rename(fmt.Sprintf("%s.%d", a.path, i), fmt.Sprintf("%s.%d", a.path, i+1)); err != nil && !os.IsNotExist(err) {
			a.restoreAppendLocked()
			return err
		}
	}
	if err := os.Rename(a.path, a.path+".1"); err != nil && !os.IsNotExist(err) {
		a.restoreAppendLocked()
		return err
	}
	f, err := os.OpenFile(a.path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		a.restoreAppendLocked()
		return err
	}
	a.f = f
	a.size = 0
	now := time.Now()
	_ = os.Chtimes(a.path+".1", now, now)
	return nil
}

func (a *APICallLog) restoreAppendLocked() {
	f, err := os.OpenFile(a.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		logAPICallFailure(err)
		return
	}
	a.f = f
	a.size = 0
	if info, err := f.Stat(); err == nil {
		a.size = info.Size()
	}
}

func (a *APICallLog) cleanupLoop() {
	ticker := time.NewTicker(12 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-a.stopCh:
			return
		case <-ticker.C:
			a.mu.Lock()
			a.pruneLocked()
			a.pruneActiveLocked()
			a.mu.Unlock()
		}
	}
}

func (a *APICallLog) pruneLocked() int {
	if a.retentionDays <= 0 {
		return 0
	}
	cutoff := time.Now().AddDate(0, 0, -a.retentionDays)
	matches, err := filepath.Glob(a.path + ".*")
	if err != nil {
		logAPICallFailure(err)
		return 0
	}
	removed := 0
	base := filepath.Base(a.path)
	for _, name := range matches {
		suffix := strings.TrimPrefix(filepath.Base(name), base+".")
		n, err := strconv.Atoi(suffix)
		if err != nil || n < 1 {
			continue
		}
		info, err := os.Stat(name)
		if err != nil || info.IsDir() || !info.ModTime().Before(cutoff) {
			continue
		}
		if err := os.Remove(name); err != nil {
			logAPICallFailure(err)
			continue
		}
		removed++
	}
	return removed
}

// APICallQuery filters the log. Zero values mean "no filter".
type APICallQuery struct {
	Method    string
	RequestID string
	Path      string
	Status    int
	KeyPrefix string
	Since     time.Time
	Limit     int
	Offset    int
}

// Query returns the newest matching entries first plus the filtered total
// within the bounded scan window.
func (a *APICallLog) Query(q APICallQuery) ([]core.APICallEntry, int, error) {
	a.mu.Lock()
	path := a.path
	a.mu.Unlock()

	files, err := apiCallFilesNewestFirst(path)
	if err != nil {
		return nil, 0, err
	}
	method := strings.ToUpper(strings.TrimSpace(q.Method))
	pathNeedle := strings.TrimSpace(q.Path)
	prefixNeedle := strings.TrimSpace(q.KeyPrefix)

	matched := make([]core.APICallEntry, 0, 256)
	scanned := 0
	for _, file := range files {
		f, err := os.Open(file)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, 0, err
		}
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		lines := make([]string, 0, 128)
		for scanner.Scan() {
			scanned++
			if scanned > maxAPICallScanLines {
				break
			}
			lines = append(lines, scanner.Text())
		}
		scanErr, closeErr := scanner.Err(), f.Close()
		if err := errors.Join(scanErr, closeErr); err != nil {
			return nil, 0, err
		}
		for i := len(lines) - 1; i >= 0; i-- {
			line := strings.TrimSpace(lines[i])
			if line == "" {
				continue
			}
			var e core.APICallEntry
			if err := json.Unmarshal([]byte(line), &e); err != nil {
				continue
			}
			if method != "" && !strings.EqualFold(e.Method, method) {
				continue
			}
			if pathNeedle != "" && !strings.Contains(e.Path, pathNeedle) {
				continue
			}
			if q.Status > 0 && e.Status != q.Status {
				continue
			}
			if q.RequestID != "" && e.RequestID != q.RequestID {
				continue
			}
			if prefixNeedle != "" && !strings.HasPrefix(e.KeyPrefix, prefixNeedle) {
				continue
			}
			if !q.Since.IsZero() && e.TS.Before(q.Since) {
				continue
			}
			matched = append(matched, e)
		}
		if scanned > maxAPICallScanLines {
			break
		}
	}

	total := len(matched)
	start := q.Offset
	if start < 0 || start >= total {
		return []core.APICallEntry{}, total, nil
	}
	end := start + q.Limit
	if q.Limit <= 0 || end > total {
		end = total
	}
	return matched[start:end], total, nil
}

// apiCallFilesNewestFirst lists the active file then numeric rotations .1..N.
func apiCallFilesNewestFirst(path string) ([]string, error) {
	files := []string{path}
	matches, err := filepath.Glob(path + ".*")
	if err != nil {
		return nil, err
	}
	type rotation struct {
		name string
		n    int
	}
	var rotations []rotation
	for _, name := range matches {
		n, err := strconv.Atoi(strings.TrimPrefix(name, path+"."))
		if err != nil || n < 1 {
			continue
		}
		rotations = append(rotations, rotation{name: name, n: n})
	}
	sort.Slice(rotations, func(i, j int) bool { return rotations[i].n < rotations[j].n })
	for _, r := range rotations {
		files = append(files, r.name)
	}
	return files, nil
}

// Clear removes every recorded API call: the active file is truncated and all
// numeric rotations are deleted. It returns the number of entries removed and
// the number of archive files deleted. Destructive and admin-only at the HTTP
// layer; the storage method itself is deliberately simple and unconditional.
func (a *APICallLog) Clear() (int, int) {
	a.mu.Lock()
	defer a.mu.Unlock()

	files, err := apiCallFilesNewestFirst(a.path)
	if err != nil {
		logAPICallFailure(err)
		return 0, 0
	}
	entries := 0
	for _, file := range files {
		entries += countAPICallEntries(file)
	}
	if a.f != nil {
		if err := a.f.Close(); err != nil {
			logAPICallFailure(err)
		}
		a.f = nil
	}
	archives := a.removeRotationsLocked()
	f, err := os.OpenFile(a.path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		logAPICallFailure(err)
		a.restoreAppendLocked()
		return 0, archives
	}
	a.f = f
	a.size = 0
	return entries, archives
}

// removeRotationsLocked deletes only the managed numeric archives; it never
// touches unrelated files in the data directory. Caller holds the mutex.
func (a *APICallLog) removeRotationsLocked() int {
	matches, err := filepath.Glob(a.path + ".*")
	if err != nil {
		logAPICallFailure(err)
		return 0
	}
	base := filepath.Base(a.path)
	removed := 0
	for _, name := range matches {
		suffix := strings.TrimPrefix(filepath.Base(name), base+".")
		n, err := strconv.Atoi(suffix)
		if err != nil || n < 1 {
			continue
		}
		if err := os.Remove(name); err != nil && !os.IsNotExist(err) {
			logAPICallFailure(err)
			continue
		}
		removed++
	}
	return removed
}

// DeleteByRequestID removes every entry with the given request_id from the
// active file and all rotations. It returns the number of removed entries.
func (a *APICallLog) DeleteByRequestID(requestID string) int {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()

	files, err := apiCallFilesNewestFirst(a.path)
	if err != nil {
		logAPICallFailure(err)
		return 0
	}
	if a.f != nil {
		if err := a.f.Close(); err != nil {
			logAPICallFailure(err)
		}
		a.f = nil
	}
	removed := 0
	for _, file := range files {
		n, err := rewriteAPICallFile(file, func(e core.APICallEntry) bool { return e.RequestID != requestID })
		if err != nil {
			logAPICallFailure(err)
			continue
		}
		removed += n
	}
	a.restoreAppendLocked()
	return removed
}

// rewriteAPICallFile keeps entries for which keep returns true. It writes a
// sibling temp file and renames it into place, so a failure leaves the original
// file intact. Corrupt lines are preserved verbatim.
func rewriteAPICallFile(path string, keep func(core.APICallEntry) bool) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	lines := make([]string, 0, 128)
	removed := 0
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var e core.APICallEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			lines = append(lines, line)
			continue
		}
		if keep(e) {
			lines = append(lines, line)
		} else {
			removed++
		}
	}
	if err := errors.Join(scanner.Err(), f.Close()); err != nil {
		return 0, err
	}
	if removed == 0 {
		return 0, nil
	}
	tmp := path + ".delete.tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	for _, line := range lines {
		if _, err := out.WriteString(line + "\n"); err != nil {
			_ = out.Close()
			_ = os.Remove(tmp)
			return 0, err
		}
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	return removed, nil
}

func countAPICallEntries(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer func() { _ = f.Close() }()
	n := 0
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		if strings.TrimSpace(scanner.Text()) != "" {
			n++
		}
	}
	return n
}

// PruneExpired removes expired rotations on demand.
func (a *APICallLog) PruneExpired() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pruneLocked()
}

func (a *APICallLog) RetentionDays() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.retentionDays
}

func (a *APICallLog) Rotation() (int64, int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.maxBytes / (1024 * 1024), a.backups
}

func (a *APICallLog) Close() error {
	a.stopOnce.Do(func() { close(a.stopCh) })
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.f == nil {
		return nil
	}
	err := a.f.Close()
	a.f = nil
	return err
}

// PruneActiveExpired removes expired entries from the live api_calls.log.
// Rotations are pruned separately by PruneExpired.
func (a *APICallLog) PruneActiveExpired() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pruneActiveLocked()
}

// pruneActiveLocked is the unlocked implementation; caller holds a.mu.
func (a *APICallLog) pruneActiveLocked() int {
	if a.retentionDays <= 0 {
		return 0
	}
	cutoff := time.Now().AddDate(0, 0, -a.retentionDays)
	// Windows cannot rename over an open handle; release it before rewriting
	// and always reopen so the writer stays usable.
	closed := false
	if a.f != nil {
		if err := a.f.Close(); err != nil {
			logAPICallFailure(err)
		}
		a.f = nil
		closed = true
	}
	removed, err := rewriteTimedJSONL(a.path, cutoff)
	if closed {
		a.restoreAppendLocked()
	}
	if err != nil {
		logAPICallFailure(err)
		return 0
	}
	return removed
}

func logAPICallFailure(err error) {
	logrus.WithError(err).Warn("platform: 写入 API 调用日志失败")
}

// apiCallRetentionDays reports the effective API call log retention window.
func (p *Platform) apiCallRetentionDays() int {
	p.apiCallsMu.Lock()
	log := p.apiCalls
	p.apiCallsMu.Unlock()
	if log == nil {
		return 0
	}
	return log.RetentionDays()
}

// SetAPICallRotation re-configures rotation bounds from serve wiring.
func (p *Platform) SetAPICallRotation(maxMB, backups int) {
	p.apiCallsMu.Lock()
	defer p.apiCallsMu.Unlock()
	if p.apiCalls == nil {
		return
	}
	p.apiCalls.mu.Lock()
	defer p.apiCalls.mu.Unlock()
	if maxMB > 0 {
		p.apiCalls.maxBytes = int64(maxMB) * 1024 * 1024
	}
	if backups > 0 {
		p.apiCalls.backups = backups
	}
}

// SetAPICallRetention sets the archive retention window. It prunes once at
// startup (after downtime) and starts the periodic loop on first enable.
func (p *Platform) SetAPICallRetention(days int) {
	p.apiCallsMu.Lock()
	defer p.apiCallsMu.Unlock()
	if p.apiCalls == nil {
		return
	}
	p.apiCalls.mu.Lock()
	p.apiCalls.retentionDays = days
	start := days > 0 && !p.apiCalls.retentionStarted
	if start {
		p.apiCalls.retentionStarted = true
	}
	removed := p.apiCalls.pruneLocked()
	removed += p.apiCalls.pruneActiveLocked()
	p.apiCalls.mu.Unlock()
	if start {
		go p.apiCalls.cleanupLoop()
	}
	if removed > 0 {
		logrus.WithField("removed", removed).Info("platform: 已清理过期 API 调用日志归档")
	}
}

// handleAPICalls answers GET /api/api-calls with a filtered, paginated view.
// Every parameter is validated; the admin rate limiter and JWT guard are
// installed by RegisterAdmin ahead of this handler.
func (p *Platform) handleAPICalls(c *fiber.Ctx) error {
	// The call-log query endpoint must not observe itself: otherwise clearing
	// the log is immediately followed by a new row from the reload request.
	c.Locals("skip_api_call_log", true)
	limit := c.QueryInt("limit", 50)
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := c.QueryInt("offset", 0)
	if offset < 0 {
		offset = 0
	}
	q, err := apiCallQueryFrom(c, limit, offset)
	if err != nil {
		return errBadRequest(c, "INVALID_PARAM")
	}
	p.apiCallsMu.Lock()
	log := p.apiCalls
	p.apiCallsMu.Unlock()
	if log == nil {
		return c.JSON(fiber.Map{"items": []core.APICallEntry{}, "total": 0, "limit": limit, "offset": offset})
	}
	items, total, err := log.Query(q)
	if err != nil {
		return errInternal(c, err)
	}
	return c.JSON(fiber.Map{"items": items, "total": total, "limit": limit, "offset": offset})
}

// apiCallQueryFrom builds the shared filter used by the query and export
// endpoints. Invalid since values are rejected before any file is read.
func apiCallQueryFrom(c *fiber.Ctx, limit, offset int) (APICallQuery, error) {
	q := APICallQuery{
		Method:    strings.ToUpper(strings.TrimSpace(c.Query("method"))),
		Path:      strings.TrimSpace(c.Query("path")),
		Status:    c.QueryInt("status", 0),
		RequestID: strings.TrimSpace(c.Query("request_id")),
		KeyPrefix: strings.TrimSpace(c.Query("key_prefix")),
		Limit:     limit,
		Offset:    offset,
	}
	if since := strings.TrimSpace(c.Query("since")); since != "" {
		ts, err := time.Parse(time.RFC3339, since)
		if err != nil {
			return q, err
		}
		q.Since = ts
	}
	return q, nil
}

// handleAPICallsExport answers GET /api/api-calls/export with the same filters
// as the query endpoint but no pagination. format=csv (default) streams a
// downloadable attachment; format=json returns the raw array.
func (p *Platform) handleAPICallsExport(c *fiber.Ctx) error {
	c.Locals("skip_api_call_log", true)
	q, err := apiCallQueryFrom(c, maxAPICallScanLines, 0)
	if err != nil {
		return errBadRequest(c, "INVALID_PARAM")
	}
	p.apiCallsMu.Lock()
	log := p.apiCalls
	p.apiCallsMu.Unlock()
	items := []core.APICallEntry{}
	if log != nil {
		items, _, err = log.Query(q)
		if err != nil {
			return errInternal(c, err)
		}
	}
	format := strings.ToLower(strings.TrimSpace(c.Query("format", "csv")))
	p.auditFrom(c, "", AuditActionAPICallExport, "api_calls",
		"format="+format+",rows="+itoa(len(items)))
	if format == "json" {
		return c.JSON(items)
	}
	if format != "csv" {
		return errBadRequest(c, "INVALID_PARAM")
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"ts", "method", "path", "status", "took_ms", "ip", "key_prefix", "actor", "request_id"})
	for _, e := range items {
		_ = w.Write([]string{
			core.SpreadsheetCSVCell(e.TS.Format(time.RFC3339Nano)),
			core.SpreadsheetCSVCell(e.Method), core.SpreadsheetCSVCell(e.Path),
			core.SpreadsheetCSVCell(itoa(e.Status)), core.SpreadsheetCSVCell(strconv.FormatInt(e.TookMS, 10)),
			core.SpreadsheetCSVCell(e.IP), core.SpreadsheetCSVCell(e.KeyPrefix),
			core.SpreadsheetCSVCell(e.Actor), core.SpreadsheetCSVCell(e.RequestID),
		})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return errInternal(c, err)
	}
	c.Set(fiber.HeaderContentType, "text/csv; charset=utf-8")
	c.Set(fiber.HeaderContentDisposition, "attachment; filename=api-calls.csv")
	return c.Send(buf.Bytes())
}

// handleClearAPICalls answers DELETE /api/api-calls: admin only, removes every
// API call record and all archives. The operation itself is audited but not
// written back into the log it just cleared.
func (p *Platform) handleClearAPICalls(c *fiber.Ctx) error {
	c.Locals("skip_api_call_log", true)
	p.apiCallsMu.Lock()
	log := p.apiCalls
	p.apiCallsMu.Unlock()
	if log == nil {
		return c.JSON(fiber.Map{"ok": true, "cleared": 0, "removed_archives": 0})
	}
	cleared, archives := log.Clear()
	p.auditFrom(c, "", AuditActionAPICallClear, "api_calls",
		"cleared="+itoa(cleared)+",archives="+itoa(archives))
	return c.JSON(fiber.Map{"ok": true, "cleared": cleared, "removed_archives": archives})
}

// handleDeleteAPICall answers DELETE /api/api-calls/:requestId: admin only,
// removes all records sharing that request id. It is idempotent — a missing id
// answers ok with removed=0.
func (p *Platform) handleDeleteAPICall(c *fiber.Ctx) error {
	c.Locals("skip_api_call_log", true)
	id := strings.TrimSpace(c.Params("requestId"))
	if id == "" || len(id) > 128 {
		return errBadRequest(c, "INVALID_PARAM")
	}
	p.apiCallsMu.Lock()
	log := p.apiCalls
	p.apiCallsMu.Unlock()
	if log == nil {
		return c.JSON(fiber.Map{"ok": true, "removed": 0})
	}
	removed := log.DeleteByRequestID(id)
	p.auditFrom(c, "", AuditActionAPICallDelete, id, "removed="+itoa(removed))
	return c.JSON(fiber.Map{"ok": true, "removed": removed})
}
