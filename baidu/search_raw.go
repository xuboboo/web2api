package baidu

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/xuboboo/web2api/core"
)

// SearchRaw fetches a Baidu SERP over plain HTTP and parses it. It backs the
// browser engine's fallback path and the CLI's raw mode.
func SearchRaw(ctx context.Context, query core.Query) (results []core.SearchResult, err error) {
	ctx = core.PrepareEngineContext(ctx, query, "baidu")

	searchURL, err := BuildURL(query)
	if err != nil {
		return nil, err
	}
	core.WithRequest(ctx).WithField("url", searchURL).Debug(fmt.Sprintf("Baidu URL built: %s", searchURL))

	res, err := core.RawSearchRequest(ctx, searchURL, query)
	if err != nil {
		return nil, err
	}
	defer core.DrainAndCloseResponse(res)
	core.WithRequest(ctx).WithField("status_code", res.StatusCode).Debug(
		fmt.Sprintf("Baidu Raw response: code=%d", res.StatusCode),
	)

	body, err := core.ReadRawSearchBody(res)
	if err != nil {
		return nil, err
	}
	parsedResults, err := parseHTML(bytes.NewReader(body))
	if errors.Is(err, core.ErrEmptyResult) {
		return []core.SearchResult{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(parsedResults) == 0 {
		return nil, fmt.Errorf("%w: baidu raw search returned no parseable results", core.ErrParser)
	}
	if query.Start > 0 {
		for i := range parsedResults {
			if parsedResults[i].AbsoluteRank > 0 {
				parsedResults[i].AbsoluteRank += query.Start
			}
			if parsedResults[i].Ad {
				continue
			}
			parsedResults[i].Rank = query.Start + parsedResults[i].Rank
		}
	}
	core.WithRequest(ctx).WithField("results_count", len(parsedResults)).Debug(
		fmt.Sprintf("Baidu Raw results : %v", parsedResults),
	)

	deduped := core.StripResultFeatures(core.DeduplicateResults(parsedResults), query.Features)
	return core.LimitOrganicResults(deduped, query.Limit), nil
}
