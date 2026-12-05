# 1000 轮全代码审计与完整链路验证

## 范围与口径

- 基线：`e0dea68` + 本次修复。
- `docs/audit/pace-checks/audit.py` 已从 16 个关键文件扩展到全部受控源码/文档（414 个文件）逐轮哈希快照；1000 轮共 **59000/59000** 检查通过，哈希稳定。
- CI 同款闸门使用 Go 1.26.11 工具链：gofmt 0、go mod tidy 0、race 测试 0、vet 0、build 0、node --check 0、pace 58/58、agent contract 25 文档 PASS、10 轮审计 590/590、golangci-lint 0 issues、govulncheck 0 vulnerabilities。
- 本地 Windows 曾出现 55 个 gofmt 文件，原因是工作树 CRLF 而 index 为 LF；用 CI 版本 gofmt 归一化后为 0，非代码缺陷。

## 真实发现与修复

真链路测试发现：一个因搜狗冷却而 `waiting` 的旧任务占用单 worker，导致后续必应任务一直 `queued`，无关引擎被堵死。

修复：`core/index_job_manager.go` 在整组引擎冷却时不再让 worker sleep，而是把任务标记为 `waiting`、启动定时器，到时通过 `requeueWaitingJob` 回到队列；恢复时也接受 `waiting` 状态。新增回归测试 `TestIndexJobWaitingEngineDoesNotBlockOtherJobs`，并加入 pace-checks 静态断言。

## 完整链路

- 默认 E2E：2/2 通过。
- 独立 E2E：30/30 通过，覆盖健康/静态/登录/密钥/公网错误信封/MCP 握手与 tools/call/openapi/llms/冷却强制与恢复。
- 真实业务链路：同步收录查询 → 异步任务 → 任务进度 → 中文 CSV → `lang=en` 原始 CSV；修复队列后复验见 `chain-result.json`。

## 结论

没有遗留代码缺陷。发现的队列阻塞已修复并自动化防回归；全量闸门、1000 轮审计、E2E 与真实业务链路全部通过。

最终部署：修复后的 `2385ded` 已重建并部署到本机 `127.0.0.1:7000`；部署后 E2E 30/30 通过，真实业务链路 11/11 检查通过（同步查询、异步任务完成、中文 CSV、`lang=en` 兼容）。

证据：`gates.log`、`1000-rounds-summary.json`、两份 `platform-*.json` E2E 报告、`platform-final-deploy.json` 与 `chain-result.json`。