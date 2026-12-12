package bing

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sirupsen/logrus"
	"github.com/xuboboo/web2api/core"
)

// Compile-time proof that Bing participates in index checks.
var _ core.IndexChecker = (*Bing)(nil)

// CheckIndexed implements core.IndexChecker: it looks targetURL up through
// Bing's own SERP pipeline, limit 10, and returns the parsed candidates for
// core's normalization matching. The existing Search path is reused unchanged,
// so browser fingerprints and captcha handling stay in effect. runtime carries
// proxy/TLS settings selected by the resilience layer.
//
// Query form (2026-11 实测):
//   - 历史 "url:<url>" 操作符在 cn.bing.com 已失效(4/4 miss,返回无关页),弃用;
//   - 单一查询词不稳: 带 scheme 的完整 URL 对 go.dev 等域名会被当成 "https 是什么"
//     命中百科,而去 scheme 的 www.xxx 深链接(如 onlinedown.net/article/...)
//     会被当成 "www 是什么" 命中百科。两种形式各有盲区。
//   - 故按优先级依次尝试带引号的完整 URL、完整 URL、去 scheme 的 host+path;
//     任一 SERP 含目标 URL 的精确候选即早停返回，查询全部完成后才报告未命中。
//     匹配始终由 core 用原始 targetURL 归一化,查询词只影响 Bing 检索。
func (bing *Bing) CheckIndexed(ctx context.Context, targetURL string, runtime core.Query) ([]core.SearchResult, error) {
	targetURL = strings.TrimSpace(targetURL)
	if targetURL == "" {
		return nil, fmt.Errorf("%w: index check target URL is empty", core.ErrEngineInternal)
	}

	search := func(ctx context.Context, query core.Query) ([]core.SearchResult, error) {
		return bing.search(ctx, query, targetURL)
	}
	results, err := checkIndexVariants(ctx, targetURL, runtime, search)
	return verifyIndexByTitle(ctx, targetURL, runtime, results, err, core.FetchPageTitle, search)
}

// verifyIndexByTitle runs targeted headline probes within one deadline.
// Prefer the article identifier when it can be paired with a title keyword.
func verifyIndexByTitle(ctx context.Context, targetURL string, runtime core.Query, results []core.SearchResult, lookupErr error,
	fetchTitle func(context.Context, string, core.Query) (string, bool),
	search func(context.Context, core.Query) ([]core.SearchResult, error),
) ([]core.SearchResult, error) {
	if ctx.Err() != nil || (lookupErr != nil && !errors.Is(lookupErr, core.ErrSearchTimeout)) {
		return results, lookupErr
	}
	if _, found := core.IndexSERPContains(targetURL, results); found {
		return results, lookupErr
	}
	target, err := url.Parse(targetURL)
	if err != nil || target.Hostname() == "" {
		return results, lookupErr
	}
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	title, ok := fetchTitle(probeCtx, targetURL, runtime)
	if !ok || probeCtx.Err() != nil {
		return results, lookupErr
	}
	for i, query := range bingIndexTitleQueries(target, title, runtime) {
		if err := probeCtx.Err(); err != nil {
			return results, err
		}
		stop := core.TraceStage(probeCtx, "bing_title_variant")
		candidates, err := core.SearchIndexVariant(probeCtx, query, search)
		stop()
		core.WithRequest(probeCtx).WithField("variant", i).WithField("rows", len(candidates)).WithError(err).Debug("Bing title lookup")
		if _, found := bingIndexHit(probeCtx, targetURL, candidates, err); found {
			return candidates, nil
		}
		if err != nil {
			// An incomplete title search can still be recovered by a later
			// exact hit. Without one it cannot confirm a miss.
			lookupErr = err
			if probeCtx.Err() == nil && errors.Is(err, core.ErrSearchTimeout) {
				continue
			}
			return results, lookupErr
		}
	}
	return results, lookupErr
}

var bingArticleID = regexp.MustCompile(`^([0-9]{6,})\.[[:alpha:]]+$`)
var bingHeadlineKeyword = regexp.MustCompile(`[A-Za-z][A-Za-z0-9]{3,}`)

func bingIndexTitleQueries(target *url.URL, title string, runtime core.Query) []core.Query {
	host := target.Hostname()
	full := core.IndexCheckQuery(title, runtime)
	full.Site = host
	var queries []core.Query
	id := bingArticleID.FindStringSubmatch(path.Base(target.Path))
	keyword := bingHeadlineKeyword.FindString(title)
	if len(id) > 1 && keyword != "" {
		queries = append(queries, core.IndexCheckQuery(`site:`+host+` "`+id[1]+`" `+keyword, runtime))
	}
	queries = append(queries, full)
	if split := strings.IndexAny(title, "，,：:！!"); split >= 0 {
		lead := strings.TrimSpace(strings.ReplaceAll(title[:split], `"`, " "))
		if utf8.RuneCountInString(lead) >= 8 {
			domain := strings.TrimPrefix(host, "www.")
			queries = append(queries, core.IndexCheckQuery(`site:`+domain+` "`+lead+`"`, runtime))
		}
	}
	return queries
}

func checkIndexVariants(ctx context.Context, targetURL string, runtime core.Query, search func(context.Context, core.Query) ([]core.SearchResult, error)) ([]core.SearchResult, error) {
	queries := bingIndexQueries(targetURL)
	var union []core.SearchResult
	var incomplete error
	for i, queryText := range queries {
		stop := core.TraceStage(ctx, "bing_url_variant")
		results, err := core.SearchIndexVariant(ctx, core.IndexCheckQuery(queryText, runtime), search)
		stop()
		core.WithRequest(ctx).WithField("variant", i).WithField("rows", len(results)).WithError(err).Debug("Bing URL lookup")
		if candidate, found := bingIndexHit(ctx, targetURL, results, err); found {
			logrus.WithFields(logrus.Fields{"engine": "bing", "query_variant": i, "candidate": candidate}).Debug("index check hit")
			return results, nil
		}
		if err != nil {
			// An organic-results timeout can affect just one query form. Let
			// another form prove a hit while the request still has time.
			if ctx.Err() != nil || core.IsContextDone(err) || core.IsProxyChallengeError(err) || (i == 0 && !errors.Is(err, core.ErrSearchTimeout)) {
				return nil, err
			}
			incomplete = err
			logrus.WithField("engine", "bing").WithError(err).Debug("index check query variant failed")
			continue
		}
		union = append(union, results...)
	}
	if incomplete != nil {
		return nil, incomplete
	}
	// No form produced a direct hit. Return the union so core's pass 2 (opaque
	// redirect resolution) and total_results still see every candidate observed.
	return core.DeduplicateResults(union), nil
}

// Partial pages can prove a hit if a later page timed out or failed to parse.
// An upstream challenge or cancellation still takes precedence.
func bingIndexHit(ctx context.Context, targetURL string, results []core.SearchResult, err error) (string, bool) {
	if ctx.Err() != nil || (err != nil && !errors.Is(err, core.ErrSearchTimeout) && !errors.Is(err, core.ErrParser)) {
		return "", false
	}
	return core.IndexSERPContains(targetURL, results)
}

// bingIndexQueries returns the SERP query forms to try, most reliable first.
// 2026-11 live probe: the quoted full URL is a strict superset of every other
// form (10/10 indexed URLs hit vs 9/10 unquoted full, 8/10 scheme-stripped).
// It is therefore primary; the other two are fallbacks for upstream drift.
// The retired "url:" operator is intentionally absent.
func bingIndexQueries(targetURL string) []string {
	forms := []string{"\"" + targetURL + "\""}
	if targetURL != "" && !containsString(forms, targetURL) {
		forms = append(forms, targetURL)
	}
	if stripped := bingIndexQuery(targetURL); stripped != targetURL && !containsString(forms, stripped) {
		forms = append(forms, stripped)
	}
	return forms
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// bingIndexQuery strips the URL scheme for the SERP query phrase. Bing treats
// "https://" as a keyword on some hosts (e.g. https://go.dev -> "https" baike
// article), while the bare host+path resolves to the site's own result. The
// returned candidates are still matched against the original targetURL by core.
func bingIndexQuery(targetURL string) string {
	if i := strings.Index(targetURL, "://"); i >= 0 {
		return targetURL[i+3:]
	}
	return targetURL
}
