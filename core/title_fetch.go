package core

// Page-title probing for index checks.
//
// Baidu does not reliably answer "wd=<article URL>" for a page it has indexed:
// the URL-as-phrase SERP routinely comes back empty while a query built from
// the page title returns the very same article in the first results. Index
// checks therefore fetch the target page's <title> once (over the plain-HTTP
// TLS channel, never through the search engine) and search with that phrase.
//
// The fetch is cached because two call sites need the same title for one
// lookup: the engine builds the SERP query, and the evaluator matches result
// titles against it.

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const (
	// pageTitleCacheTTL is how long a successfully probed title stays fresh.
	pageTitleCacheTTL = time.Hour
	// pageTitleNegativeTTL keeps a failed probe from hammering the site. It is
	// deliberately short: a 5-minute negative cache turned one transient timeout
	// into a false "not indexed" for the rest of a batch (Baidu answers the bare
	// URL phrase with an empty SERP, so the fallback cannot recover the verdict).
	pageTitleNegativeTTL = 30 * time.Second
	// pageTitleProbeAttempts gives a transient DNS/HTTP failure one immediate
	// retry before the caller falls back to the weaker URL-phrase query.
	pageTitleProbeAttempts = 2
	pageTitleRetryDelay    = 150 * time.Millisecond
	// pageTitleMaxEntries bounds the cache; index batches are small.
	pageTitleMaxEntries = 4096
	// pageTitleMaxBytes bounds how much of the document is read.
	pageTitleMaxBytes = 256 << 10
	// pageTitleTimeout bounds one title probe.
	pageTitleTimeout = 4 * time.Second
	// maxTitleSuffixRunes is the longest trailing segment still treated as a
	// site label ("_华军软件园", " - 某某网") rather than title text.
	maxTitleSuffixRunes = 12
)

type pageTitleEntry struct {
	title  string
	ok     bool
	at     time.Time
	until  time.Time
	reason string
}

type pageTitleKey struct {
	url      string
	insecure bool
}

var pageTitleCache = struct {
	sync.Mutex
	entries map[pageTitleKey]pageTitleEntry
	pending map[pageTitleKey]chan struct{}
}{
	entries: make(map[pageTitleKey]pageTitleEntry),
	pending: make(map[pageTitleKey]chan struct{}),
}

// FetchPageTitle returns the normalized <title> of targetURL, fetching it over
// the plain-HTTP TLS channel when the cache has no fresh entry. It reports
// false when the page cannot be fetched or carries no usable title; callers
// must then fall back to the URL-as-phrase lookup.
func FetchPageTitle(ctx context.Context, targetURL string, q Query) (string, bool) {
	defer TraceStage(ctx, "title_probe")()
	targetURL = strings.TrimSpace(targetURL)
	if targetURL == "" {
		return "", false
	}
	ctx = EnsureContext(ctx)
	key := pageTitleKey{url: targetURL, insecure: q.Insecure}
	for ctx.Err() == nil {
		pageTitleCache.Lock()
		if entry, found := cachedPageTitleLocked(key); found {
			pageTitleCache.Unlock()
			return entry.title, entry.ok
		}
		if pending := pageTitleCache.pending[key]; pending != nil {
			pageTitleCache.Unlock()
			select {
			case <-pending:
				continue
			case <-ctx.Done():
				return "", false
			}
		}
		done := make(chan struct{})
		pageTitleCache.pending[key] = done
		pageTitleCache.Unlock()
		return resolvePageTitle(ctx, key, q, done)
	}
	return "", false
}

// The caller that starts the probe owns its network operation. If it cancels,
// the next live caller may start a fresh probe instead of inheriting a miss.
func resolvePageTitle(ctx context.Context, key pageTitleKey, q Query, done chan struct{}) (string, bool) {
	var entry pageTitleEntry
	defer func() {
		pageTitleCache.Lock()
		defer pageTitleCache.Unlock()
		if pageTitleCache.pending[key] == done {
			delete(pageTitleCache.pending, key)
			if ctx.Err() == nil && !entry.at.IsZero() {
				storePageTitleLocked(key, entry)
			}
		}
		close(done)
	}()

	var title string
	var err error
	for attempt := 0; attempt < pageTitleProbeAttempts; attempt++ {
		title, err = fetchPageTitle(ctx, key.url, q)
		if (err == nil && title != "") || errors.Is(err, ErrRateLimited) {
			break
		}
		if ctx.Err() != nil {
			return "", false
		}
		if attempt+1 < pageTitleProbeAttempts {
			select {
			case <-ctx.Done():
				return "", false
			case <-time.After(pageTitleRetryDelay):
			}
		}
	}
	if ctx.Err() != nil {
		return "", false
	}
	if err != nil || title == "" {
		reason := "empty title"
		if err != nil {
			reason = err.Error()
		}
		now := time.Now()
		entry = pageTitleEntry{at: now, reason: reason}
		if retryDelay := upstreamRetryDelay(now, err); retryDelay > pageTitleNegativeTTL {
			entry.until = now.Add(retryDelay)
		}
		return "", false
	}
	entry = pageTitleEntry{at: time.Now(), title: title, ok: true}
	return title, true
}

// ResetPageTitleCache clears the title cache (tests and admin resets).
func ResetPageTitleCache() {
	pageTitleCache.Lock()
	defer pageTitleCache.Unlock()
	clear(pageTitleCache.entries)
	clear(pageTitleCache.pending)
}

func cachedPageTitleLocked(key pageTitleKey) (pageTitleEntry, bool) {
	entry, ok := pageTitleCache.entries[key]
	if !ok {
		return pageTitleEntry{}, false
	}
	ttl := pageTitleNegativeTTL
	if entry.ok {
		ttl = pageTitleCacheTTL
	}
	expiresAt := entry.at.Add(ttl)
	if entry.until.After(expiresAt) {
		expiresAt = entry.until
	}
	if !time.Now().Before(expiresAt) {
		delete(pageTitleCache.entries, key)
		return pageTitleEntry{}, false
	}
	return entry, true
}

func storePageTitleLocked(key pageTitleKey, value pageTitleEntry) {
	if len(pageTitleCache.entries) >= pageTitleMaxEntries {
		// Drop the oldest entry; the cache only needs to span one batch.
		var oldestKey pageTitleKey
		var oldest time.Time
		for key, entry := range pageTitleCache.entries {
			if oldest.IsZero() || entry.at.Before(oldest) {
				oldestKey, oldest = key, entry.at
			}
		}
		delete(pageTitleCache.entries, oldestKey)
	}
	pageTitleCache.entries[key] = value
}

// fetchPageTitle performs the single HTTP probe and extracts the title.
func fetchPageTitle(ctx context.Context, targetURL string, q Query) (string, error) {
	ctx, cancel := context.WithTimeout(EnsureContext(ctx), pageTitleTimeout)
	defer cancel()

	// The probe target is caller-supplied (anyone holding an API key picks the
	// URL), so it must never reach loopback/private/link-local addresses or a
	// cloud metadata endpoint: without the guard the server itself becomes the
	// SSRF request source. A remote proxy resolves the target independently
	// after our validation, reopening a DNS-rebinding window, so guarded title
	// probes always dial directly. GuardedDialContext pins the resolved IP and
	// every redirect hop is re-validated. If direct egress is unavailable, the
	// caller falls back to the URL-as-phrase SERP query (which may use a proxy).
	q = guardedTitleProbeQuery(q)
	resp, err := RawSearchRequest(ctx, targetURL, q)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusTooManyRequests {
		_, err := ReadRawSearchBody(resp)
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", &titleProbeError{status: resp.StatusCode}
	}

	reader, err := charset.NewReader(io.LimitReader(resp.Body, pageTitleMaxBytes), resp.Header.Get("Content-Type"))
	if err != nil {
		return "", err
	}
	return readPageTitle(reader)
}

func readPageTitle(reader io.Reader) (string, error) {
	tokens := html.NewTokenizer(reader)
	var title strings.Builder
	inTitle := false
	for {
		switch tokens.Next() {
		case html.StartTagToken, html.SelfClosingTagToken:
			name, _ := tokens.TagName()
			inTitle = string(name) == "title"
		case html.TextToken:
			if inTitle {
				title.Write(tokens.Text())
			}
		case html.EndTagToken:
			if inTitle {
				return normalizePageTitle(title.String()), nil
			}
		case html.ErrorToken:
			if err := tokens.Err(); !errors.Is(err, io.EOF) {
				return "", err
			}
			return normalizePageTitle(title.String()), nil
		}
	}
}

func guardedTitleProbeQuery(q Query) Query {
	q.ProxyURL = ""
	q.GuardPrivateNetworks = true
	q.Text = ""
	return q
}

type titleProbeError struct{ status int }

func (e *titleProbeError) Error() string { return "title probe HTTP " + http.StatusText(e.status) }

// normalizePageTitle trims and strips the trailing site name that Baidu SERPs
// and browsers append ("标题_华军软件园", "标题 - 站点名", "标题 | 站点名").
func normalizePageTitle(raw string) string {
	title := strings.TrimSpace(strings.Join(strings.Fields(raw), " "))
	if title == "" {
		return ""
	}
	// Drop a short trailing segment after a title/site separator. Only
	// separators that actually split the string are considered, and only the
	// last segment is dropped (site labels are short; article clauses are not).
	trimmed := title
	for _, sep := range []string{"_", "｜", "|", " — ", " – ", " - ", "－"} {
		parts := strings.Split(trimmed, sep)
		if len(parts) < 2 {
			continue
		}
		last := strings.TrimSpace(parts[len(parts)-1])
		if utf8.RuneCountInString(last) <= maxTitleSuffixRunes {
			trimmed = strings.TrimSpace(strings.Join(parts[:len(parts)-1], sep))
		}
	}
	if utf8.RuneCountInString(trimmed) < 2 {
		return title
	}
	return trimmed
}
