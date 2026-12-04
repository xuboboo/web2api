package platform

import (
	"slices"
	"testing"
)

func TestDefaultEnginesIncludeSo360(t *testing.T) {
	if !slices.Contains(DefaultEngines, "so360") {
		t.Fatalf("DefaultEngines = %v, want so360 included", DefaultEngines)
	}
}
