package bing

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
	"github.com/xuboboo/web2api/core"
)

// resultsPerPage is Bing's first= step between SERP pages.
const resultsPerPage = 10

// Bing implements core.SearchEngine for Bing SERP pages.
type Bing struct {
	core.Browser
	core.SearchEngineOptions
	// SearchBox submits queries through the homepage to avoid unrelated results.
	SearchBox bool
	logger    *core.EngineLogger
	// navCount is a pointer so the per-request scoped copy is vet-clean.
	navCount *atomic.Uint64
}

// bingHomepage is the warm-up target after a session rotation.
const bingHomepage = "https://www.bing.com/"

// New creates a Bing engine instance with browser/runtime options applied.
func New(browser core.Browser, opts core.SearchEngineOptions) *Bing {
	bing := Bing{Browser: browser, SearchBox: true, navCount: &atomic.Uint64{}}
	opts.Init()
	bing.SearchEngineOptions = opts
	bing.logger = core.NewEngineLogger("Bing")
	return &bing
}

// Name returns the stable engine identifier.
func (bing *Bing) Name() string {
	return "bing"
}

// maybeRotateSession recycles the browser-session cookies and optionally warms
// the homepage. Disabled by default (cmd/root.go sets 0/false); operators can
// enable it if their exit IP is flagged.
func (bing *Bing) maybeRotateSession(ctx context.Context) {
	every := bing.CookieRotateEvery
	if every <= 0 {
		return
	}
	if bing.navCount.Add(1)%uint64(every) != 0 {
		return
	}
	bing.DropLaneCookies(ctx)
	if !bing.HomepageWarmOnRotate {
		return
	}
	page, err := bing.Navigate(ctx, bingHomepage)
	if err != nil {
		bing.logger.Debug("Homepage warm-up after cookie rotation failed: %v", err)
		return
	}
	core.DeferClosePage(ctx, page, &bing.Browser)()
}

// checkCaptcha classifies the live page with classifyBingDocument
// (parse_html.go), the same classifier the browser search path uses.
func (bing *Bing) checkCaptcha(page *rod.Page) bool {
	if page == nil {
		return false
	}

	if info, err := page.Info(); err == nil {
		parsed, err := url.Parse(info.URL)
		if err == nil {
			path := strings.ToLower(parsed.Path)
			if strings.Contains(path, "turing") || strings.Contains(path, "captcha") {
				return true
			}
		}
	}
	return errors.Is(core.ClassifyFromPage(page, classifyBingDocument), core.ErrCaptcha)
}

// checkNoResults reports whether the page shows Bing's no-results message.
func (bing *Bing) checkNoResults(page *rod.Page) bool {
	return errors.Is(core.ClassifyFromPage(page, classifyBingDocument), core.ErrEmptyResult)
}

// loadInTab navigates the already open tab, keeping its Bing session. Navigate
// would open a fresh browser context instead.
func (bing *Bing) loadInTab(page *rod.Page, url string) error {
	defer core.TraceStage(page.GetContext(), "tab_navigation")()
	ctx, cancel := context.WithTimeout(page.GetContext(), bing.Timeout)
	defer cancel()
	timed := page.Context(ctx)
	status := core.WatchMainDocumentStatus(ctx, page)
	defer status.Stop()
	err := timed.Navigate(url)
	if statusErr := status.Err(); statusErr != nil {
		return statusErr
	}
	if err != nil {
		return err
	}
	loadErr := timed.Wait(rod.Eval(`() => document.readyState !== "loading"`))
	if statusErr := status.Err(); statusErr != nil {
		return statusErr
	}
	return loadErr
}

// typeInTab enters text in the search box of the open tab and submits its
// form. The box is a textarea, and Enter only adds a newline until Bing's
// scripts attach, so the form is submitted directly.
func (bing *Bing) typeInTab(page *rod.Page, text string) error {
	defer core.TraceStage(page.GetContext(), "form_submit")()
	box, err := page.Timeout(bing.GetSelectorTimeout()).Element(Selectors.SearchBox)
	if err != nil {
		return err
	}
	if err := box.SelectAllText(); err != nil {
		return err
	}
	if err := box.Input(text); err != nil {
		return err
	}
	previous, err := page.Info()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(page.GetContext(), bing.Timeout)
	defer cancel()
	status := core.WatchMainDocumentStatus(ctx, page)
	defer status.Stop()
	if _, err := box.Context(ctx).Eval(`() => this.form.requestSubmit()`); err != nil {
		if statusErr := status.Err(); statusErr != nil {
			return statusErr
		}
		return err
	}
	// Bing can update the results within the existing document, so a
	// DOMContentLoaded event is not required. Verify that this query reached
	// the search page before the parser starts waiting for result rows.
	for {
		info, err := page.Context(ctx).Info()
		if statusErr := status.Err(); statusErr != nil {
			return statusErr
		}
		if err == nil && info.URL != previous.URL {
			if search, parseErr := url.Parse(info.URL); parseErr == nil && search.Path == "/search" && search.Query().Get("q") == text {
				return nil
			}
			if bing.checkCaptcha(page.Context(ctx)) {
				return core.ErrCaptcha
			}
		}
		if err := core.SleepContext(ctx, 120*time.Millisecond); err != nil {
			return err
		}
	}
}

func (bing *Bing) acceptCookies(ctx context.Context, page *rod.Page) error {
	// Probe first so a banner-less SERP returns immediately instead of blocking
	// .Element for the full Timeout/10.
	if has, _, err := page.Has(Selectors.CookieBtn); err != nil || !has {
		return nil
	}
	consentBtn, err := page.Timeout(bing.Timeout / 10).Element(Selectors.CookieBtn)
	if err != nil {
		return nil
	}
	if err := consentBtn.Click(proto.InputMouseButtonLeft, 1); err != nil {
		bing.logger.Debug("Cookie consent click failed: %v", err)
	}

	return core.SleepContext(ctx, 500*time.Millisecond)
}

func bingElementMatches(el *rod.Element, selector string) bool {
	if el == nil {
		return false
	}
	matches, err := el.Matches(selector)
	return err == nil && matches
}

func (bing *Bing) parseResultElement(el *rod.Element, isAd bool, rank *core.RankState) (core.SearchResult, bool) {
	titleSelector := Selectors.Title
	if isAd {
		titleSelector = Selectors.AdTitle
	}

	titleElem, err := el.Element(titleSelector)
	if err != nil {
		bing.logger.Debug("Missing title")
		return core.SearchResult{}, false
	}
	attribute, err := titleElem.Attribute("href")
	if err != nil || attribute == nil || !usableBingHref(*attribute) {
		bing.logger.Debug("Missing or invalid URL")
		return core.SearchResult{}, false
	}
	href, err := titleElem.Property("href")
	if err != nil {
		bing.logger.Debug("Missing URL")
		return core.SearchResult{}, false
	}

	title := core.ElementAttribute(titleElem, "aria-label", "title")
	if title == "" {
		title = core.ElementText(titleElem)
	}
	if title == "" {
		title = core.FirstNonEmptyText(el, Selectors.TitleFallbacks...)
	}
	if title == "" {
		title = core.FirstNonEmptyAttribute(el, "aria-label", Selectors.TitleFallbacks...)
	}

	desc := core.FirstNonEmptyText(el, Selectors.DescPrimary, Selectors.DescFallback, Selectors.DescAny)
	if desc == "" {
		fullText, _ := el.Text()
		desc = core.NormalizeWhitespace(strings.Replace(fullText, title, "", 1))
	}

	return assembleBingRow(href.String(), title, desc, core.FirstNonEmptyText(el, Selectors.Cite), isAd, rank)
}

// Search executes a Bing web search and returns normalized search results.
// It may return core.ErrCaptcha or core.ErrSearchTimeout.
func (bing *Bing) Search(ctx context.Context, query core.Query) (results []core.SearchResult, err error) {
	return bing.search(ctx, query, "")
}

func (bing *Bing) search(ctx context.Context, query core.Query, indexTarget string) ([]core.SearchResult, error) {
	bing.maybeRotateSession(ctx)
	ctx = core.PrepareEngineContext(ctx, query, bing.Name())
	scoped := *bing
	scoped.logger = bing.logger.WithRequest(ctx)
	bing = &scoped

	bing.logger.Debug("Starting search, query: %+v", query)

	url, err := BuildURL(query)
	if err != nil {
		return nil, err
	}

	// Fresh /search sessions can return unrelated results (#69). Submit the full
	// query first, then apply paging/date filters in the same tab.
	landing := sessionURL(url)
	open, text := landing, ""
	if bing.SearchBox {
		open, text = homeSearch(url)
	}
	page, err := bing.Navigate(ctx, open)
	if err != nil {
		return nil, err
	}
	defer core.DeferClosePage(ctx, page, &bing.Browser)()

	if bing.checkCaptcha(page) {
		bing.logger.Error("Captcha detected: %s", open)
		return nil, core.ErrCaptcha
	}

	if err := bing.acceptCookies(ctx, page); err != nil {
		return nil, err
	}
	if bing.SearchBox {
		if err := bing.typeInTab(page, text); err != nil {
			if errors.Is(err, core.ErrRateLimited) || errors.Is(err, core.ErrBlocked) {
				return nil, err
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if bing.checkCaptcha(page) {
				return nil, core.ErrCaptcha
			}
			// Direct navigation can silently return unrelated results (#69).
			return nil, fmt.Errorf("%w: Bing search form: %w", core.ErrSearchTimeout, err)
		}
	}

	searchResults := []core.SearchResult{}
	var features []core.SerpFeature
	var incomplete error
	rank := core.NewRankStateAt(query.Start, query.Start+1)
	pageQuery := query
	for pagesFetched := 0; core.ShouldFetchResultPage(core.CountOrganicResults(searchResults), query.Limit, pagesFetched); pagesFetched++ {
		if pagesFetched > 0 {
			pageQuery.Start += resultsPerPage
			if url, err = BuildURL(pageQuery); err != nil {
				return nil, err
			}
		}
		pageResults, err := bing.parsePage(ctx, page, url, url != landing, rank, indexTarget)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// Keep earlier pages if a later one gets blocked.
			if len(searchResults) == 0 {
				return nil, err
			}
			if indexTarget != "" {
				incomplete = err
				break
			}
			bing.logger.Warn("Pagination stopped at %s (%s); returning %d results", url, err, len(searchResults))
			break
		}
		if len(pageResults) == 0 {
			break
		}
		if query.Features && pagesFetched == 0 {
			features = extractBingFeaturesFromPage(ctx, page)
		}
		previousCount := core.CountOrganicResults(searchResults)
		searchResults = core.DeduplicateResults(append(searchResults, pageResults...))
		if core.CountOrganicResults(searchResults) == previousCount {
			break
		}
	}

	if len(searchResults) == 0 {
		return searchResults, nil
	}
	deduped := core.LimitOrganicResults(searchResults, query.Limit)
	return core.AttachFeaturesToFirstResult(deduped, features), incomplete
}

func snapshotIndexHit(ctx context.Context, page *rod.Page, target string, limit int) []core.SearchResult {
	defer core.TraceStage(ctx, "bing_snapshot")()
	doc, err := core.DocumentFromPage(page)
	if err != nil || classifyBingDocument(doc) != nil {
		return nil
	}
	rows, err := parseBingDocument(doc)
	if err != nil || ctx.Err() != nil {
		return nil
	}
	rows = core.LimitOrganicResults(core.StripResultFeatures(rows, false), limit)
	if _, hit := core.IndexSERPContains(target, rows); hit {
		core.WithRequest(ctx).Debug("Bing snapshot matched index target")
		return rows
	}
	return nil
}

// parsePage optionally loads url in the session tab, then waits for result rows
// and parses them. An empty slice means Bing has no (more) results.
func (bing *Bing) parsePage(ctx context.Context, page *rod.Page, url string, load bool, rank *core.RankState, indexTarget string) ([]core.SearchResult, error) {
	if load {
		if err := bing.loadInTab(page, url); err != nil {
			return nil, err
		}
	}
	defer core.TraceStage(ctx, "wait_and_parse")()
	resultElements, _, err := core.WaitForElements(ctx, page, []string{Selectors.ResultItems, Selectors.Results}, bing.GetSelectorTimeout())
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Re-check captcha/no-results on timeout - Bing interstitials and
		// no-results pages can both render after WaitLoad.
		if bing.checkCaptcha(page) {
			bing.logger.Error("Captcha detected: %s", url)
			return nil, core.ErrCaptcha
		}
		if bing.checkNoResults(page) {
			return []core.SearchResult{}, nil
		}
		bing.logger.Error("Cannot parse organic results: %s", err)
		return nil, core.ErrSearchTimeout
	}
	bing.logger.Info("Found %d result containers", len(resultElements))
	// Once cards exist a snapshot can prove a direct hit without a CDP
	// round trip per field. A miss still requires the live parser.
	if indexTarget != "" {
		if rows := snapshotIndexHit(ctx, page, indexTarget, core.IndexCheckLimit); rows != nil {
			return rows, nil
		}
	}
	defer core.TraceStage(ctx, "bing_live_rows")()

	results := []core.SearchResult{}
	sawOrganic := false
	for _, result := range resultElements {
		isAd := bingElementMatches(result, Selectors.Ads)
		isOrganic := bingElementMatches(result, Selectors.Results)
		if !isAd && !isOrganic {
			continue
		}
		sawOrganic = sawOrganic || (isOrganic && !isAd)
		if srchRes, ok := bing.parseResultElement(result, isAd, rank); ok {
			results = append(results, srchRes)
		}
	}
	if sawOrganic && core.CountOrganicResults(results) == 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if bing.checkCaptcha(page) {
			return nil, core.ErrCaptcha
		}
		if bing.checkNoResults(page) {
			return []core.SearchResult{}, nil
		}
		return nil, core.ErrParser
	}
	return results, nil
}
