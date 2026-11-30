# 2026-11-30 三项缺口闭环：时间清理 / 审计归档 / 调用导出

## 目标与结论

按用户全权授权，闭环上一轮识别的三项缺口。全部实现、测试、真机验收完成，远端合并后 CI 全绿。

## 1. 日志按时间清理活动文件

- `core/logger.go`：新增 `pruneActiveLocked` / `PruneActiveExpired`，按记录时间重写 `logs.txt`，无法解析时间戳的行原样保留；写入前先关闭句柄，失败保留原文件。启动时、每次轮转后、每 12 小时自动执行。
- `platform/log_prune.go`：新增共享 JSONL 时间重写助手；`audit.log` 与 `api_calls.log` 各自实现 `PruneActiveExpired`，同样在启动与 12 小时周期执行。
- `POST /api/logs/cleanup` 现在同时清理三类归档与三类活动文件，响应新增 `pruned_active_serve/audit/api_calls`；控制台清理 toast 显示两组计数。

## 2. 审计查询覆盖轮转归档

- `AuditLog.Query` 改为读取当前 `audit.log` 与 `audit.log.N`，按文件从新到旧合并，单次扫描上限 20 万行。历史审计现在可在控制台检索。

## 3. API 调用日志导出

- `GET /api/api-calls/export`：viewer+，复用检索筛选但不分页；`format=csv`（默认）返回带 Content-Disposition 的附件，表头固定为 `ts,method,path,status,took_ms,ip,key_prefix,actor,request_id`；`format=json` 返回数组；非法 format 返回 400。
- 控制台「请求明细」新增「导出 CSV」按钮，按当前筛选下载；导出操作写入审计轨迹，但不写回调用日志。

## 4. 文档与契约

- `docs/internal/openapi-admin.yaml` 补齐 `/api/api-calls`、导出、两个 DELETE 端点、`APICallEntry` schema、日志配置/清理响应新字段。
- `docs/API.md`、`docs/OPERATIONS.md` 更新清理口径与导出用法；OPERATIONS 新增「容量与 SLA 基线」：单引擎约 5 条/分钟、并发 P95 48.2s、加机器无效、`/health.storage=json` 立即 P1 告警、当前不支持多副本。

## 5. 验证

- 代码闸门：`go test ./...`、`go vet`、`go build`、`go test -race`（Docker，platform 267.5s）、`golangci-lint v2.13.2`（0 issues）、`node --check`、`git diff --check` 全部通过。日志在 `.tmp/close-*.log`。
- 新增单测：活动日志按时间清理并保留不可解析行、审计查询覆盖轮转文件、审计/API 调用活动文件过期行清理、导出 CSV/JSON/非法 format/viewer 权限、清理响应新字段。
- 真机 HTTP（`127.0.0.1:7000`）：配置返回 `api_call_retention_days=30`；CSV 附件表头正确；JSON 返回 136 条；非法 format 400；清理响应含全部 6 个计数字段；审计查询 total=243。
- 真机浏览器 Chrome 158 / Edge 158 各 7/7：导出按钮、下载文件名、CSV 表头、桌面/移动无溢出、清理 toast 含活动文件计数、无脚本错误。证据在 `.tmp/close-browser/`。
- 部署：`local-deploy.ps1` → `VERIFY_OK nav=8 js_markers=10 ...`、`DEPLOY_OK backup_stamp=20261130-141026`，服务 healthy。

## 6. 限制

- 活动文件按时间清理依赖行内时间戳；格式无法识别的行会被保留，避免误删。
- 清理与删除仍不可恢复，操作写入审计轨迹。
- 公网生产、多副本、异地备份与正式 SLA 承诺仍属部署方外部条件，不因代码合并自动满足。
