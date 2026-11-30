# 2026-11-30 日志删除与自动清理交付

## 目标与边界

按用户要求，日志支持**手动删除**与**自动清理**。本轮实现范围：

- API 调用日志：按 `request_id` 删除单条、清空全部（含轮转归档）。
- 服务日志/审计日志/API 调用日志的过期归档：统一由 `POST /api/logs/cleanup` 手动清理，并继续按 `app.log_retention_days` 启动时/轮转后/每 12 小时自动清理。
- **不删除计费用量账本**：usage 属于财务口径记录，保持只按 `usage_retention_days` 自动过期，不提供手动删除端点。

## 实现

| 层 | 变更 |
| --- | --- |
| 存储 `platform/api_call_log.go` | 新增 `Clear()`、`DeleteByRequestID()`、`rewriteAPICallFile()`、`countAPICallEntries()`；删除走临时文件 + 原子 rename，失败保留原文件；清空截断当前文件并移除全部数字轮转归档 |
| 端点 `platform/handlers_admin.go` | `DELETE /web-tool/api/api-calls`（admin）、`DELETE /web-tool/api/api-calls/:requestId`（admin）；viewer 403 |
| 清理 `platform/handlers_admin_new.go` | `POST /api/logs/cleanup` 纳入 `api_calls.log.N`，响应新增 `removed_api_calls`；`GET /api/logs/config` 新增 `api_call_retention_days` |
| 审计 `platform/handlers_admin_s4.go` | 新增 `api_call_log.clear` / `api_call_log.delete` 动作，所有删除均留痕 |
| 自观测 `core/api_call_log.go` | `skip_api_call_log` local：调用日志的查询与两个删除端点不写回自身，避免清空后立刻出现新行 |
| 控制台 `web/admin/assets/app.js` | API 调用日志页新增管理员「清空日志」按钮与每行「删除」按钮，二次确认 + 结果 toast；系统日志页清理提示与配置列表纳入 API 调用日志 |
| 文档 | `docs/API.md` §6.13、角色矩阵、端点总表；`docs/CONFIGURATION.md`；`config.yaml` 注释 |

## 验证

### 代码闸门

| 命令 | 结果 |
| --- | --- |
| `go test -count=1 ./...` | 全包通过（`.tmp/log-delete-test2.log`） |
| `go vet ./...` / `go build .` | exit 0 |
| `go test -race -count=1 -p 1 ./...`（Docker） | 全包通过，platform 325.1s（`.tmp/log-delete-race2.log`） |
| `golangci-lint v2.13.2` | 0 issues（`.tmp/log-delete-lint3.log`） |
| `node --check web/admin/assets/app.js` / `git diff --check` | exit 0 |

新增单测：存储层清空/按 ID 删除/清空后继续写入；端点鉴权（viewer 403 / admin 200）、幂等删除、超长 ID 400、清空后查询为 0、审计动作存在；core 层 `skip_api_call_log` 生效；日志配置与清理响应新增字段。

### 真机 HTTP（已部署实例 127.0.0.1:7000）

实测输出（`.tmp/log-delete-live-check.py`）：

- `GET /api/logs/config` → `api_call_retention_days=30`
- `POST /api/logs/cleanup` → `{"ok":true,"removed_serve":0,"removed_audit":0,"removed_api_calls":0}`
- `DELETE /api/api-calls/<真实 request_id>` → `{"ok":true,"removed":1}`
- 同 ID 再删 → `{"ok":true,"removed":0}`（幂等）
- `GET /api/audit` → 审计轨迹含 `api_call_log.delete`

部署：`local-deploy.ps1` 输出 `VERIFY_OK ... api_calls_total=108` 与 `DEPLOY_OK backup_stamp=20261130-104144`；随后为消除自观测又构建并热替换最终二进制（备份 `web2api.pre-logdelete-20261130-105900.exe`），服务 `healthy`。

### 真机浏览器（Chrome 158 / Edge 158）

脚本 `.tmp/log-delete-browser.py`，每引擎 6 项：清空按钮可见、每行删除按钮可见、单条删除生效（按 request_id 消失判定）、清空后空态、移动 390 无横向溢出、无脚本错误。

- Chrome：6/6（`.tmp/log-delete-browser/result-chrome.json`）
- Edge：6/6（`.tmp/log-delete-browser/result-edge.json`）

首轮 Chrome 曾出现 5/6，原因是判据用“行数减少”，而 50 行分页上限与页面自身其他请求会让行数反弹；改为按 request_id 消失判定后重跑全通过。截图在 `.tmp/log-delete-browser/`。

## 限制

- 清理只删除轮转归档，保留当前活动文件；清空端点才会截断活动文件。
- 删除不可恢复；操作写入审计轨迹，但不写回 API 调用日志本身。
- 本轮真机验收仅在本机 `127.0.0.1:7000`，不涉及公网生产。
