package platform

import "testing"

func TestSetMaxBilledIndexJobURLs(t *testing.T) {
	old := maxBilledIndexJobURLs
	t.Cleanup(func() { maxBilledIndexJobURLs = old })
	SetMaxBilledIndexJobURLs(100)
	if maxBilledIndexJobURLs != 100 {
		t.Fatalf("maxBilledIndexJobURLs=%d, want 100", maxBilledIndexJobURLs)
	}
	SetMaxBilledIndexJobURLs(0)
	if maxBilledIndexJobURLs != 100 {
		t.Fatal("zero must not reset the configured ceiling")
	}
}
