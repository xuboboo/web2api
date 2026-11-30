package core

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestAPICallLogMiddlewareHonorsSkipLocal(t *testing.T) {
	rec := &fakeAPICallRecorder{}
	ref := &APICallRecorderRef{}
	ref.Set(rec)

	app := fiber.New()
	app.Use(APICallLogMiddleware(ref))
	app.Use(RequestContextMiddleware())
	app.Delete(BasePath+"/api/api-calls", func(c *fiber.Ctx) error {
		c.Locals("skip_api_call_log", true)
		return c.SendStatus(http.StatusOK)
	})
	app.Get(BasePath+"/api/me", func(c *fiber.Ctx) error { return c.SendStatus(http.StatusOK) })

	for _, path := range []string{BasePath + "/api/api-calls", BasePath + "/api/me"} {
		method := http.MethodGet
		if path == BasePath+"/api/api-calls" {
			method = http.MethodDelete
		}
		resp, err := app.Test(httptest.NewRequest(method, path, nil), -1)
		if err != nil {
			t.Fatalf("request %s: %v", path, err)
		}
		_ = resp.Body.Close()
	}
	entries := rec.snapshot()
	if len(entries) != 1 || entries[0].Path != BasePath+"/api/me" {
		t.Fatalf("skip local not honored: %+v", entries)
	}
}
