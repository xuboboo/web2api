package core

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestSearchIndexVariantRetriesOnlyIncompleteQueries(t *testing.T) {
	ctx := context.WithValue(t.Context(), indexVariantCacheKey{}, &indexVariantCache{results: make(map[[3]string][]SearchResult)})
	calls := map[string]int{}
	search := func(_ context.Context, q Query) ([]SearchResult, error) {
		calls[q.Text]++
		if q.Text == "backup" && calls[q.Text] == 1 {
			return nil, ErrSearchTimeout
		}
		return []SearchResult{{URL: "https://example.test/article"}}, nil
	}
	primary, backup := Query{Text: "primary", ProxyURL: "proxy-a"}, Query{Text: "backup", ProxyURL: "proxy-a"}
	if _, err := SearchIndexVariant(ctx, primary, search); err != nil {
		t.Fatal(err)
	}
	if _, err := SearchIndexVariant(ctx, backup, search); !errors.Is(err, ErrSearchTimeout) {
		t.Fatalf("backup error = %v, want timeout", err)
	}
	for _, q := range []Query{primary, backup} {
		if rows, err := SearchIndexVariant(ctx, q, search); err != nil || len(rows) != 1 {
			t.Fatalf("retry of %q: rows=%v err=%v", q.Text, rows, err)
		}
	}
	if calls["primary"] != 1 || calls["backup"] != 2 {
		t.Fatalf("unexpected calls: %v", calls)
	}
	primary.ProxyURL = "proxy-b"
	if _, err := SearchIndexVariant(ctx, primary, search); err != nil || calls["primary"] != 2 {
		t.Fatalf("a different proxy must run its own search: calls=%v err=%v", calls, err)
	}
}

func TestTitleMatchScore(t *testing.T) {
	cases := []struct {
		name   string
		probed string
		result string
		min    float64
		max    float64
	}{
		{
			name:   "same headline, source suffix appended",
			probed: "小米物联网白皮书发布：3 大突破与 11.6 亿台设备经验开放",
			result: "小米物联网白皮书发布:3 大突破与 11.6 亿台设备经验开放_华军软件园",
			min:    0.9, max: 1.0,
		},
		{
			name:   "baidu truncates the head with an ellipsis",
			probed: "WorkBuddy 5.9.1 跨设备迁移：三类数据一键导入，任务默认暂停",
			result: "...跨设备迁移:三类数据一键导入,任务默认暂停_华军软件园",
			min:    IndexTitleMatchThreshold, max: 1.0,
		},
		{
			name:   "different article on the same beat",
			probed: "华为云开源具身世界模型：两项评测第一，80% 企业选昇腾云",
			result: "谷歌 A2UI 1.0 协议发布:6 个渲染器与 0.15 版本线_华军软件园",
			min:    0, max: IndexTitleMatchThreshold - 0.01,
		},
	}
	for _, tc := range cases {
		got := TitleMatchScore(tc.probed, tc.result)
		if got < tc.min || got > tc.max {
			t.Errorf("%s: score %.3f outside [%.2f, %.2f]", tc.name, got, tc.min, tc.max)
		}
	}
}

func TestEvaluateIndexSERPByTitleAcceptsSameHost(t *testing.T) {
	target := "https://www.example.test/article/10048594.htm"
	results := []SearchResult{
		{URL: "https://www.example.test/article/10048594.htm",
			Title: "...跨设备迁移:三类数据一键导入,任务默认暂停_华军软件园"},
	}
	verdict := EvaluateIndexSERP(context.Background(), target, results, IndexResolveOptions{
		Title:      "WorkBuddy 5.9.1 跨设备迁移：三类数据一键导入，任务默认暂停",
		TitleMatch: true,
	})
	if !verdict.Indexed || verdict.Match != IndexMatchExact {
		t.Fatalf("expected indexed verdict, got %+v", verdict)
	}
	if verdict.MatchedResultURL != "https://www.example.test/article/10048594.htm" {
		t.Errorf("matched_result_url = %q", verdict.MatchedResultURL)
	}
}

func TestEvaluateIndexSERPByTitleAcceptsMobileHostOfSameSite(t *testing.T) {
	target := "https://www.example.test/article/10047373.htm"
	results := []SearchResult{
		{URL: "https://m.example.test/article/10047373.htm",
			Title: "刚刚!豆包将正式收费!AI免费时代要结束了?!_华军软件园"},
	}
	verdict := EvaluateIndexSERP(context.Background(), target, results, IndexResolveOptions{
		Title:      "刚刚！豆包将正式收费！AI免费时代要结束了？！",
		TitleMatch: true,
	})
	if !verdict.Indexed {
		t.Fatalf("mobile host of the same publisher must count as our page: %+v", verdict)
	}
}

func TestIndexHostAlias(t *testing.T) {
	cases := []struct{ host, want string }{
		{"www.onlinedown.net", "onlinedown.net"},
		{"m.onlinedown.net", "onlinedown.net"},
		{"news.sina.com.cn", "news.sina.com.cn"},
		{"example.org", "example.org"},
	}
	for _, tc := range cases {
		if got := indexHostAlias(tc.host); got != tc.want {
			t.Errorf("indexHostAlias(%q) = %q, want %q", tc.host, got, tc.want)
		}
	}
}

func TestEvaluateIndexSERPByTitleRejectsForeignReprint(t *testing.T) {
	target := "https://www.example.test/article/10048594.htm"
	results := []SearchResult{
		{URL: "https://reprint.example.org/copy", Title: "小米物联网白皮书发布:3 大突破与 11.6 亿台设备经验开放"},
	}
	verdict := EvaluateIndexSERP(context.Background(), target, results, IndexResolveOptions{
		Title:      "小米物联网白皮书发布：3 大突破与 11.6 亿台设备经验开放",
		TitleMatch: true,
	})
	if verdict.Indexed {
		t.Fatalf("a same-headline page on another host is not our page: %+v", verdict)
	}
}

func TestEvaluateIndexSERPByTitleWithoutTitleIsNotIndexed(t *testing.T) {
	target := "https://www.example.test/article/1.htm"
	results := []SearchResult{{URL: "https://www.example.test/article/2.htm", Title: "随便什么标题"}}
	verdict := EvaluateIndexSERP(context.Background(), target, results, IndexResolveOptions{TitleMatch: true})
	if verdict.Indexed {
		// No URL match, and the title probe cannot read the page title in a unit
		// test: nothing may be asserted as indexed.
		t.Fatalf("unknown title must not produce an indexed verdict: %+v", verdict)
	}
}

func TestBaiduTitleMatchDoesNotConfuseAdjacentArticles(t *testing.T) {
	const target = "https://www.onlinedown.net/article/10049854.htm"
	const title = "MiniMax M4对比Opus 5.5，6项基准差距逐项拆解"
	opts := IndexResolveOptions{TitleMatch: true, Title: title}
	wrong := SearchResult{URL: "https://www.onlinedown.net/article/10049855.htm", Title: title}
	if got := EvaluateIndexSERP(t.Context(), target, []SearchResult{wrong}, opts); got.Indexed {
		t.Fatalf("same title at a different article URL matched: %+v", got)
	}
	exact := SearchResult{URL: "http://www.onlinedown.net/article/10049854.htm", Title: title}
	if got := EvaluateIndexSERP(t.Context(), target, []SearchResult{wrong, exact}, opts); !got.Indexed || got.MatchedResultURL != exact.URL {
		t.Fatalf("expected the observed Baidu destination: %+v", got)
	}
}

func TestBaiduVerifiesMIPRedirectWithoutTitleEvidence(t *testing.T) {
	const target = "https://www.onlinedown.net/soft/20272226.htm"
	const mip = "https://mip.onlinedown.net/soft/20272226.htm"
	for _, tc := range []struct {
		name, candidate, location, target string
		wantLookup, indexed               bool
		ad, disabled                      bool
	}{
		{name: "redirects to input", candidate: mip, location: target, target: target, wantLookup: true, indexed: true},
		{name: "redirects to nearby page", candidate: mip, location: strings.Replace(target, "20272226", "20272227", 1), target: target, wantLookup: true},
		{name: "drops requested query", candidate: mip + "?id=2", location: target, target: target + "?id=2", wantLookup: true},
		{name: "redirect restores requested query", candidate: mip, location: target + "?id=2", target: target + "?id=2", wantLookup: true, indexed: true},
		{name: "redirects to another domain", candidate: mip, location: "https://example.com/soft/20272226.htm", target: target, wantLookup: true},
		{name: "no redirect", candidate: mip, target: target, wantLookup: true},
		{name: "same title at neighboring MIP URL", candidate: strings.Replace(mip, "20272226", "20272227", 1), target: target},
		{name: "unrelated MIP domain", candidate: "https://mip.example.com/soft/20272226.htm", target: target},
		{name: "sponsored result", candidate: mip, location: target, target: target, ad: true},
		{name: "other engines", candidate: mip, location: target, target: target, disabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			opts := IndexResolveOptions{
				verifyMIPRedirect: !tc.disabled,
				Query:             Query{ProxyURL: "http://proxy.example.com:8080"},
				Fetch: func(_ context.Context, candidate string, q Query) (*http.Response, error) {
					calls++
					if candidate != tc.candidate || !q.GuardPrivateNetworks || q.ProxyURL != "" {
						t.Fatalf("unexpected candidate or unguarded publisher lookup: candidate=%q guard=%v", candidate, q.GuardPrivateNetworks)
					}
					resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}
					if tc.location != "" {
						resp.StatusCode = http.StatusMovedPermanently
						resp.Header.Set("Location", tc.location)
					}
					return resp, nil
				},
			}
			got := EvaluateIndexSERP(t.Context(), tc.target, []SearchResult{{URL: tc.candidate, Ad: tc.ad}}, opts)
			if got.Indexed != tc.indexed || (got.Indexed && got.MatchedResultURL != tc.candidate) ||
				(calls == 1) != tc.wantLookup || calls > 1 {
				t.Fatalf("verdict=%+v requests=%d, want indexed=%v lookup=%v", got, calls, tc.indexed, tc.wantLookup)
			}
		})
	}
}

func TestBaiduTitleMatchReusesRedirectAndRejectsSiblingHost(t *testing.T) {
	const target = "https://www.example.test/article/1.htm"
	const title = "一篇测试文章的完整标题"
	const wrapped = "https://www.baidu.com/link?url=wrapped"
	calls := 0
	verdict := EvaluateIndexSERP(t.Context(), target, []SearchResult{
		{URL: wrapped, Title: title},
		{URL: wrapped, Title: title},
	}, IndexResolveOptions{
		TitleMatch: true,
		Title:      title,
		Fetch: func(context.Context, string, Query) (*http.Response, error) {
			calls++
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": {"https://news.example.test/article/1.htm"}},
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		},
	})
	if verdict.Indexed || calls != 1 {
		t.Fatalf("sibling subdomain must not match and wrapper must be fetched once: verdict=%+v calls=%d", verdict, calls)
	}
}

func TestPerEngineCooldownTiers(t *testing.T) {
	cfg := EngineCooldownConfig{
		StepsMinutes:      []int{10, 30, 120},
		ResetAfterMinutes: 240,
		PerEngine: map[string]EngineCooldownConfig{
			"baidu": {StepsMinutes: []int{2, 10, 30}},
		},
	}
	mgr := newEngineCooldownManager(cfg)
	if got := mgr.tier("baidu", 1); got.Minutes() != 2 {
		t.Errorf("baidu tier1 = %v, want 2m", got)
	}
	if got := mgr.tier("baidu", 3); got.Minutes() != 30 {
		t.Errorf("baidu tier3 = %v, want 30m", got)
	}
	if got := mgr.tier("sogou", 1); got.Minutes() != 10 {
		t.Errorf("sogou tier1 = %v, want 10m", got)
	}
	if got := mgr.tier("baidu", 9); got.Minutes() != 30 {
		t.Errorf("baidu last tier repeats: got %v, want 30m", got)
	}
}
