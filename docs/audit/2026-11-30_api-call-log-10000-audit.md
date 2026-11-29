# 2026-11-30 API 调用日志新增与 10000 次代码审计

## 目标与结论

新增结构化 **API 调用日志**（后端落盘/轮转/保留/脱敏 + JWT 查询端点 + 控制台视图），完成端到端全栈开发测试验收、Windows 本机真机部署测试验收，并执行 **10000 次独立代码审计（100 轮 × 100 项）**。

结论：全部本地验收项通过；10000/10000 项独立检查通过；本机实例已更新并保留数据，Chrome/Edge 桌面和移动视口无页面异常。远端 CI（PR #23，提交 `248b7c7`）的 `build` 与 `test-build-lint` 两个必需检查均通过。

## 一、新增功能

| 层 | 实现 | 证据 |
| --- | --- | --- |
| 中性契约 | `core/api_call_log.go`：`APICallEntry` / `APICallRecorder` / 可后期绑定的 `APICallRecorderRef`；中间件只记录方法、路径、状态、耗时、IP、调用方、请求 ID | `core/api_call_log_test.go` |
| 范围与脱敏 | 只记录 `/v1/*`、`/api/*`、`/mcp`；密钥仅保留公开前缀（`sk-w2a-` + 6 位），JWT/请求体/查询串不落盘 | `TestMaskedKeyPrefixNeverLeaksSecret`、`TestIsRecordedAPICallPath` |
| 持久化 | `<data_dir>/api_calls.log` JSONL；大小轮转 `.1..N`（默认 10MB × 5）；天数保留清理（复用服务日志保留配置） | `platform/api_call_log.go`、`TestAPICallLogAppendQueryRotationAndRetention` |
| 查询 | `GET /web-tool/api/api-calls`：JWT + Viewer 角色；method/path/status/key_prefix/since 服务端筛选，limit≤200，offset 分页；扫描上限 20 万行；错误参数 400 | `TestAPICallsEndpointAuthAndFilters` |
| 装配 | 中间件作为 `core.ExtraMiddleware` 最先注册，覆盖后续挂载的 platform 路由；记录器在 platform 创建后原子绑定；关闭时释放文件句柄 | `cmd/serve.go`、`platform/platform.go` |
| 控制台 | 新导航「API 调用日志」+ `#/api-calls` 路由；方法/路径/状态/前缀/起始时间筛选、分页、空态/错误态 | `web/admin/index.html`、`web/admin/assets/app.js` |

既有能力未回归：用量账本、审计轨迹、密钥配额、用户角色与黑名单仍按原契约工作。

## 二、端到端全栈开发测试验收

Go 1.26.11（官方 SHA-256 `71ae086f0137e665f855a811cc119152b6a783e0bbc1b906e709f46d80141eb0` 校验），`GOENV=off`、`GOMAXPROCS=2`、`-p=1`：

| 闸门 | 结果 |
| --- | --- |
| `go test -count=1 ./...` | 通过，全部 15 个包（含新增 core/platform 用例） |
| `go vet ./...` | 通过 |
| `go build .` | 通过 |
| `node --check web/admin/assets/app.js` | 通过 |
| `git diff --check` | 通过 |
| `go test -race -count=1 -p 1 ./...`（Docker `w2a-race:1.26.11`） | 通过，全部 15 个包无竞态（`.tmp/race-20261130.log`，platform 221.1s） |
| `golangci-lint v2.13.2 --concurrency=1 --config .golangci.yml ./...` | 通过，0 issues（`.tmp/lint-20261130.log`） |

新增单测覆盖：掩码与路径范围、记录器绑定、中间件真实请求记录与未绑定透传、JSONL 字段、筛选/分页、轮转后仍可查询新记录、过期归档清理、端点鉴权/信封/错误参数/未泄露密钥。

## 三、10000 次独立代码审计

口径沿用仓库先例「1000 次 = 10 轮 × 100 项」：本次 **10000 次 = 100 轮 × 100 项**。

- 执行器：`qa/api-calls-audit/run_10000.py`，从当前 HEAD 强制重编二进制（`w2a-apicall-audit.exe`，4.28 秒），每轮独立端口（`21000 + i*20`）与独立数据目录，逐轮杀掉遗留进程，结果不依赖先前结论。
- 套件：`qa/api-calls-audit/api_calls_100.py`，每轮 100 项，覆盖健康检查、控制台新页面/导航脚本、匿名鉴权、端点信封、调用记录增长、方法与状态与路径筛选、不存在前缀、无效/未来 since、limit/offset 边界、JSONL 字段、密钥仅保留公开前缀、审计与用量端点未回归。
- 结果：**100 轮全部 100/100，退出码 0，累计 10000/10000 通过，失败 0**。
- 证据：仓库长期留存副本在 `docs/audit/apicall-10000/`（`ten-thousand-summary.json`、`api_calls_100.py`、`run_10000.py`、`results-r001/r050/r100.json`、浏览器截图）；完整 100 轮逐轮 JSON/日志位于被 `.gitignore` 排除的临时工作区 `qa/api-calls-audit/`。
- 审计中未发现需修复的缺陷，因此没有产生新的错误日志条目。

## 四、Windows 真机部署测试验收

- 使用 `deploy/local-deploy.ps1` 更新 `C:\Users\YDSD\AppData\Local\web2api-local`：保留 `data/` 与凭据，备份旧 exe/web；`-VerifyOnly` 输出 `VERIFY_OK nav=8 js_markers=8 assets_version=BBBAB370 role=admin users=1 retention=30 api_calls_total=9`。
- 服务健康检查 `healthy`，监听 `127.0.0.1:7000`；`GET /web-tool/api/api-calls` 在本机实例返回 200 与完整信封。
- 真实浏览器：`qa/api-calls-audit/browser_check.py`，Chrome 158.0.8127.88 与 Edge 158.0.4370.45 均通过桌面 1440×900 与移动 390×844 视口；新页面标题/导航高亮/表格行/筛选控件可见，无页面脚本错误、无 4xx/5xx 静态资源。截图 `docs/audit/apicall-10000/api-calls-chrome-1440.png`、`api-calls-chrome-390.png`、`api-calls-edge-1440.png`、`api-calls-edge-390.png`。

## 五、边界与限制

- 本机仍只监听 `127.0.0.1:7000`，不宣称公网生产上线；正式域名当前由资讯雷达系统响应。
- 真机审计使用本地 HTTP/文件系统观测，不触发真实搜索引擎查询；引擎网络相关路径不在本轮 10000 项覆盖内。
- `-race` 在 Windows 本机缺少 C 编译器，改由缓存 Docker 工具链执行；远端 CI `test-build-lint`（含 race/lint）已对同 SHA 通过。
