package platform

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/xuboboo/web2api/core"
)

type scheduledActivationFailure struct {
	*core.Server
	failed bool
}

func (s *scheduledActivationFailure) ActivateBilledIndexJob(id, marker, fingerprint string) (*core.IndexJob, error) {
	if !s.failed {
		s.failed = true
		return nil, errors.New("temporary activation failure")
	}
	return s.Server.ActivateBilledIndexJob(id, marker, fingerprint)
}

func TestScheduleRetryAcrossWeekBoundaryKeepsOriginalCharge(t *testing.T) {
	env := newTestEnv(t, http.StatusOK, false)
	keyID, _ := createKey(t, env, login(t, env.app), "scheduled-retry", 10)
	opts := core.DefaultServerOptions()
	opts.IndexJobDir = t.TempDir()
	server := core.NewServerWithOptions("127.0.0.1", 0, opts, consoleJobEngine{})
	t.Cleanup(func() { _ = server.Shutdown() })
	env.p.engineControl = &scheduledActivationFailure{Server: server}

	first := time.Date(2026, 12, 6, 23, 30, 0, 0, time.UTC)
	schedule := scheduledJob{ID: "schedule_retry", UserID: "operator", KeyID: keyID, URLs: []string{"https://example.test/"}, Engines: []string{"baidu"}, Frequency: "weekly", Enabled: true, NextAt: first}
	if err := env.p.putSchedules(map[string]scheduledJob{schedule.ID: schedule}); err != nil {
		t.Fatal(err)
	}
	env.p.runDueSchedules(t.Context(), first)
	items, err := env.p.scheduleSettings()
	pending := items[schedule.ID]
	if err != nil || pending.RetryFor == nil || !pending.RetryFor.Equal(first) || pending.LastJobID != "" {
		t.Fatalf("pending schedule: %+v, err=%v", pending, err)
	}
	jobID, _ := billedJobIdentity(schedule.UserID, keyID, "schedule-"+schedule.ID+"-2026-W49")
	if raw, err := env.p.store.GetSetting("scheduled_job:" + jobID); err != nil || len(raw) == 0 {
		t.Fatalf("charged job lost its notice metadata: %s, err=%v", jobID, err)
	}
	env.p.runDueSchedules(t.Context(), first.Add(time.Hour))
	items, err = env.p.scheduleSettings()
	retried := items[schedule.ID]
	if err != nil || retried.LastJobID != jobID || retried.LastCycle != "2026-W49" ||
		retried.RetryFor != nil || !retried.NextAt.Equal(first.Add(7*24*time.Hour)) {
		t.Fatalf("retry changed scheduled occurrence: %+v, err=%v", retried, err)
	}
	key, err := env.p.store.GetKeyByID(keyID)
	if err != nil || key == nil || key.UsedTotal != 1 {
		t.Fatalf("retry must charge exactly once: key=%+v err=%v", key, err)
	}
}

func TestScheduleCreateDisabledByDefault(t *testing.T) {
	env := newTestEnv(t, http.StatusOK, false)
	opts := core.DefaultServerOptions()
	opts.IndexJobDir = t.TempDir()
	srv := core.NewServerWithOptions("127.0.0.1", 0, opts, consoleJobEngine{})
	t.Cleanup(func() { _ = srv.Shutdown() })
	env.p.engineControl = srv
	env.p.RegisterAdmin(env.app, nil, nil)
	token := login(t, env.app)
	keyID, _ := createKey(t, env, token, "schedule", 100)
	status, body := doJSON(t, env.app, http.MethodPost, "/api/index/check/schedules", map[string]any{"name": "Daily audit", "key_id": keyID, "urls": []string{"https://example.test", "https://EXAMPLE.TEST/"}, "engines": []string{"baidu"}, "frequency": "daily", "enabled": true, "last_job_id": "ignored", "retry_for": "2026-12-06T00:00:01Z"}, adminHeaders(token))
	if status != http.StatusCreated || body["enabled"] != false || body["last_job_id"] != nil || body["retry_for"] != nil {
		t.Fatalf("new schedule not safely disabled: %d %v", status, body)
	}
	if urls, ok := body["urls"].([]any); !ok || len(urls) != 1 {
		t.Fatalf("schedule did not deduplicate normalized URLs: %v", body)
	}
	status, listed := doJSON(t, env.app, http.MethodGet, "/api/index/check/schedules", nil, adminHeaders(token))
	if status != 200 || len(listed["items"].([]any)) != 1 {
		t.Fatalf("list schedule: %d %v", status, listed)
	}
	id := body["id"].(string)
	status, changed := doJSON(t, env.app, http.MethodPatch, "/api/index/check/schedules/"+id, map[string]any{"enabled": true}, adminHeaders(token))
	if status != http.StatusOK || changed["enabled"] != true {
		t.Fatalf("enable schedule: %d %v", status, changed)
	}
	status, _ = doJSON(t, env.app, http.MethodPatch, "/api/index/check/schedules/"+id, map[string]any{"enabled": false}, adminHeaders(token))
	if status != http.StatusOK {
		t.Fatalf("disable schedule status %d", status)
	}
	status, _ = doJSON(t, env.app, http.MethodPost, "/api/index/check/schedules", map[string]any{"name": "bad", "key_id": keyID, "urls": []string{"file:///etc/passwd"}, "engines": []string{"baidu"}, "frequency": "daily"}, adminHeaders(token))
	if status != http.StatusBadRequest {
		t.Fatalf("invalid URL status %d", status)
	}
	longURL := "https://example.test/" + strings.Repeat("a", maxScheduledURLBytes)
	status, _ = doJSON(t, env.app, http.MethodPost, "/api/index/check/schedules", map[string]any{"name": "long URL", "key_id": keyID, "urls": []string{longURL}, "engines": []string{"baidu"}, "frequency": "daily"}, adminHeaders(token))
	if status != http.StatusBadRequest {
		t.Fatalf("overlong URL status %d", status)
	}
	status, _ = doJSON(t, env.app, http.MethodPost, "/api/index/check/schedules", map[string]any{"name": "missing key", "key_id": "missing", "urls": []string{"https://example.test"}, "engines": []string{"baidu"}, "frequency": "daily"}, adminHeaders(token))
	if status != http.StatusBadRequest {
		t.Fatalf("missing billing key must be a form error, got %d", status)
	}
}

func TestScheduleCapacityBoundsPersistentSettings(t *testing.T) {
	base := map[string]scheduledJob{
		"one": {UserID: "owner", URLs: make([]string, 5000)},
	}
	if scheduleCapacityExceeded(base, "owner", 5000) {
		t.Fatal("capacity should allow the 10000 URL limit")
	}
	if !scheduleCapacityExceeded(base, "owner", 5001) {
		t.Fatal("capacity should reject URL total above 10000")
	}
	for i := 1; i < maxSchedulesPerUser; i++ {
		base[fmt.Sprintf("user-%d", i)] = scheduledJob{UserID: "owner", URLs: []string{"https://example.test"}}
	}
	if !scheduleCapacityExceeded(base, "owner", 1) {
		t.Fatal("capacity should reject more than 20 schedules for one user")
	}
	total := make(map[string]scheduledJob, maxSchedulesTotal)
	for i := 0; i < maxSchedulesTotal; i++ {
		total[fmt.Sprintf("schedule-%d", i)] = scheduledJob{UserID: fmt.Sprintf("owner-%d", i), URLs: []string{"https://example.test"}}
	}
	if !scheduleCapacityExceeded(total, "new-owner", 1) {
		t.Fatal("capacity should reject more than 100 schedules globally")
	}
}
