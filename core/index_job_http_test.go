package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

// newJobTestServer mounts the index routes the platform normally registers, so
// the handler contract is exercised end to end (202 → poll → CSV).
func newJobTestServer(t *testing.T, withJobs bool) (*Server, *indexEngineMock) {
	t.Helper()
	eng := &indexEngineMock{
		name: "baidu", initialized: true,
		serpFn: func(_ context.Context, targetURL string, _ Query) ([]SearchResult, error) {
			return []SearchResult{{Rank: 1, URL: targetURL, Title: "self"}}, nil
		},
	}
	opts := DefaultServerOptions()
	opts.RequestTimeout = 0
	opts.IndexRequestTimeout = 0
	if withJobs {
		opts.IndexJobDir = t.TempDir()
		opts.IndexJobChunk = 5
	}
	srv := NewServerWithOptions("127.0.0.1", 0, opts, eng)
	t.Cleanup(func() { _ = srv.Shutdown() })

	app := srv.FiberApp()
	app.Post("/v1/index/check", srv.IndexCheckHandler)
	app.Get("/v1/index/check/jobs", srv.IndexJobListHandler)
	app.Get("/v1/index/check/jobs/:id", srv.IndexJobStatusHandler)
	app.Get("/v1/index/check/jobs/:id/results", srv.IndexJobResultsHandler)
	app.Delete("/v1/index/check/jobs/:id", srv.IndexJobCancelHandler)
	return srv, eng
}

func TestConsoleJobHTTPIsolation(t *testing.T) {
	srv, _ := newJobTestServer(t, true)
	ctx := WithJobUser(WithJobOwner(context.Background(), "billing-key"), "alice")
	job, apiErr := srv.jobs.Submit(ctx, []string{"https://example.test/a"}, []string{"baidu"})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	app := srv.FiberApp()
	principal := func(c *fiber.Ctx) error {
		c.SetUserContext(WithConsoleJobAccess(c.UserContext(), c.Get("X-Test-User"), c.Get("X-Test-Admin") == "1"))
		return c.Next()
	}
	app.Get("/api/index/check/jobs", principal, srv.IndexJobListHandler)
	app.Get("/api/index/check/jobs/:id", principal, srv.IndexJobStatusHandler)
	app.Get("/api/index/check/jobs/:id/results", principal, srv.IndexJobResultsHandler)
	for _, user := range []string{"alice", "bob"} {
		req := httptest.NewRequest(http.MethodGet, "/api/index/check/jobs/"+job.ID+"/results?partial=true", nil)
		req.Header.Set("X-Test-User", user)
		resp, err := app.Test(req, -1)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if (user == "alice" && resp.StatusCode != 200) || (user == "bob" && resp.StatusCode != 404) {
			t.Fatalf("partial result scope %s: %d", user, resp.StatusCode)
		}
	}
	for _, tc := range []struct {
		user, admin string
		status      int
	}{{"alice", "", 200}, {"bob", "", 404}, {"admin", "1", 200}, {"", "", 404}} {
		req := httptest.NewRequest(http.MethodGet, "/api/index/check/jobs/"+job.ID, nil)
		req.Header.Set("X-Test-User", tc.user)
		req.Header.Set("X-Test-Admin", tc.admin)
		resp, err := app.Test(req, -1)
		if err != nil {
			t.Fatal(err)
		}
		body := readAll(t, resp)
		if resp.StatusCode != tc.status {
			t.Fatalf("user=%q status=%d want=%d body=%s", tc.user, resp.StatusCode, tc.status, body)
		}
		if tc.status == 200 && !strings.Contains(body, "/api/index/check/jobs/") {
			t.Fatalf("console response has incorrect links: %s", body)
		}
	}
}

func postIndexCheck(t *testing.T, srv *Server, urls []string) *http.Response {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"urls": urls, "engines": []string{"baidu"}})
	req := httptest.NewRequest(http.MethodPost, "/v1/index/check", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.FiberApp().Test(req, -1)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	return resp
}

func getJSON(t *testing.T, srv *Server, path string) (*http.Response, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	resp, err := srv.FiberApp().Test(req, -1)
	if err != nil {
		t.Fatalf("request %s: %v", path, err)
	}
	payload := map[string]any{}
	if strings.Contains(resp.Header.Get("Content-Type"), "json") {
		_ = json.NewDecoder(resp.Body).Decode(&payload)
	}
	return resp, payload
}

func TestIndexCheckLargeBatchReturnsJob(t *testing.T) {
	srv, _ := newJobTestServer(t, true)

	urls := make([]string, 0, 25)
	for i := 0; i < 25; i++ {
		urls = append(urls, fmt.Sprintf("https://example.test/a/%d", i))
	}
	resp := postIndexCheck(t, srv, urls)
	body := readAll(t, resp)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d, want 202: %s", resp.StatusCode, body)
	}
	var accepted indexJobAccepted
	if err := json.Unmarshal([]byte(body), &accepted); err != nil {
		t.Fatalf("decode: %v (%s)", err, body)
	}
	if accepted.JobID == "" || accepted.Total != 25 {
		t.Fatalf("accepted = %+v", accepted)
	}
	if !strings.HasSuffix(accepted.PollURL, "/v1/index/check/jobs/"+accepted.JobID) {
		t.Fatalf("poll_url = %q", accepted.PollURL)
	}
	if !strings.Contains(accepted.CSVURL, "format=csv") {
		t.Fatalf("csv_url = %q", accepted.CSVURL)
	}

	// Poll until done.
	var view map[string]any
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		_, view = getJSON(t, srv, "/v1/index/check/jobs/"+accepted.JobID)
		if view["status"] == "done" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if view["status"] != "done" {
		t.Fatalf("job did not finish: %v", view)
	}
	if int(view["completed"].(float64)) != 25 || int(view["indexed"].(float64)) != 25 {
		t.Fatalf("counters = %v", view)
	}
	if view["progress"].(float64) != 1 {
		t.Fatalf("progress = %v", view["progress"])
	}

	// Results as CSV.
	req := httptest.NewRequest(http.MethodGet, "/v1/index/check/jobs/"+accepted.JobID+"/results?format=csv", nil)
	csvResp, err := srv.FiberApp().Test(req, -1)
	if err != nil {
		t.Fatalf("csv request: %v", err)
	}
	csvBody := readAll(t, csvResp)
	if !strings.Contains(csvResp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("content type = %q", csvResp.Header.Get("Content-Type"))
	}
	lines := strings.Split(strings.TrimSpace(strings.TrimPrefix(csvBody, "\ufeff")), "\r\n")
	if len(lines) != 26 {
		t.Fatalf("csv rows = %d, want 26 (header + 25): %q", len(lines), csvBody[:min(len(csvBody), 300)])
	}

	// Paged JSON results.
	_, page := getJSON(t, srv, "/v1/index/check/jobs/"+accepted.JobID+"/results?offset=20&limit=10")
	if int(page["count"].(float64)) != 5 {
		t.Fatalf("paged count = %v", page["count"])
	}
}

func TestDrainingRejectsAsyncSubmissionsWithoutScheduling(t *testing.T) {
	srv, eng := newJobTestServer(t, true)
	srv.SetDraining(true)
	urls := make([]string, MaxIndexCheckURLs+1)
	for i := range urls {
		urls[i] = fmt.Sprintf("https://example.test/drain/%d", i)
	}
	resp := postIndexCheck(t, srv, urls)
	body := readAll(t, resp)
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" ||
		!strings.Contains(body, "server_draining") {
		t.Fatalf("REST draining response: status=%d body=%s", resp.StatusCode, body)
	}
	_, err := srv.SubmitIndexJob(t.Context(), urls, []string{"baidu"})
	apiErr, ok := err.(*APIError)
	if !ok || apiErr.ErrorCode != "server_draining" {
		t.Fatalf("MCP draining response: %v", err)
	}
	stored, err := srv.jobs.Store().ListMeta()
	if err != nil || len(stored) != 0 || len(eng.calls()) != 0 {
		t.Fatalf("drain scheduled work: jobs=%d engine calls=%d err=%v", len(stored), len(eng.calls()), err)
	}
}

func TestIndexCheckSmallBatchStaysSynchronous(t *testing.T) {
	srv, _ := newJobTestServer(t, true)
	resp := postIndexCheck(t, srv, []string{"https://example.test/a/1", "https://example.test/a/2"})
	body := readAll(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (sync contract): %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "\"results\"") {
		t.Fatalf("sync body missing results: %s", body)
	}
}

func TestIndexCheckSmallBatchExplicitAsync(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("jobs=%t", enabled), func(t *testing.T) {
			srv, _ := newJobTestServer(t, enabled)
			req := httptest.NewRequest(http.MethodPost, "/v1/index/check?async=1", strings.NewReader(`{"urls":["https://example.test/a"],"engines":["baidu"]}`))
			req.Header.Set("Content-Type", "application/json")
			resp, err := srv.FiberApp().Test(req, -1)
			if err != nil {
				t.Fatal(err)
			}
			body := readAll(t, resp)
			want := http.StatusAccepted
			if !enabled {
				want = http.StatusNotImplemented
			}
			if resp.StatusCode != want {
				t.Fatalf("status=%d want=%d body=%s", resp.StatusCode, want, body)
			}
			if enabled && !strings.Contains(body, `"job_id"`) {
				t.Fatalf("missing job ID: %s", body)
			}
		})
	}
}

func TestIndexCheckLargeBatchWithoutJobsIsRejected(t *testing.T) {
	srv, _ := newJobTestServer(t, false)
	urls := make([]string, 0, 21)
	for i := 0; i < 21; i++ {
		urls = append(urls, fmt.Sprintf("https://example.test/b/%d", i))
	}
	resp := postIndexCheck(t, srv, urls)
	body := readAll(t, resp)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "TOO_MANY_URLS") {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
}

func TestIndexJobStatusUnknownIDIs404(t *testing.T) {
	srv, _ := newJobTestServer(t, true)
	resp, _ := getJSON(t, srv, "/v1/index/check/jobs/job_does_not_exist")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
}

// The console playground now uses the SAME async-job path as the public API:
// submitting >20 URLs returns 202 + a job id that the console polls, instead of
// a 400. This test pins the new contract so a future regression to the old
// synchronous ceiling is caught.
func TestPlaygroundAcceptsLargeBatchAsJob(t *testing.T) {
	srv, _ := newJobTestServer(t, true)
	app := srv.FiberApp()
	app.Post("/v1/api/playground/check", srv.IndexCheckHandler)

	urls := make([]string, 0, 21)
	for i := 0; i < 21; i++ {
		urls = append(urls, fmt.Sprintf("https://example.test/p/%d", i))
	}
	body, _ := json.Marshal(map[string]any{"urls": urls, "engines": []string{"baidu"}})
	req := httptest.NewRequest(http.MethodPost, "/v1/api/playground/check", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	payload := readAll(t, resp)
	if resp.StatusCode != http.StatusAccepted || !strings.Contains(payload, "job_id") {
		t.Fatalf("playground must accept a large batch as a job: status=%d body=%s", resp.StatusCode, payload)
	}
	if !strings.Contains(payload, "/api/index/check/jobs/") || strings.Contains(payload, "\"/v1/index/check/jobs/") {
		t.Fatalf("playground job self links must use the console job API: body=%s", payload)
	}
}

// With the job queue disabled, a large batch is still rejected (nothing to
// queue into). This is the only path that keeps the 20-URL ceiling.
func TestPlaygroundLargeBatchRejectedWithoutJobs(t *testing.T) {
	srv, _ := newJobTestServer(t, false)
	app := srv.FiberApp()
	app.Post("/v1/api/playground/check", srv.IndexCheckHandler)

	urls := make([]string, 0, 21)
	for i := 0; i < 21; i++ {
		urls = append(urls, fmt.Sprintf("https://example.test/p/%d", i))
	}
	body, _ := json.Marshal(map[string]any{"urls": urls, "engines": []string{"baidu"}})
	req := httptest.NewRequest(http.MethodPost, "/v1/api/playground/check", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	payload := readAll(t, resp)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(payload, "TOO_MANY_URLS") {
		t.Fatalf("playground without jobs must keep the ceiling: status=%d body=%s", resp.StatusCode, payload)
	}
}

// The playground is mounted under /web-tool/api. Its 202 self links must point
// at the console job API, never at the API-key-guarded /v1 plane.
func TestJobURLsPlaygroundUsesConsoleJobPath(t *testing.T) {
	app := fiber.New()
	var poll, results, csv string
	app.Post("/web-tool/api/playground/check", func(c *fiber.Ctx) error {
		poll, results, csv = jobURLs(c, "job_x")
		return c.SendStatus(fiber.StatusAccepted)
	})
	req := httptest.NewRequest(http.MethodPost, "/web-tool/api/playground/check", nil)
	if _, err := app.Test(req, -1); err != nil {
		t.Fatalf("request: %v", err)
	}
	want := "/web-tool/api/index/check/jobs/job_x"
	if poll != want || results != want+"/results" || csv != want+"/results?format=csv" {
		t.Fatalf("playground job URLs = %q / %q / %q, want %q family", poll, results, csv, want)
	}
}

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer closeTestResource(t, resp.Body)
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			b.Write(buf[:n])
		}
		if err != nil {
			break
		}
	}
	return b.String()
}
