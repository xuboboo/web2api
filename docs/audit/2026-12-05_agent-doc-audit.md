# Agent 面向文本审计与指令实证报告（当前 HEAD 复核）

## 1. 盘点与冗余清理

- 当前盘点 **178 个 Markdown/YAML/规则文件**，活跃 Agent 面向文档从 14 个扩展到 **25 个**。
- 最高危资产仍是 `skills/web2api-search/SKILL.md`：旧版描述 Google/Yandex/DuckDuckGo/Ecosia 与不存在的工具。已改写为真实 6 个 MCP 工具与四引擎。
- 本轮新发现并清理：`config.yaml`、`deploy/README.md`、`tools/README-baidu-batch.md`、`examples/README.md`、`STATE.md` 中残留的第三方演示域名或错误端口说明，统一为 `{BASE}` / `http://127.0.0.1:7000`。
- 历史审计证据（含过期 token 描述）保留原样，不作为可执行指令纳入契约检查。
- `docs/internal/openapi-admin.yaml` 已删除与公开规范重复的 726 行公共路径；只保留管理端点。
- 修正过的实际文档错误：`/{engine}/search` 计费口径、`/api/audit` 轮转归档矛盾、`trust_proxy_headers`/`trusted_proxies` 漂移、`ENVIRONMENT.md` 的 `SetDefault` 数量。
- 新增 `docs/CONFIGURATION.md` 的 `index_jobs.pace.bing`（30–66 秒）与 CSV 中文导出说明；新增 `docs/audit/bing-rate-study.md`、`csv-chinese-export.md`、`sogou-rate-study.md`。
- 搜狗频率探测因当前出口 IP 被持续标记而未得出可信安全频率，**未修改搜狗配置**；这一判断已写入报告并转为证据，不是提示词承诺。

## 2. 可执行化

`docs/audit/agent-contract-check.py` 现覆盖 25 个活跃文档，并纳入 CI：
- 禁止过期域名/工具/演示端口；检查本地 Markdown 链接；
- 校验 Skill 必须列出 6 个真实 MCP 工具且不得引用已废弃工具/引擎；
- 校验 `ENVIRONMENT.md` 的 `SetDefault` 数量与 `cmd/root.go` 一致；
- 校验 `CONFIGURATION.md` 与 `config.yaml` 的代理配置一致；
- 校验公开 OpenAPI 不固化运行时版本，并包含 limit/cap/engine 契约；
- 校验必应 `rate_requests: 6` + `pace.bing 30–66`；
- 校验 CSV 默认中文表头/可读错误标签、`docs/API.md` 的 `lang=en` 兼容说明；
- 校验 9 次实验 evidence JSON 齐全且全部通过；
- 禁止 QUICKSTART 的旧锁定措辞，要求计费说明“仅成功单元计费”。

反复出现的问题已转成自动化检查而非提示词：
- 英文 CSV 字段 → Go 单测 + pace-checks 静态断言；
- 后台任务轮询 GET 误带 body / controller 误 abort → Go/前端回归断言；
- 过期域名和 Skill 死工具 → agent contract check；
- 节奏配置漂移 → pace-checks/check.js + audit.py。

## 3. 实证设计

真实业务任务：在 `core` 包新增 `IndexJobSummary` 与 `SummarizeIndexJobResults`，按每个 URL×引擎单元统计 indexed/not_indexed/failed，并按引擎拆分，不修改输入。
三种指令方案各独立运行 3 次，共 9 个从同一 HEAD 创建的隔离 worktree：
- FULL：实现前阅读 AGENT-README、ARCHITECTURE、CONTRIBUTING、SKILL、API 相关章节；
- DOMAIN：只阅读 API §2.1/§2.2b 与 ARCHITECTURE 收录判定流；
- MINIMAL：只读任务规格，不读文档。

客观评分：隐藏单元测试（功能 100%）、1000 行×4 引擎压力测试、gofmt、独立评审打分（正确性 50 / 测试 20 / 清晰度 20 / 范围 10）。所有运行不依赖 AI 自报。
评审模型限制：Codex 评审后端在本环境连续报产品错误，改用允许的独立 subagent 路由（同模型族、独立上下文）；不是不同基础模型，属于本实验限制。

## 4. 实验数据

| 方案 | 隐藏测试 | 压力测试 | 评审分（3 次） | 平均 | 实现/测试 LOC（均值） |
| --- | --- | --- | --- | --- | --- |
| FULL | 3/3 PASS | 3/3 PASS | 97 / 92 / 97 | 95.3 | 56 / 127 |
| DOMAIN | 3/3 PASS | 3/3 PASS | 93 / 93 / 91 | 92.3 | 59 / 135 |
| MINIMAL | 3/3 PASS | 3/3 PASS | 93 / 96 / 95 | 94.7 | 56 / 101 |

结论：任务规格明确时，完整文档没有可测量质量优势；MINIMAL 平均仅低 0.7 分且测试代码更少，DOMAIN 最低。不能外推到模糊任务：接口发现、鉴权边界、计费口径等仍需文档。

## 5. 有效规则与改进方案

已证明有效且自动化：
- “每个 URL×引擎是独立 union verdict” → 9/9 隐藏测试通过；
- “客观测试 + 独立评审，不接受口头自报” → 形成可复算证据；
- “CI 强约束 + 少量判断文档” → 删除重复命令清单不影响交付。

改进方案：
- 继续把文档口径生成化（OpenAPI 枚举/Go 常量、版本号、节奏参数、CSV 字段）而不是人工同步；
- 搜狗必须在干净出口 IP 上重做串行探测后再配置，不再用当前被标记 IP 的数据外推；
- 所有新增 Agent 文档先纳入 `agent-contract-check.py`，再允许进入 CI。

## 6. 验证

- `node docs/audit/pace-checks/check.js`：56/56；
- `python docs/audit/agent-contract-check.py`：AGENT_DOC_CONTRACT_OK files=25；
- `go test -count=1 ./...`、`go vet ./...`、`go test -race ./...`、`go build .`、`node --check`：全绿；
- `python docs/audit/pace-checks/audit.py 100`：5600/5600；
- 远端 CI/Docker 在最终提交上 success。

证据见 `docs/audit/agent-doc-experiment/`（隐藏测试、压力测试、逐次客观结果、评审评分）与本报告同目录的节奏/CSV/搜狗审计报告。