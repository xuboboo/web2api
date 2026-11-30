package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestActiveLogPruneByTime(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "logs.txt")
	w, err := newRotatingFileWriterWithRetention(path, 1<<20, 5, 1)
	if err != nil {
		t.Fatalf("writer: %v", err)
	}
	t.Cleanup(func() { _ = w.Close() })

	old := time.Now().AddDate(0, 0, -10).Format(time.RFC3339Nano)
	recent := time.Now().Format(time.RFC3339Nano)
	lines := []string{
		fmt.Sprintf("{\"time\":\"%s\",\"level\":\"info\",\"msg\":\"expired\"}", old),
		fmt.Sprintf("{\"time\":\"%s\",\"level\":\"info\",\"msg\":\"keep\"}", recent),
		"unparseable-line-kept",
	}
	for _, line := range lines {
		if _, err := w.Write([]byte(line + "\n")); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	removed := w.PruneActiveExpired()
	if removed != 1 {
		t.Fatalf("removed=%d want=1", removed)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "expired") {
		t.Fatalf("expired line still present: %s", text)
	}
	if !strings.Contains(text, "keep") || !strings.Contains(text, "unparseable-line-kept") {
		t.Fatalf("valid/unparseable lines lost: %s", text)
	}
	if _, err := w.Write([]byte("after-prune\n")); err != nil {
		t.Fatalf("write after prune: %v", err)
	}
}
