# Agent 面向文本审计与指令实证报告

## 1. 盘点与冗余清理

- 盘点 170 个 Markdown/YAML/规则文件，聚焦 14 个活跃 Agent 面向文档。
- `skills/web2api-search/SKILL.md` 是最高危资产：旧版描述 Google/Yandex/DuckDuckGo/Ecosia 与 `mega_search`/`any_search`/`batch_extract` 工具，且硬编码第三方域名；与当前四引擎、6 个 MCP 工具、`/web-tool` 固定前缀完全不符。已改写为真实工具与约束。
- 清理活跃文档中的 `radar.ydsdoa.cn` 演示域名，统一为 `{BASE}` 或本机 `http://127.0.0.1:7000`。
- `docs/internal/openapi-admin.yaml` 删除与公开规范重复的 726 行公共路径，只保留管理端点；`mcp` YAML 测试通过。
- 修正两处实际文档错误：`/{engine}/search` 在两份 OpenAPI 中误标“不计费”（实际每次成功调用 1 单元）；`docs/API.md` 关于 `/api/audit` 是否读轮转归档的自相矛盾句子。
- `docs/CONFIGURATION.md` 的 `trust_proxy_headers`/`trusted_proxies` “本仓库”列与 `config.yaml` 对齐；`docs/ENVIRONMENT.md` 的 `SetDefault` 数量从错误的 80 改为 85。
- 精简 `docs/CONTRIBUTING.md`、`docs/ADDING_AN_ENGINE.md` 中重复的 PR 前命令清单，改为指向 CI 与本地 E2E；`STATE.md` “当前执行”改为“历史验收”。

## 2. 可执行化

新增 `docs/audit/agent-contract-check.py` 并纳入 CI：
- 禁止活跃 Agent 文档出现过期引擎/工具/域名；
- 检查本地 Markdown 链接存在性；
- 校验 Skill 必须列出 6 个真实 MCP 工具且不得引用已废弃工具；
- 校验 `ENVIRONMENT.md` 的 `SetDefault` 数量与 `cmd/root.go` 一致（85）；
- 校验 `CONFIGURATION.md` 的 `trusted_proxies` 与 `config.yaml` 一致；
- 校验公开 OpenAPI 不固化运行时版本、并包含 limit/cap/engine 等关键契约；
- 禁止 QUICKSTART 的旧“用户名 + IP”锁定措辞，要求计费字段说明“仅成功单元计费”。

## 3. 实证设计

真实业务任务：在 `core` 包新增 `IndexJobSummary` 与 `SummarizeIndexJobResults`，按每个 URL×引擎单元统计 indexed/not_indexed/failed，并按引擎拆分，不修改输入。
三种指令方案各独立运行 3 次，使用 9 个从同一 HEAD 创建的隔离 worktree：
- FULL：实现前阅读 AGENT-README、ARCHITECTURE、CONTRIBUTING、SKILL、API 相关章节；
- DOMAIN：只阅读 API §2.1/§2.2b 与 ARCHITECTURE 收录判定流；
- MINIMAL：只读任务规格，不读文档。

客观评分：隐藏单元测试（功能 100%）、1000 行×4 引擎压力测试、gofmt、独立评审打分（正确性 50 / 测试 20 / 清晰度 20 / 范围 10）。
评审模型说明：Codex 评审后端在本环境连续报产品错误，改用允许的独立 subagent 路由（同模型族、独立上下文）执行评审；这不是不同基础模型，属于本实验的限制。

## 4. 实验数据

| 方案 | 隐藏测试 | 压力测试 | 评审分（3 次） | 平均 | 实现/测试 LOC（均值） |
| --- | --- | --- | --- | --- | --- |
| FULL | 3/3 PASS | 3/3 PASS | 97 / 92 / 97 | 95.3 | 56 / 127 |
| DOMAIN | 3/3 PASS | 3/3 PASS | 93 / 93 / 91 | 92.3 | 59 / 135 |
| MINIMAL | 3/3 PASS | 3/3 PASS | 93 / 96 / 95 | 94.7 | 56 / 101 |

结论：在任务规格本身足够明确时，完整文档没有带来可测量的质量优势；MINIMAL 平均仅低 0.7 分，但测试代码更少。DOMAIN 最低，说明“部分上下文”可能诱发额外解释与防御性代码。不得据此外推到模糊任务：对接口发现、鉴权边界、计费口径等未明示任务，文档仍有价值。

## 5. 有效规则与改进方案

被实证证明有价值且已自动化：
- “每个 URL×引擎是独立 union verdict” → 隐藏测试、评审正确率均稳定；
- “结果必须可判分、不得口头自报” → 三组均靠客观测试闭环；
- “CI 强约束 + 少量必要判断文档” → 冗余命令清单删除后不影响交付。

继续自动化而非堆提示词：
- 文档契约检查已进入 CI，未来任何新增过期域名/工具会直接失败；
- 将 OpenAPI 枚举与 Go 常量、版本号一致性生成化，避免双份维护；
- 对公开文档三处口径（计费/鉴权/bing 查询词）坚持单一来源 + 检查，不再靠“同步六个文件”的人工承诺。

## 6. 验证

- `node docs/audit/pace-checks/check.js`：44/44；
- `python docs/audit/agent-contract-check.py`：PASS；
- `go test -count=1 ./...`、`go vet ./...`、`go test -race ./...`、`go build .`、`node --check`：全绿；
- 远端 CI/Docker 在最终提交上均 success。

证据见 `docs/audit/agent-doc-experiment/`（隐藏测试、压力测试、逐次评分原始 JSON）。
