package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/sirupsen/logrus"
)

const cooldownCheckpointMaxBytes = 64 << 10

type cooldownCheckpoint struct {
	Version int                                `json:"version"`
	Engines map[string]cooldownCheckpointEntry `json:"engines"`
}

type cooldownCheckpointEntry struct {
	Until       time.Time     `json:"until"`
	Reason      string        `json:"reason"`
	Blocks      int           `json:"consecutive_blocks"`
	LastBlockAt time.Time     `json:"last_block_at"`
	LastErrorAt time.Time     `json:"last_error_at"`
	Step        time.Duration `json:"step_ns"`
}

// restore is called before searches and job workers can access the manager.
func (m *engineCooldownManager) restore(path string, engines []SearchEngine) {
	if path == "" {
		return
	}
	m.statePath = path
	checkpoint, err := readCooldownCheckpoint(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		logrus.WithError(err).Warn("Load engine cooldown checkpoint failed")
		return
	}
	now := m.now()
	for _, engine := range engines {
		name := normalizeEngineName(engine.Name())
		entry, ok := checkpoint.Engines[name]
		if !ok || !entry.Until.After(now) || entry.Blocks < 0 || entry.Step < 0 {
			continue
		}
		if entry.Reason != CooldownReasonNatural && entry.Reason != CooldownReasonForced {
			continue
		}
		m.states[name] = &engineCooldownState{
			until:             entry.Until,
			reason:            entry.Reason,
			consecutiveBlocks: entry.Blocks,
			lastBlockAt:       entry.LastBlockAt,
			lastErrorAt:       entry.LastErrorAt,
			stepDuration:      entry.Step,
		}
	}
}

func readCooldownCheckpoint(path string) (cooldownCheckpoint, error) {
	var checkpoint cooldownCheckpoint
	file, err := os.Open(path)
	if err != nil {
		return checkpoint, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, cooldownCheckpointMaxBytes+1))
	if err != nil {
		return checkpoint, err
	}
	if len(data) > cooldownCheckpointMaxBytes {
		return checkpoint, fmt.Errorf("engine cooldown checkpoint exceeds %d bytes", cooldownCheckpointMaxBytes)
	}
	if err := json.Unmarshal(data, &checkpoint); err != nil {
		return checkpoint, err
	}
	if checkpoint.Version != 1 {
		return checkpoint, fmt.Errorf("unknown engine cooldown checkpoint version %d", checkpoint.Version)
	}
	return checkpoint, nil
}

// persistLocked keeps checkpoint writes in the same order as state transitions.
func (m *engineCooldownManager) persistLocked(now time.Time) {
	if m.statePath == "" {
		return
	}
	checkpoint := cooldownCheckpoint{Version: 1, Engines: make(map[string]cooldownCheckpointEntry)}
	for name, st := range m.states {
		if st.until.After(now) {
			checkpoint.Engines[name] = cooldownCheckpointEntry{
				Until: st.until, Reason: st.reason, Blocks: st.consecutiveBlocks,
				LastBlockAt: st.lastBlockAt, LastErrorAt: st.lastErrorAt, Step: st.stepDuration,
			}
		}
	}
	if err := writeCooldownCheckpoint(m.statePath, checkpoint); err != nil {
		logrus.WithError(err).Warn("Save engine cooldown checkpoint failed")
	}
}

func writeCooldownCheckpoint(path string, checkpoint cooldownCheckpoint) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".engine-cooldown-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	writeErr := json.NewEncoder(file).Encode(checkpoint)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
