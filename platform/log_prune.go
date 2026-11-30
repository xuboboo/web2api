package platform

// Shared time-based pruning for the JSON Lines trails (audit.log, api_calls.log).
// Unparseable lines are preserved verbatim; a failure leaves the original file
// intact because the rewrite goes through a sibling temp file and rename.

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"
)

type timedLogLine struct {
	TS   time.Time `json:"ts"`
	Time time.Time `json:"time"`
}

func (t timedLogLine) timestamp() time.Time {
	if !t.TS.IsZero() {
		return t.TS
	}
	return t.Time
}

func rewriteTimedJSONL(path string, cutoff time.Time) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	kept := make([]string, 0, 256)
	removed := 0
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var t timedLogLine
		if err := json.Unmarshal([]byte(line), &t); err != nil {
			kept = append(kept, line)
			continue
		}
		ts := t.timestamp()
		if !ts.IsZero() && ts.Before(cutoff) {
			removed++
			continue
		}
		kept = append(kept, line)
	}
	if err := errors.Join(scanner.Err(), f.Close()); err != nil {
		return 0, err
	}
	if removed == 0 {
		return 0, nil
	}
	tmp := path + ".prune.tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	for _, line := range kept {
		if _, err := out.WriteString(line + "\n"); err != nil {
			_ = out.Close()
			_ = os.Remove(tmp)
			return 0, err
		}
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	return removed, nil
}
