//go:build integration
// +build integration

package bing

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/xuboboo/web2api/core"
	"github.com/xuboboo/web2api/testutil"
	"github.com/xuboboo/web2api/testutil/ithelper"
)

func TestSearchBing(t *testing.T) {
	ithelper.RunEngineTests(t, func(b *core.Browser) core.SearchEngine {
		return New(*b, ithelper.EngineOptions())
	})
}

func TestBingBrowserParsePageMatchesOfflineClassification(t *testing.T) {
	testutil.RequireIntegration(t)
	const ad = `<li class="b_ad"><h2><a href="https://ads.example/">Sponsored</a></h2></li>`
	const organic = `<li class="b_algo"><h2><a href="https://example.org/article/42">Article</a></h2></li>`
	const broken = `<li class="b_algo"><h2><a href="#">Broken article</a></h2></li>`
	cases := []struct {
		path, html string
		wantErr    error
		wantRows   int
	}{
		{"/organic", `<ol id="b_results">` + ad + organic + `</ol>`, nil, 2},
		{"/broken", `<ol id="b_results">` + ad + broken + `</ol>`, core.ErrParser, 0},
		{"/ads", `<ol id="b_results">` + ad + `</ol>`, nil, 1},
		{"/empty", `There are no results for this search.`, nil, 0},
		{"/captcha", `<div class="captcha">Enter the characters you see</div>`, core.ErrCaptcha, 0},
	}
	mux := http.NewServeMux()
	for _, tc := range cases {
		mux.HandleFunc(tc.path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, tc.html)
		})
	}
	server := httptest.NewServer(mux)
	defer server.Close()
	engine := New(*ithelper.CreateBrowser(t), core.SearchEngineOptions{SelectorTimeout: 1})
	for _, tc := range cases {
		t.Run(tc.path[1:], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			page, err := engine.Navigate(ctx, server.URL+tc.path)
			if err != nil {
				t.Fatal(err)
			}
			defer core.DeferClosePage(ctx, page, &engine.Browser)()
			hit := snapshotIndexHit(ctx, page, "https://example.org/article/42", 10)
			if (len(hit) > 0) != (tc.path == "/organic") {
				t.Fatalf("unexpected snapshot verdict: %v", hit)
			}
			if hit := snapshotIndexHit(ctx, page, "https://ads.example/", 10); len(hit) != 0 {
				t.Fatal("snapshot accepted an ad")
			}
			rows, err := engine.parsePage(ctx, page, server.URL+tc.path, false, core.NewRankState(0), "")
			if !errors.Is(err, tc.wantErr) || len(rows) != tc.wantRows {
				t.Fatalf("browser returned %d rows, %v; want %d rows, %v", len(rows), err, tc.wantRows, tc.wantErr)
			}
			offline, err := ParseHTML(strings.NewReader(tc.html))
			if !errors.Is(err, tc.wantErr) || len(offline) != len(rows) {
				t.Fatalf("offline returned %d rows, %v; want %d rows, %v", len(offline), err, len(rows), tc.wantErr)
			}
			for i, row := range offline {
				browserRow := rows[i]
				if row.URL != browserRow.URL || row.Title != browserRow.Title || row.Ad != browserRow.Ad || row.Rank != browserRow.Rank || row.AbsoluteRank != browserRow.AbsoluteRank {
					t.Fatalf("row %d differs: offline %+v, browser %+v", i, row, browserRow)
				}
			}
		})
	}
}

// TestBingSearchForm runs typeInTab against a local page: the stale text is
// replaced, the session survives the submit, and a form that doesn't navigate
// fails instead of leaving us on the homepage.
func TestBingSearchForm(t *testing.T) {
	testutil.RequireIntegration(t)
	const text = `嫦娥六号 2024年月背采样返回 & "moon" site:example.org filetype:pdf`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/search" {
			if cookie, err := r.Cookie("session"); err != nil || cookie.Value != "kept" {
				t.Error("form navigation lost the session")
			}
			if r.URL.Query().Get("q") == "upstream limit" || r.URL.Query().Has("limited") {
				w.Header().Set("Retry-After", "2700")
				w.WriteHeader(http.StatusTooManyRequests)
			}
			_, _ = fmt.Fprint(w, "results")
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "kept"})
		_, _ = fmt.Fprint(w, `<form action="/search"><textarea id="sb_form_q" name="q">stale query</textarea></form>`)
	}))
	defer server.Close()

	engine := New(*ithelper.CreateBrowser(t), core.SearchEngineOptions{})
	engine.Timeout = 5 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	page, err := engine.Navigate(ctx, server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer core.DeferClosePage(ctx, page, &engine.Browser)()

	if err := engine.typeInTab(page, text); err != nil {
		t.Fatal(err)
	}
	info, err := page.Info()
	if err != nil {
		t.Fatal(err)
	}
	if u, err := url.Parse(info.URL); err != nil || u.Query().Get("q") != text {
		t.Fatalf("submitted URL=%s, error=%v", info.URL, err)
	}
	if err := engine.loadInTab(page, server.URL+"/search?first=11"); err != nil {
		t.Fatalf("same-tab paging: %v", err)
	}
	if err := engine.loadInTab(page, server.URL+"/search?limited=1"); !errors.Is(err, core.ErrRateLimited) {
		t.Fatalf("same-tab pagination upstream limit: %v", err)
	}
	if err := engine.loadInTab(page, server.URL); err != nil {
		t.Fatal(err)
	}
	if err := engine.typeInTab(page, "upstream limit"); !errors.Is(err, core.ErrRateLimited) {
		t.Fatalf("form submission upstream limit: %v", err)
	}

	if _, err := page.Eval(`() => {
		document.body.innerHTML = '<form><textarea id="sb_form_q" name="q"></textarea></form>';
		document.querySelector('form').onsubmit = function (event) {
			event.preventDefault();
			history.pushState(null, '', '/search?q=' + encodeURIComponent(this.q.value));
		};
	}`); err != nil {
		t.Fatal(err)
	}
	if err := engine.typeInTab(page, "same document query"); err != nil {
		t.Fatalf("same-document submission: %v", err)
	}

	if _, err := page.Eval(`() => document.body.innerHTML = '<form onsubmit="event.preventDefault()"><textarea id="sb_form_q" name="q"></textarea></form>'`); err != nil {
		t.Fatal(err)
	}
	engine.Timeout = 200 * time.Millisecond
	if err := engine.typeInTab(page, text); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("submission without navigation: %v", err)
	}
}
