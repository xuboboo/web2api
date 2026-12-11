package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestBingReplayReportsUnknownLayoutWithoutPromotingCards(t *testing.T) {
	var output bytes.Buffer
	if err := run("bing", []string{"testdata/bing-layout-change.html"}, &output); err != nil {
		t.Fatal(err)
	}
	var got report
	if err := json.NewDecoder(&output).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "no_rows" || got.Organic != 0 || !got.Ambiguous || got.CandidateCount != 2 {
		t.Fatalf("unexpected replay report: %+v", got)
	}
	if len(got.UnverifiedRegions) != 2 || got.UnverifiedRegions[0] != "#b_results > section:nth-child(1) > article:nth-child(2) > h2:nth-child(1)" {
		t.Fatalf("unexpected candidate locations: %v", got.UnverifiedRegions)
	}
}

func TestBingReplayDoesNotSuggestCandidatesOnEmptyOrChallengePages(t *testing.T) {
	for _, tt := range []struct{ page, start, want string }{
		{`<p>There are no results for this search.</p>`, "no_rows", "explicit_empty"},
		{`<div class="captcha">Enter the characters you see</div>`, "captcha", "captcha"},
	} {
		result := report{Status: tt.start}
		if err := inspectBing([]byte(tt.page), &result); err != nil {
			t.Fatal(err)
		}
		if result.Status != tt.want || result.CandidateCount != 0 {
			t.Fatalf("unexpected replay report: %+v", result)
		}
	}
}
