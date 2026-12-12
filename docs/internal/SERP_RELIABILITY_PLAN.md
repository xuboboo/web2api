# Web2API 搜索结果页可靠性改进计划

基线为 2026-12-10 的 `8caeed4`。首批工作是修复 Bing 把解析失败当成查询成功的问题，并校正 raw 模式文档。随后利用离线回放发现页面改版，再根据实测决定百度 raw 查询策略和上游 `Retry-After` 的接入范围。

## 现有约束

- **收录以目标 URL 证据为准。** `EvaluateIndexSERP` 负责 URL 归一化与候选核验，标题和结构相似度可用于寻找候选，最终仍须有目标地址证据。百度继续覆盖 MIP 跳转。Bing 已有三种 URL 查询形式和独立的 8 秒标题验证预算。 [收录判定](../../core/index_check.go) · [Bing 查询策略](../../bing/index_check.go) · [百度查询策略](../../baidu/index_check.go)
- **同步与异步分别验收。** 同步 REST 和 API Key MCP 按成功引擎单元结算，`parser_failure` 属失败单元。异步任务在 `202` 时按去重后 URL × 引擎数计费，后续失败或取消不退款。任务内部自动重试和控制台提交失败 URL 重试也各有规则。首批保持这些规则，回归逐项核账。 [公开 API](../API.md) · [任务计费](../../platform/job_submit.go) · [任务重试](../../core/index_job_manager.go) · [控制台失败重试](../../core/index_job_api.go)
- **以仓库配置为本轮起点。** 百度、Bing、搜狗、360 的限速分别为 5、6、1、5 次/分钟，burst 均为 1。异步采用独立节奏，例如 Bing 30–66 秒，百度每轮 1–2 条且轮间 60–150 秒。历史审计用过更快档位，试运行以隔离实例实际加载的配置为准。保留 Go、Rod、goquery 和 Go 的部署链路。 [默认配置](../../config.yaml) · [Bing 历史验证](../audit/bing-rate-study.md)

## P0 · Bing 判定修复与文档校正

### P0.1 修复从结果容器到收录结论的传递

在 `bing/search.go` 和 `bing/parse_html.go` 先做最小修复。保留 Rod 的查询提交、DOM 等待和分页逻辑，复用现有 `assembleBingRow` 与页面分类。优先统一两个入口对同类页面的判定，是否合并 DOM 提取留给配对回放数据决定。

| 页面或请求状态 | 预期行为 |
|---|---|
| 明确无结果标记 | 返回成功空结果。收录入口完成所需查询且无 URL 证据后，可给出 `indexed: false` |
| 已识别的自然结果容器全部提取失败 | 返回 `core.ErrParser`，公开单元为 `parser_failure`，不得生成收录结论 |
| 自然结果容器提取失败且仍能解析广告 | 自然结果的解析失败仍须可见。已识别的纯广告页面作为独立样本验证，广告可按普通搜索契约返回，且不得成为收录证据 |
| 无可信结果或无结果标记，且 DOM 等待到期 | 维持 `search_timeout`。真正的上下文取消按现有取消路径返回 |
| 验证页或上游拦截 | 保持对应错误与冷却行为，验证码信号优先于空结果判断 |
| 前页已有结果，后页解析失败 | 普通搜索保留当前部分结果行为。收录专用路径对照现有 `CheckIndexed` 和变体缓存验证。已拿到目标 URL 可确认为命中，无法确认且缺页时须保留错误，不能缓存为一次完整搜索 |
| 多种查询形式中有一路失败，其余查询未命中 | 沿用现有可恢复错误策略与查询预算。已有精确命中可确认收录，缺失证据的负向结论须保留错误 |

先在 `bing/parse_html_test.go` 与 `bing/index_check_test.go` 加可复现的回归，覆盖正常中英文、明确空页、验证页、缺有效标题链接、自然结果容器损坏但广告仍有效、不可用的后续页、早停命中。用本地 HTML 或回环 HTTP 测试双路径，对比 URL、自然与广告排名、标题和功能区域。浏览器路径的回归沿用现有集成入口，验证查询已切换后再取结果，避免读到上一条查询的页面。 [Bing 浏览器入口](../../bing/search.go) · [离线解析](../../bing/parse_html.go) · [变体测试](../../bing/index_check_test.go)

**合并条件**：所有确定性样本通过。REST 同步、Playground、MCP 的同一失败单元均带 `parser_failure`，混合引擎响应保留成功单元，只有同步成功计费单元被扣费。控制台按引擎显示错误，明确无命中的成功单元仍显示「本次未命中」。用假引擎覆盖 `async=1` 和 21 个不同 URL 自然入队，检查结果分页、CSV、任务计数与幂等账务。分别断言全引擎失败的行与部分成功的行，避免把行级计数当作单元判定。异步失败单元在结果中可见，现有提交计费不变，结构性解析失败不进入自动重试循环。验证失败变体不进成功变体缓存，修复不增加 Bing 查询预算。 [同步与 MCP 计费测试](../../platform/security_test.go) · [任务幂等和恢复测试](../../platform/job_submit_test.go) · [控制台渲染](../../web/admin/assets/app.js)

### P0.2 对齐 raw 模式说明

更新中英文 README、`config.yaml` 注释、`docs/API.md` 的错误示例及 Agent 文档。当前百度、搜狗、360 可走 raw 收录链路，Bing 未注册 raw 通道。说明百度 raw 当前直接使用 URL 查询，生产默认走浏览器模式。同步失败单元的结算和异步 `202` 提交计费都按实际行为描述。用 `TestRawEngineCheckIndexedShapes` 锁定原状，再核对显式选择 Bing 的 raw API 返回。此批只改能力说明及其回归。 [raw 实现](../../cmd/serve.go) · [装配测试](../../cmd/wiring_test.go) · [中文 README](../../README.zh-CN.md) · [Agent 文档](../AGENT-README.md)

## P1 · 离线回放和改版诊断

1. **建立最小可复用样本集。** 先用 `bing/testdata` 及现有百度、搜狗、360 基准 HTML。补齐 Bing class 改名、结果列表外再包一层、同标题同链接的广告与自然卡片、同标题不同链接、空页和验证页。每份样本记录引擎、预期页面状态、预期自然结果 URL 和广告标记。线上采样如有必要，只保留脱敏后能复现的 DOM 片段。
2. **复用现有 Go 解析入口做回放。** 同时记录可识别容器数、有效自然结果数和候选结构。只有选择器失效或容器有而产出为零时，才在限定结果根节点内输出候选。先用标签、稳定属性、父容器与链接结构排查，将广告、推荐、验证页和无法确认类型的卡片排除在自然结果候选之外。候选仅用于定位改版，经样本确认后通过正常代码评审更新选择器。
3. **先复用现有观测手段。** `engine_calls_total` 分成功与失败，`engine_degraded_total` 衡量走 HTTP 降级的请求，二者都不能直接当作改版次数。若现有请求日志无法定位原因，再增加有限枚举的解析结果统计，按引擎、入口和结果类型统计。聚合指标不带 URL、查询词和请求 ID。 [已有计数](../../core/metrics.go) · [调用日志](../../core/api_call_log.go)

**验收**：改名与包装变化样本能定位正确候选区域。广告和自然结果候选打平时诊断明确显示有歧义，且当前线上输出不因诊断阶段变化。四引擎旧样本的搜索结果与收录证据一致。先做 Bing，另外三个引擎只有发现同类缺口时再补适配。Scrapling 的离线实验出现过广告与自然卡片并列最高分，故不启用自动回写基准或自动生成收录结果。 [Scrapling 节点定位](https://github.com/D4Vinci/Scrapling/blob/d36a41dcd85902b546d896a5497804ee33f1ff8f/scrapling/parser.py#L545-L593)

现有回放工具读取本地 HTML，逐文件输出 JSON。`unverified_regions` 供人工检查，`ambiguous` 表示同时存在多个未验证候选。 [回放工具](../../tools/serp-replay/main.go)

```powershell
go run ./tools/serp-replay -engine bing bing/testdata/search_results.html tools/serp-replay/testdata/bing-layout-change.html
```

## P2 · 百度 raw 收录对照实验

先测查询词，再决定是否改代码。浏览器路径已默认探测标题，`core/title_fetch.go` 已有两次尝试和 30 秒失败缓存。仓库历史专项复核涵盖华军 `10049204.htm`，这条记录用作历史回归锚点，实时状态需重新核验。raw 路径当前直接按 URL 搜，值得单独比较。 [标题探测](../../core/title_fetch.go) · [历史专项复核](../audit/2026-12-04_10049204-accuracy-verification.md)

1. 用已复核的华军文章及至少一个其他受控站点组成样本。建议第一轮 30 个已获得公开引擎 URL 证据的正例，另加 15 个受控负例或干扰样本，覆盖同标题不同 URL、URL 短语搜不到、标题不可取、跳转地址和确认证据不足。把实验时点不能复核的 URL 标为未知，单独报数。
2. 配对比较 **当前 raw URL 词**、**raw 标题词** 和 **现有浏览器基线**。同一批样本使用同一出口和已加载限速，记录目标页抓取次数、SERP 请求数、URL 核验结果、标题失败、P50/P95、429、验证码及冷却。离线采用固定响应做确定性判定测试，低频实测只用于确认上游差异。
3. 初定推进门槛为至少恢复 3 个有 URL 证据的正例、零丢失基线命中、零新增假阳性。每个单元最多计划一次 SERP 查询，标题抓取沿用现有次数上限，延迟须符合发布预算。达到门槛再评审是否为百度 raw 接入现有 `FetchPageTitle` 与 `RecordIndexProbeTitle`。接线时核对 `IndexUsesTitleProbe`、重定向核验和现有缓存语义。标题失败与 URL 查询未命中的组合单独观测，若要改变这类单元的错误契约和结算口径，另外提交变更说明。

2026-12-10 先导结果如下。计时包含搜索与 URL 核验，raw 标题词的预取标题耗时未计入这一列，浏览器使用同一轮已缓存标题。

| 华军文章 | raw URL 词 | raw 标题词 | 浏览器 |
|---|---|---|---|
| `10049204.htm` | 精确命中 · 861 ms | 精确命中 · 1,359 ms | 精确命中 · 5,899 ms |
| `10048979.html` | 未命中 · 1,309 ms | 未命中 · 1,349 ms | 未命中 · 3,851 ms |
| `10048980.html` | 未命中 · 1,264 ms | 未命中 · 1,648 ms | 未命中 · 3,988 ms |

后两条的真实收录状态记为未知。原始 URL 查询各返回零条自然结果，标题查询各返回八条，但没有提供目标 URL 证据。先导未检出收录收益，生产 raw 继续使用 URL 词。完整对照仍需可复核的正例和独立负例。复跑可设置 `WEB2API_INTEGRATION_TESTS=1` 和 `WEB2API_BAIDU_RAW_PILOT_URL` 后执行 `go test -tags=integration ./baidu -run '^TestBaiduRawIndexQueryPilot$' -v`。先导测试遇到验证码或上游限流会停止。 [先导测试](../../baidu/search_integration_test.go)

完整对照使用 `TestBaiduRawIndexStudy`。它逐 URL 串行跑三个策略，共用每分钟 5 次、burst 1 的搜索节奏。遇到百度验证码、限流或冷却后结束，保留已完成的观测。各组用生产的 `RunIndexCheckUnits` 判定目标 URL，包括百度 MIP 跳转验证。浏览器组使用生产浏览器解析路径，遇到挑战时不走纯 HTTP 回退。标题只抓取一组，单独计时并归入标题组的端到端用时。错误和拿不到标题的记录不视为未收录。 [配对测试](../../baidu/raw_study_integration_test.go)

样本清单是一个 JSON 数组，每项包含 `url`、`label`、`verified_at` 和 `source`。`positive` 和 `negative` 必须有独立核验的 RFC3339 日期与来源。历史候选可用 `unknown` 记录探索结果，统计准确率时排除。2026-11-25 的六条人工核验可用来挑选待复核 URL，同批另一条候选在约 30 分钟后翻转。 [历史核验证据](../audit/EVIDENCE.md)

在 PowerShell 将 `WEB2API_BAIDU_RAW_STUDY_MANIFEST` 指向实测样本文件后运行：

```powershell
$env:WEB2API_INTEGRATION_TESTS = '1'
go test -tags=integration ./baidu -run '^TestBaiduRawIndexStudy$' -v -count=1 -timeout 60m
```

报告在 `study_report=` 行输出 JSON。每六条样本轮换一次三种策略的六种排列，每个策略在每个位置出现两次，以减少请求顺序和会话预热造成的偏差。`planned_order` 记录每条样本的预计顺序。`serp_queries` 是实际进入引擎搜索入口的次数，`elapsed_ms` 不含限速等待和预取标题，`title_ms` 单列。标题组的标题不可用、浏览器组回退成 URL 词，以及提前终止时尚未运行的组均可在报告中区分。`summary` 统计成对正例恢复与丢失、新增假阳性、未知标签和不可比较的样本，并列出各组搜索及含标题探测成本的 P50/P95。

## P3 · 让 raw 429 的上游等待进入冷却

本阶段可在 P0 合并后独立验证。`ReadRawSearchBody` 当前把 HTTP 429 映射为 `ErrRateLimited`。在 raw 429 保留可选的上游等待元数据，并保持 `errors.Is(err, ErrRateLimited)` 兼容。使用 Go 标准库解析 HTTP-date，并支持整数秒。空值、非法值和过去时间走本地档位。冷却截止时间取当前有效截止、当前档位和可接受的上游等待中最晚的一项。建议先用 24 小时作为极端输入的影响上限，通过隔离测试验证并记录截断。客户端看到的 `Retry-After` 仍由 Web2API 的实际冷却截止时间生成。

用本地 HTTP 响应和可控时钟测试短和长的等待值、不同日期格式、错误包装、探测再次 429、并发更新不得缩短冷却、人工重置、冷却期间零新抓取、过期只放一次探测。纯 HTTP 模式与浏览器链路内部的 raw 调用均保留 429 和等待提示。收到 429 后，本次同引擎请求直接结束，交给冷却状态机。浏览器未暴露头部的响应沿用本地档位。异步多引擎任务显示所选引擎中最长的剩余冷却，同时按既有短周期重查。冷却状态属于当前服务进程，任务持久化用于恢复队列和结果。 [raw 响应读取](../../core/http_client.go) · [保护层](../../core/resilient.go) · [冷却状态机](../../core/engine_cooldown.go) · [批任务等待](../../core/index_job_manager.go)

## UA 与请求节奏的对照结论

| Scrapling 做法 | Web2API 现状与取舍 |
|---|---|
| 浏览器模式从驱动自带的浏览器清单读取 Chromium 版本 | Rod 已从实际运行的浏览器取版本，并更新 UA 和 Client Hints。继续以真实运行版本为依据，用已有 profile ID 追踪版本升级、浏览器路径和 raw 路径的差异。 |
| 请求绑定命名会话，抓取耗时在等待结束后开始计时 | 现有 Web2API 有会话范围配置及 profile 使用记录。分析时单列排队时间、实际抓取耗时和解析结果，避免把异步任务等待或前端轮询时间归因给浏览器配置。 |
| 上游限流时延长等待 | 采用明确的 `Retry-After` 与本地冷却合并。仓库已有按引擎审计过的速率和批任务节奏，暂不引入根据响应变快而自动提速的策略。 |

配置对照以本地响应回放和已有一致性测试为基线。线上观察按引擎和入口同时报告 429、验证码、降级次数、样本数与 P95，避免把单次通过当作配置改动的收益。 [Scrapling 版本读取](https://github.com/D4Vinci/Scrapling/blob/d36a41dcd85902b546d896a5497804ee33f1ff8f/scrapling/engines/toolbelt/fingerprints.py#L45-L96) · [Scrapling 请求计时](https://github.com/D4Vinci/Scrapling/blob/d36a41dcd85902b546d896a5497804ee33f1ff8f/scrapling/spiders/engine.py#L214-L245) · [Web2API 浏览器版本](../../core/browser.go) · [配置一致性测试](../../core/browser/profile_coherence_test.go)

## raw 网络与解析优化

- Scrapling 在统一 `Response` 中复用选择器，并将请求等待与实际抓取分开计时。Web2API 将百度、搜狗和 360 的 raw 页面分类与条目提取合并为一次 DOM 解析。调试日志的 `rate_wait_ms` 表示限速器等待，`engine_run_ms` 包含该次引擎执行中的网络、解析和回退。 [Scrapling Response](https://github.com/D4Vinci/Scrapling/blob/d36a41dcd85902b546d896a5497804ee33f1ff8f/scrapling/engines/toolbelt/custom.py#L28-L79) · [Web2API 引擎调用](../../core/resilient.go)
- raw SERP 响应解压后上限为 8 MiB，超过时返回现有的 `parser_failure`。清理未消费的响应最多再读 64 KiB，已知更大的响应和 429 响应直接关闭。用本地 gzip 响应验证了解压后的上限。仓库最大 SERP 样本约 173 KiB，新上限适用于 raw SERP。 [raw HTTP 实现](../../core/http_client.go) · [本地 HTTP 回归](../../core/http_client_test.go)
- 在同一台 Windows 主机上，对三个现有 HTML 样本各跑三次本地 Go 基准，取中位耗时。百度由 7.95 ms 降到 4.97 ms，搜狗由 0.554 ms 降到 0.387 ms，360 由 0.532 ms 降到 0.369 ms。单次分配字节分别下降约 48%、36%、30%。基准只含 DOM 解析与结果提取。
- Scrapling 的磁盘响应回放会保存请求和响应头、Cookie 等元数据。Web2API 继续使用本地、脱敏的 HTML 样本回放，保持线上搜索和收录各自的缓存策略。 [Scrapling 缓存](https://github.com/D4Vinci/Scrapling/blob/d36a41dcd85902b546d896a5497804ee33f1ff8f/scrapling/spiders/cache.py) · [离线回放工具](../../tools/serp-replay/main.go)
- 借鉴 Scrapling 在调度入口过滤重复请求的做法，Web2API 将同一 URL、同一 TLS 验证模式的并发标题探测合并为一次。等待者可各自取消，发起者取消时存活请求可重新探测。文章站返回 `429` 时停止本次探测，按 `Retry-After` 暂缓重查同一 URL，搜索引擎冷却仍由搜索引擎自身的响应决定。 [Scrapling 调度去重](https://github.com/D4Vinci/Scrapling/blob/d36a41dcd85902b546d896a5497804ee33f1ff8f/scrapling/spiders/scheduler.py#L41-L56) · [Web2API 标题探测](../../core/title_fetch.go)

## 执行顺序、发布门槛与回滚

| 批次 | 交付物 | 估计工作量 |
|---|---|---|
| 1 | Bing 回归、错误传播修复、账务验证和 raw 文档校正 | 2–3 人日 |
| 2 | Bing 先行的离线回放与改版诊断 | 2–3 人日 |
| 3 | 百度 raw 配对结果及实施决策 | 1–2 人日开发和分析，真实低频采样等待另计 |
| 4 | raw 429 等待提示与冷却联动 | 1–2 人日，可与批次 2 或 3 独立推进 |

工时是估算。批次 1 可单独交付，批次 3 的生产策略变更需以对照数据为依据，批次 4 单独发布，便于判断任务等待时长的变化。

1. **提交前**跑 `go test ./bing ./baidu ./sogou ./so360 ./core ./platform ./cmd ./mcp` 和 `go test ./...`。冷却、请求缓存及任务等待有改动时，用仓库测试指南中的 `-race` 命令补跑。上一轮对照已通过四个引擎以及 `core`、`platform`、`cmd` 测试，本计划新增样本待实施时运行。 [测试指南](../TESTING.md)
2. **发布前**沿用隔离数据卷上的 `deploy/e2e.mjs` 与 `deploy/steady-check.mjs`，先用假引擎与本地样本走全入口，再按单引擎、单请求和已加载节奏做低频验证。检查同步 1 条和 20 条、异步 21 条、Playground、MCP、CSV、调用日志及额度差值。生产真实任务与账本不参与回归。
3. **准入标准**是确定性样本零解析失败误判、零新增假阳性、同步和异步账务零偏差。P0/P1 不增加上游查询次数。配对实测达到可比较样本量后，延迟 P95 的增长上限取「基线 P95 的 10%」与「1 秒」中的较大值，作为初始预算。稀有的 429、验证码、冷却事件同时报告次数和分母，小样本出现新增事件先暂停查因。
4. **回滚**按发布批次回退服务镜像或提交。线上出现账务偏差、成功证据丢失、无法解释的 `parser_failure` 增长或任务等待异常时停止扩大验证范围。发布不引入数据库迁移，回滚沿用原数据卷，随后查原任务 ID、账本、API 调用日志和引擎状态确认恢复。

## 本轮执行记录

- Bing 浏览器与离线解析通过正常混合、损坏自然卡片、纯广告、明确空页和验证码五类本地 HTML 对照。URL 查询表单回归也通过。浏览器回放发现 `href="#"` 会展开成当前页 URL，修复同时验证原属性和浏览器解析值。
- 全量 `go test ./...` 通过。`bing`、`core` 和离线回放工具的 `-race` 检查通过。新增装配测试验证 REST 和 Playground 的混合结果保留成功单元，REST 只扣成功的那个单元。
- 使用候选二进制和独立临时数据目录验证 `deploy/e2e.mjs`，非真实引擎模式 31/31 通过。覆盖冷却快速失败、管理、鉴权和 MCP 契约。真实批量节奏、完整百度对照及生产发布仍未验收。
- 补验 raw 429 进入异步任务后，45 分钟冷却能在任务状态中显示，其他引擎任务可继续执行，当前任务可取消或在到期后只补跑一次。真实 Chrome 在两个配置区域的本地回环测试中，HTTP `User-Agent` 与 `navigator.userAgent` 一致。 [异步测试](../../core/index_job_test.go) · [Chrome 一致性测试](../../core/browser/profile_coherence_test.go)
- 21 条 URL、两个模拟引擎的装配回归通过。末行同时保留收录命中与 `parser_failure`，分页和英文 CSV 均能读取，任务仍完成 21 行。提交时扣 42 单元，轮询、分页和导出后仍为 42。MCP 同步计费回归使用实际的字符串错误码，混合结果仅扣成功的单元。 [异步任务装配测试](../../cmd/wiring_test.go) · [MCP 计费测试](../../platform/security_test.go)

## 第二轮实施计划

| 顺序 | Web2API 改动 | 本地验收条件 |
|---|---|---|
| 1 | 用主框架 CDP 响应统一普通浏览器导航及 Bing 同标签导航的 403、429 识别，沿用 raw 的 `Retry-After` 解析与引擎冷却 | 主文档秒数和 HTTP 日期可延长冷却，iframe 429 不影响成功页面，Bing 同标签页正确返回错误 |
| 2 | 百度、搜狗、360 追踪浏览器文档变化，只在 DOM 确实变化时重新序列化与解析，保留现有空页、验证码、结果稳定时间和滚动逻辑 | 未变化的 DOM 不重复解析，卡片文本或链接补齐和页面跳转仍触发重新解析 |
| 3 | 将仍有效的冷却截止时间原子写入服务数据目录，在异步任务恢复前读取 | 429 与手动冷却跨重启生效，过期状态清除，手动恢复后再次启动可执行，损坏文件不妨碍启动 |
| 4 | 标题探测读到首个标题后结束读取，沿用字符集识别、响应大小上限、直连安全约束与缓存 | UTF-8 与 GBK、实体、缺失标题和异常响应可回归，读到标题后不依赖正文完成 |

第一批取自 Scrapling 显式传递响应元数据的设计，第二批参照它的页面条件等待。第三批参考调度器检查点，只持久化 Web2API 当前需要的冷却状态。第四批依据 Web2API 的标题探测路径独立裁剪解析工作。 [Scrapling 浏览器会话](https://github.com/D4Vinci/Scrapling#async-session-management-examples) · [Scrapling 检查点](https://github.com/D4Vinci/Scrapling/blob/main/scrapling/spiders/checkpoint.py)

逐批运行本地回归后执行 `go test ./...`，并以回环服务器验证真实 Chrome 行为。冷却与等待涉及并发的部分补做竞态测试。部署前使用隔离数据目录验证重启，生产延迟和上游限流频率需部署后的数据确认。各批可按提交或镜像回退，冷却状态文件独立于任务和账务数据。


### 第二轮验收记录

- 真实 Chrome 使用回环 HTTP 服务验证主文档 403、429，`Retry-After` 秒数和 HTTP 日期都能传递 45 分钟等待。主页面 200、iframe 429 时页面仍成功。Bing 的表单提交、同标签分页、同文档更新及本地结果样本一起回归。普通 Bing 搜索遇后页错误会保留之前的成功结果，收录查询需要完整证据才会判未收录。 [Chrome 导航测试](../../core/browser_test.go) · [Bing 测试](../../bing/search_integration_test.go)
- DOM 验证覆盖首次快照、连续无变化轮询、原节点的文本和链接更新，以及切换文档。无变化的轮询跳过 HTML 序列化、跨 CDP 传输和 Go 解析。上游脚本持续改动 DOM 时仍按原轮询节奏检查。 [页面轮询](../../core/page_helpers.go)
- 真实服务进程重启后，管理 API 显示相同冷却截止时间，搜索接口返回 `503 engine_cooldown` 和 `Retry-After`。管理端解除后再次重启，引擎状态为 `ok`。模拟上游 429 的收录任务跨重启继续等待，45 分钟到期后只有一次补跑。隔离数据目录上的端到端套件通过 31/31 项，批量冒烟限速仅对测试实例放宽。 [异步恢复回归](../../core/index_job_test.go)
- 本地 GBK 样本含 131,126 字节，标题在页面开头，读取 1,024 字节便返回标题。HTML 实体、脚本伪标签、缺失标题与截断文档均有回归。真实传输的节省取决于标题位置、字符集识别和网络缓冲。 [标题探测测试](../../core/title_fetch_test.go)
- 用候选二进制对四个公开上游各运行一次 CLI 搜索，限制返回一条自然结果。百度、360、Bing 成功返回结果，搜狗返回验证码并结束。单次抽测能验证真实网络连通和受限时的错误传播，生产 P95 与成功率需单独采样。
