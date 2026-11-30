package core

// API 调用日志（API call log）核心契约。
//
// 该层只定义与存储实现无关的中性记录和记录器接口：core 的 Fiber 中间件在
// 请求结束时把方法、路径、状态、耗时、来源 IP、调用者标识与请求 ID 交给
// platform 注入的记录器。记录内容刻意不含请求头原文、请求体、完整密钥或
// 查询串，避免把凭据或目标 URL 参数写入日志。

import (
	"strings"
	"sync/atomic"
	"time"

	"github.com/gofiber/fiber/v2"
)

// APICallEntry 是一条已完成的 API 调用记录。所有字段都是可安全落盘的标量。
type APICallEntry struct {
	TS        time.Time `json:"ts"`
	Method    string    `json:"method"`
	Path      string    `json:"path"`
	Status    int       `json:"status"`
	TookMS    int64     `json:"took_ms"`
	IP        string    `json:"ip"`
	KeyPrefix string    `json:"key_prefix,omitempty"`
	Actor     string    `json:"actor,omitempty"`
	RequestID string    `json:"request_id,omitempty"`
}

// APICallRecorder 由 platform 实现，core 只依赖这个窄接口。
type APICallRecorder interface {
	RecordAPICall(APICallEntry)
}

type apiCallRecorderSlot struct{ recorder APICallRecorder }

// APICallRecorderRef 是一个可后期绑定的记录器引用。装配顺序上 core 的
// 中间件必须先注册（覆盖所有路由），而 platform 实例要稍后才创建；通过
// 这个原子引用可以让早期中间件在运行时拿到真实记录器，且并发安全。
type APICallRecorderRef struct {
	slot atomic.Pointer[apiCallRecorderSlot]
}

// Set 绑定记录器；传 nil 解除绑定。
func (r *APICallRecorderRef) Set(recorder APICallRecorder) {
	if r == nil {
		return
	}
	if recorder == nil {
		r.slot.Store(nil)
		return
	}
	r.slot.Store(&apiCallRecorderSlot{recorder: recorder})
}

// Load 返回当前记录器，未绑定时为 nil。
func (r *APICallRecorderRef) Load() APICallRecorder {
	if r == nil {
		return nil
	}
	if slot := r.slot.Load(); slot != nil {
		return slot.recorder
	}
	return nil
}

// APICallLogMiddleware 记录所有 API 路径的完成情况。它不拦截、不改写响应，
// 记录器未绑定或非 API 路径时直接透传，写入失败由记录器自身降级处理。
func APICallLogMiddleware(ref *APICallRecorderRef) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if ref == nil || ref.Load() == nil || !isRecordedAPICallPath(c.Path()) {
			return c.Next()
		}
		started := time.Now()
		err := c.Next()
		took := time.Since(started)
		// Destructive log-management endpoints suppress their own record:
		// a clear would otherwise immediately be followed by its own entry,
		// and a delete would re-add the row just removed. Auditing still
		// records the operation through platform.auditFrom.
		if skip, ok := c.Locals("skip_api_call_log").(bool); ok && skip {
			return err
		}

		entry := APICallEntry{
			TS:        started,
			Method:    c.Method(),
			Path:      c.Path(),
			Status:    c.Response().StatusCode(),
			TookMS:    took.Milliseconds(),
			IP:        c.IP(),
			KeyPrefix: maskedKeyPrefix(c.Get("X-API-Key") + " " + c.Get(fiber.HeaderAuthorization)),
			Actor:     localString(c.Locals("platform_username")),
			RequestID: c.GetRespHeader("X-Request-ID"),
		}
		if recorder := ref.Load(); recorder != nil {
			recorder.RecordAPICall(entry)
		}
		return err
	}
}

// isRecordedAPICallPath 限定记录范围：公开 API、管理 API 与 MCP 入口。
// 官网、控制台静态资源、健康检查与指标端点不进入调用日志。
func isRecordedAPICallPath(path string) bool {
	p := strings.TrimSuffix(path, "/")
	for _, prefix := range []string{BasePath + "/v1/", BasePath + "/api/", BasePath + "/mcp"} {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

// maskedKeyPrefix 只保留公开前缀（与控制台展示口径一致：sk-w2a- + 6 位），
// 其余密钥材料永不进入调用日志；非本平台格式的凭据返回空串。
func maskedKeyPrefix(raw string) string {
	fields := strings.Fields(raw)
	for _, field := range fields {
		field = strings.TrimSpace(field)
		const keyPrefix = "sk-w2a-"
		if !strings.HasPrefix(field, keyPrefix) {
			continue
		}
		n := len(keyPrefix) + 6
		if len(field) < n {
			n = len(field)
		}
		return field[:n]
	}
	return ""
}

// localString 把 Fiber locals 中的用户名安全转成字符串。
func localString(v any) string {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}
