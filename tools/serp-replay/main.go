// Command serp-replay runs Web2API parsers against saved HTML without fetching it.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/xuboboo/web2api/baidu"
	"github.com/xuboboo/web2api/bing"
	"github.com/xuboboo/web2api/core"
	"github.com/xuboboo/web2api/so360"
	"github.com/xuboboo/web2api/sogou"
)

type report struct {
	File               string   `json:"file"`
	Engine             string   `json:"engine"`
	Status             string   `json:"status"`
	Organic            int      `json:"organic"`
	Ads                int      `json:"ads"`
	RecognizedRows     int      `json:"recognized_rows,omitempty"`
	CandidateCount     int      `json:"candidate_count,omitempty"`
	Ambiguous          bool     `json:"ambiguous,omitempty"`
	UnverifiedRegions  []string `json:"unverified_regions,omitempty"`
	SuggestedSelectors []string `json:"suggested_selectors,omitempty"`
}

func main() {
	engine := flag.String("engine", "bing", "parser to run: bing, baidu, sogou or so360")
	flag.Parse()
	if flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: serp-replay [-engine bing] file.html [file.html ...]")
		os.Exit(2)
	}
	if err := run(*engine, flag.Args(), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(engine string, paths []string, output io.Writer) error {
	parsers := map[string]func(io.Reader) ([]core.SearchResult, error){
		"bing": bing.ParseHTML, "baidu": baidu.ParseHTML, "sogou": sogou.ParseHTML, "so360": so360.ParseHTML,
	}
	parse, ok := parsers[engine]
	if !ok {
		return fmt.Errorf("unsupported engine %q", engine)
	}
	encoder := json.NewEncoder(output)
	for _, path := range paths {
		sample, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rows, parseErr := parse(bytes.NewReader(sample))
		result := report{File: path, Engine: engine, Organic: core.CountOrganicResults(rows)}
		result.Ads = len(rows) - result.Organic
		switch {
		case errors.Is(parseErr, core.ErrCaptcha):
			result.Status = "captcha"
		case errors.Is(parseErr, core.ErrParser):
			result.Status = "parser_failure"
		case parseErr != nil:
			return fmt.Errorf("parse %s: %w", path, parseErr)
		case result.Organic > 0:
			result.Status = "organic_results"
		case result.Ads > 0:
			result.Status = "ads_only"
		default:
			result.Status = "no_rows"
		}
		if engine == "bing" {
			if err := inspectBing(sample, &result); err != nil {
				return fmt.Errorf("inspect %s: %w", path, err)
			}
		}
		if err := encoder.Encode(result); err != nil {
			return err
		}
	}
	return nil
}

func inspectBing(sample []byte, result *report) error {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(sample))
	if err != nil {
		return err
	}
	result.RecognizedRows = doc.Find(bing.Selectors.ResultItems).Length()
	if result.Status == "captcha" || result.Organic > 0 {
		return nil
	}
	pageStatus := core.ClassifyChallengeDocument(doc, core.DocSignals{EmptyMarkers: bing.Selectors.NoResultsMarkers})
	if errors.Is(pageStatus, core.ErrEmptyResult) {
		result.Status = "explicit_empty"
		return nil
	}
	// These are locations to inspect. Unfamiliar card markup cannot prove that
	// a link is an organic result, even if the card resembles one.
	const excluded = `li.b_ad, [data-kind="sponsored"], [data-kind="recommendation"], [role="complementary"]`
	groups := map[string]int{}
	doc.Find("#b_results h2").Each(func(_ int, heading *goquery.Selection) {
		if heading.Closest(excluded).Length() > 0 {
			return
		}
		link := heading.Find("a[href]").First()
		href, _ := link.Attr("href")
		if strings.TrimSpace(link.Text()) == "" || !(strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") || strings.HasPrefix(href, "/ck/a")) {
			return
		}
		result.CandidateCount++
		// Only suggest repeated structures. Check every match against the
		// same exclusions; never use these hints to change a live verdict.
		parent := goquery.NodeName(heading.Parent())
		switch parent {
		case "article", "section", "li", "div":
			selector := "#b_results " + parent + `:not([data-kind]):not(.b_ad) > h2 a[href]`
			if link.Is(selector) {
				groups[selector]++
			}
		}
		if len(result.UnverifiedRegions) < 8 {
			result.UnverifiedRegions = append(result.UnverifiedRegions, regionPath(heading))
		}
	})
	result.Ambiguous = result.CandidateCount > 1
	for selector, count := range groups {
		if count < 2 {
			continue
		}
		matches := doc.Find(selector)
		if matches.Length() == count && matches.Closest(excluded).Length() == 0 {
			result.SuggestedSelectors = append(result.SuggestedSelectors, selector)
		}
	}
	slices.Sort(result.SuggestedSelectors)
	return nil
}

func regionPath(node *goquery.Selection) string {
	path := ""
	for depth := 0; depth < 6 && node.Length() != 0; depth++ {
		if node.Is("#b_results") {
			return "#b_results" + path
		}
		path = fmt.Sprintf(" > %s:nth-child(%d)%s", goquery.NodeName(node), node.PrevAll().Length()+1, path)
		node = node.Parent()
	}
	return strings.TrimPrefix(path, " > ")
}
