# 2026-11-30 第二轮 10000 次独立审计与反思

## 结论

从当前 `main`（提交 `ec6d673de7b38aaffd881942114279c9bf5e806d`）重新构建、重新推导检查项并执行 **100 轮 × 100 项 = 10000 次**独立审计：**10000/10000 通过，失败 0，未发现产品缺陷**。审计过程中发现并修正了两处测试脚本自身的问题（不是产品缺陷）。

## 方法与证据

- 被测二进制：本轮从 HEAD 全新构建（2026-11-30 14:47:01 +08:00，5.15 秒），SHA 记录于 `summary.json` 的 build 段。
- 独立性：每轮使用独立端口 `23000 + i*20`、独立数据目录，轮次间杀掉遗留进程；结果不依赖先前轮次。
- 检查项由当前源码重新推导，20 类 × 5 次 = 100 项/轮，覆盖：健康检查、控制台合并页与双视图脚本、匿名/错密/角色、密钥脱敏、拒绝的收录请求（不触发真实引擎网络）、用量与调用日志的 request_id 关联、调用日志筛选/分页/导出、清理配置与活动文件计数、审计端点。
- 证据：`docs/audit/audit10000-v2/summary.json`（100 轮全量汇总）、`suite.py` / `runner.py`（本轮脚本）、`results-r001/r050/r100.json` 与对应 `run-*.log`（代表性轮次）、`run-all.log`（100 轮输出）；完整 100 轮原始文件在被 gitignore 的临时工作区 `.tmp/audit10000-v2/`。

## 审计中发现并修正的问题（均在测试脚本）

1. 检查脚本的 `BASE` 误带 `/web-tool` 前缀，而路径又写 `/web-tool/health`，导致 404 与“server not ready”。冒烟轮暴露后立即修正。
2. Python 源码里 HTML 属性引号转义写错，导致语法解析失败。编译检查（py_compile）先行拦住。

反思：**测试代码本身也需要被验证**。本轮坚持“先冒烟 1 轮、再跑 100 轮”，并用 py_compile 前置检查，避免把 100 轮时间浪费在脚本错误上。审计结论必须区分“产品缺陷”和“测量工具缺陷”。

## 反思：10000 次通过能证明什么、不能证明什么

能证明：当前二进制在 100 个隔离实例上的 HTTP 契约、鉴权、脱敏、筛选、导出、清理与关联字段稳定；不存在偶发状态污染或轮次间串扰。

不能证明：
- 未触发真实搜索引擎网络与验证码路径，收录判定准确率不在覆盖内。
- 同一套检查模板重复 100 次，不等于输入空间的穷举；模糊测试/属性测试仍缺位。
- 审计脚本与被测代码同源同人编写，存在“共同盲区”风险；需要独立评审或异-language 交叉验证。

## 改进方案（按优先级，尚未实施）

### P1-1 抽取共享 rotating JSONL 组件

现状：`core/logger.go`、`platform/audit.go`、`platform/api_call_log.go` 各自实现大小轮转、按天保留、活动文件重写（grep `pruneLocked` 可见 4 处）。风险：修一处漏两处。改法：抽公共 `rotatingJSONLWriter`，提供 Append/Query/PruneArchives/PruneActive/Clear/DeleteBy；core 与 platform 分别注入时间戳解析策略；用现有单测 + 10000 次审计回归。

### P1-2 审计轨迹导出

现状：API 调用日志有 CSV/JSON 导出，审计轨迹没有（grep `audit/export` 为 0）。改法：新增 `GET /api/audit/export?format=csv|json&limit&offset`，viewer+，复用审计查询（已支持轮转归档），字段 ts/actor/ip/action/target/result/request_id，写入审计导出动作；控制台安全审计页加下载按钮。

### P2-1 调用日志筛选能力补全

现状：只有 `key_prefix` 模糊匹配，没有 `until` 上界与 `key_id` 精确过滤（grep 均无）。改法：`APICallQuery` 增 `Until`、`KeyID`，端点与导出同步；前端加“结束时间”与“密钥 ID”输入；保持 limit≤200 与 20 万行扫描上限。

### P2-2 条件删除与预览

现状：只能按 request_id 删除或全清。改法：`DELETE /api/api-calls?where=...` 支持 time/key/path/status 组合，先提供 `GET /api/api-calls/delete-preview` 返回命中数，再由 admin 二次确认；仍写审计，不引入回收站以免破坏“不可恢复”承诺。

### P2-3 日志容量可观测

现状：无 `log_bytes` / `log_files` 指标（grep 为 0），磁盘增长只能靠文件系统巡检。改法：在 `/metrics` 暴露三类日志的当前大小、归档数、最早/最晚记录时间；告警规则写入 `docs/OPERATIONS.md` 的容量章节。

### P3 审计工程化

把本轮审计脚本纳入仓库长期位置（当前长期证据已放 `docs/audit/audit10000-v2/`），增加 nightly CI job 跑 10 轮冒烟；完整 100 轮作为人工/定时外部任务。升级已弃用 Node 20 action。多副本需求出现时，将登录锁定与任务状态外部化。

## 边界

真机验收仍仅限本机 `127.0.0.1:7000`；公网生产、真实引擎网络与异地备份不在本轮审计范围。改进方案均未实施，需单独排期与回归。
