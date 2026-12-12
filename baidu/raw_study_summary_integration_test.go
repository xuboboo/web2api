//go:build integration

package baidu

import (
	"slices"
	"testing"

	"github.com/xuboboo/web2api/core"
)

type rawStudyTiming struct {
	Samples     int    `json:"samples"`
	Unavailable int    `json:"unavailable"`
	SearchP50MS *int64 `json:"search_p50_ms,omitempty"`
	SearchP95MS *int64 `json:"search_p95_ms,omitempty"`
	TotalP50MS  *int64 `json:"total_p50_ms,omitempty"`
	TotalP95MS  *int64 `json:"total_p95_ms,omitempty"`
}

type rawStudyAccuracy struct {
	PositiveMatched int `json:"positive_matched"`
	PositiveNoMatch int `json:"positive_no_match"`
	NegativeMatched int `json:"negative_matched"`
	NegativeNoMatch int `json:"negative_no_match"`
	Unavailable     int `json:"unavailable"`
}

type rawStudySummary struct {
	PairedPositive    int                         `json:"paired_positive"`
	PairedNegative    int                         `json:"paired_negative"`
	RecoveredPositive int                         `json:"recovered_positive"`
	LostPositive      int                         `json:"lost_positive"`
	NewFalsePositive  int                         `json:"new_false_positive"`
	UnknownLabel      int                         `json:"unknown_label"`
	UnavailablePair   int                         `json:"unavailable_pair"`
	Timing            map[string]rawStudyTiming   `json:"timing"`
	Accuracy          map[string]rawStudyAccuracy `json:"accuracy"`
}

func summarizeRawStudy(rows []rawStudyRow) rawStudySummary {
	summary := rawStudySummary{
		Timing:   make(map[string]rawStudyTiming, 3),
		Accuracy: make(map[string]rawStudyAccuracy, 3),
	}
	for _, row := range rows {
		if row.Sample.Label != "positive" && row.Sample.Label != "negative" {
			summary.UnknownLabel++
			continue
		}
		before, after := row.Results["raw_url"], row.Results["raw_title"]
		if !validStudyVerdict(before) || !validStudyVerdict(after) || after.URLFallback {
			summary.UnavailablePair++
			continue
		}
		if row.Sample.Label == "positive" {
			summary.PairedPositive++
			if after.Verdict.Indexed && !before.Verdict.Indexed {
				summary.RecoveredPositive++
			}
			if !after.Verdict.Indexed && before.Verdict.Indexed {
				summary.LostPositive++
			}
		} else {
			summary.PairedNegative++
			if after.Verdict.Indexed && !before.Verdict.Indexed {
				summary.NewFalsePositive++
			}
		}
	}
	for _, strategy := range []string{"raw_url", "raw_title", "browser"} {
		summary.Timing[strategy] = summarizeRawStudyTiming(rows, strategy)
		summary.Accuracy[strategy] = summarizeRawStudyAccuracy(rows, strategy)
	}
	return summary
}

func summarizeRawStudyAccuracy(rows []rawStudyRow, strategy string) rawStudyAccuracy {
	var accuracy rawStudyAccuracy
	for _, row := range rows {
		label := row.Sample.Label
		if label != "positive" && label != "negative" {
			continue
		}
		observation := row.Results[strategy]
		switch {
		case !validStudyVerdict(observation), strategy == "raw_title" && observation.URLFallback:
			accuracy.Unavailable++
		case label == "positive" && observation.Verdict.Indexed:
			accuracy.PositiveMatched++
		case label == "positive":
			accuracy.PositiveNoMatch++
		case observation.Verdict.Indexed:
			accuracy.NegativeMatched++
		default:
			accuracy.NegativeNoMatch++
		}
	}
	return accuracy
}

func validStudyVerdict(observation rawStudyObservation) bool {
	verdict := observation.Verdict
	if observation.Error != "" || verdict == nil {
		return false
	}
	if verdict.Indexed {
		return verdict.Match == core.IndexMatchExact && verdict.MatchedResultURL != ""
	}
	return verdict.Match == core.IndexMatchNone && verdict.MatchedResultURL == ""
}

func summarizeRawStudyTiming(rows []rawStudyRow, strategy string) rawStudyTiming {
	var searchTimes, totalTimes []int64
	for _, row := range rows {
		observation := row.Results[strategy]
		if !validStudyVerdict(observation) || strategy == "raw_title" && observation.URLFallback {
			continue
		}
		searchTimes = append(searchTimes, observation.ElapsedMS)
		total := observation.ElapsedMS
		// Both title-based arms can be deployed independently, so each arm
		// bears the publisher request cost when measuring its own total.
		if row.TitleFound != nil && (strategy == "browser" || strategy == "raw_title" && *row.TitleFound) {
			total += row.TitleMS
		}
		totalTimes = append(totalTimes, total)
	}
	slices.Sort(searchTimes)
	slices.Sort(totalTimes)
	return rawStudyTiming{
		Samples:     len(searchTimes),
		Unavailable: len(rows) - len(searchTimes),
		SearchP50MS: rawStudyPercentile(searchTimes, 50),
		SearchP95MS: rawStudyPercentile(searchTimes, 95),
		TotalP50MS:  rawStudyPercentile(totalTimes, 50),
		TotalP95MS:  rawStudyPercentile(totalTimes, 95),
	}
}

func rawStudyPercentile(sorted []int64, percentile int) *int64 {
	if len(sorted) == 0 {
		return nil
	}
	rank := (len(sorted)*percentile + 99) / 100
	return &sorted[rank-1]
}

func TestSummarizeRawStudyKeepsUnavailableAndUnknownSeparate(t *testing.T) {
	miss := rawStudyObservation{Verdict: &core.IndexCheckSuccess{Match: core.IndexMatchNone}}
	hit := rawStudyObservation{Verdict: &core.IndexCheckSuccess{Indexed: true, Match: core.IndexMatchExact, MatchedResultURL: "https://example.com/article"}}
	withoutEvidence := rawStudyObservation{Verdict: &core.IndexCheckSuccess{Indexed: true, Match: core.IndexMatchExact}}
	rows := []rawStudyRow{
		{Sample: rawStudySample{Label: "positive"}, Results: map[string]rawStudyObservation{"raw_url": miss, "raw_title": hit, "browser": hit}},
		{Sample: rawStudySample{Label: "positive"}, Results: map[string]rawStudyObservation{"raw_url": hit, "raw_title": miss}},
		{Sample: rawStudySample{Label: "negative"}, Results: map[string]rawStudyObservation{"raw_url": miss, "raw_title": hit, "browser": miss}},
		{Sample: rawStudySample{Label: "unknown"}, Results: map[string]rawStudyObservation{"raw_url": miss, "raw_title": hit}},
		{Sample: rawStudySample{Label: "positive"}, Results: map[string]rawStudyObservation{"raw_url": hit, "raw_title": {Error: "title_unavailable"}}},
		{Sample: rawStudySample{Label: "negative"}, Results: map[string]rawStudyObservation{"raw_url": miss, "raw_title": withoutEvidence}},
	}
	summary := summarizeRawStudy(rows)
	if summary.PairedPositive != 2 || summary.PairedNegative != 1 || summary.RecoveredPositive != 1 || summary.LostPositive != 1 || summary.NewFalsePositive != 1 || summary.UnknownLabel != 1 || summary.UnavailablePair != 2 {
		t.Fatalf("unexpected paired study summary: %+v", summary)
	}
	if timing := summarizeRawStudy(nil).Timing["browser"]; timing.TotalP50MS != nil || timing.Samples != 0 {
		t.Fatalf("unobserved browser timing must stay unavailable: %+v", timing)
	}
	for strategy, want := range map[string]rawStudyAccuracy{
		"raw_url":   {PositiveMatched: 2, PositiveNoMatch: 1, NegativeNoMatch: 2},
		"raw_title": {PositiveMatched: 1, PositiveNoMatch: 1, NegativeMatched: 1, Unavailable: 2},
		"browser":   {PositiveMatched: 1, NegativeNoMatch: 1, Unavailable: 3},
	} {
		if got := summary.Accuracy[strategy]; got != want {
			t.Errorf("%s accuracy: got %+v, want %+v", strategy, got, want)
		}
	}
}

func TestSummarizeRawStudyLatencyIncludesTitleProbe(t *testing.T) {
	miss := &core.IndexCheckSuccess{Match: core.IndexMatchNone}
	found, missing := true, false
	rows := []rawStudyRow{
		{TitleFound: &found, TitleMS: 40, Results: map[string]rawStudyObservation{
			"raw_url": {Verdict: miss, ElapsedMS: 20}, "raw_title": {Verdict: miss, ElapsedMS: 15}, "browser": {Verdict: miss, ElapsedMS: 30},
		}},
		{TitleFound: &missing, TitleMS: 90, Results: map[string]rawStudyObservation{
			"raw_url": {Verdict: miss, ElapsedMS: 50}, "raw_title": {Error: "title_unavailable"}, "browser": {Verdict: miss, ElapsedMS: 20, URLFallback: true},
		}},
	}
	summary := summarizeRawStudy(rows)
	for strategy, want := range map[string][5]int64{
		"raw_url":   {2, 20, 50, 20, 50},
		"raw_title": {1, 15, 15, 55, 55},
		"browser":   {2, 20, 30, 70, 110},
	} {
		timing := summary.Timing[strategy]
		if timing.SearchP50MS == nil || timing.SearchP95MS == nil || timing.TotalP50MS == nil || timing.TotalP95MS == nil {
			t.Fatalf("%s is missing percentiles: %+v", strategy, timing)
		}
		got := [5]int64{int64(timing.Samples), *timing.SearchP50MS, *timing.SearchP95MS, *timing.TotalP50MS, *timing.TotalP95MS}
		if got != want {
			t.Errorf("%s statistics: got %v, want %v", strategy, got, want)
		}
	}
}
