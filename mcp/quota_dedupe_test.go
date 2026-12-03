package mcp

import (
	"testing"
)

// MCP quota pre-sizing must count distinct pages, not raw URL entries. A batch
// of equivalent spellings used to reserve one unit per copy while core queried
// (and billed) only one.
func TestParseToolQuotaRequestDedupesNormalizedURLs(t *testing.T) {
	body := rpcMsg(1, "tools/call", map[string]any{
		"name": toolCheckIndexed,
		"arguments": map[string]any{
			"urls": []string{
				"https://example.test/a",
				"https://EXAMPLE.TEST/a/",
				"https://example.test:443/a",
				" https://example.test/a ",
				"https://example.test/a#frag",
				"https://example.test/b",
			},
			"engines": []string{"baidu"},
		},
	})
	got := ParseToolQuotaRequest([]byte(body))
	// 6 spellings -> 2 distinct pages; 1 engine -> 2 units.
	if got.URLCount != 2 {
		t.Fatalf("URLCount = %d, want 2 distinct pages: %+v", got.URLCount, got)
	}
	if len(got.Engines) != 1 || got.Async {
		t.Fatalf("engines/async wrong: %+v", got)
	}
}

// A single page repeated 21 times must not flip the call to async: dedupe
// happens before the job threshold is applied.
func TestParseToolQuotaRequestDedupeBeforeAsyncThreshold(t *testing.T) {
	urls := make([]string, 21)
	for i := range urls {
		urls[i] = "https://example.test/same"
	}
	body := rpcMsg(2, "tools/call", map[string]any{
		"name":      toolCheckIndexed,
		"arguments": map[string]any{"urls": urls, "engines": []string{"baidu"}},
	})
	got := ParseToolQuotaRequest([]byte(body))
	if got.URLCount != 1 || got.Async {
		t.Fatalf("expected 1 unit sync, got %+v", got)
	}
}
