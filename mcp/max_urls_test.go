package mcp

import "testing"

func TestSetMaxJobURLs(t *testing.T) {
	old := maxJobURLs
	t.Cleanup(func() { maxJobURLs = old })
	SetMaxJobURLs(100)
	if maxJobURLs != 100 {
		t.Fatalf("maxJobURLs=%d, want 100", maxJobURLs)
	}
	SetMaxJobURLs(0)
	if maxJobURLs != 100 {
		t.Fatal("zero must not reset the configured ceiling")
	}
}
