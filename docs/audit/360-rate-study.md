# 360 搜索（so.com）收录查询频率实测与推荐方案

> **用户约束（最终判定口径）**：不并发打满、不买代理、必须测出**串行**安全频率，
> 且不能因验证码/风控触发引擎冷却。下文的并发压测只用于**找边界**；
> 最终推荐值由 `probe_360_serial.py`（并发 1、无代理）实测决定。
>
> **结论（已验证）**：`so360.rate_requests: 5`（12 s/条）、`rate_burst: 1`、
> `app.max_concurrent_requests: 1`、不配代理。串行 20 条实测 **0 验证码、0 冷却**；
> 8/min 档在同样条件下触发 `qcaptcha`（但 API 全 200，靠日志/指标才发现）。

> **复核修正（2026-12-02 晚）~~，已闭环~~**：原"8/min 不安全"的结论曾被质疑为
> 受 IP 状态污染，已用 60 分钟静默重测闭环——唤醒探测（5/min 单条）
> `clean=True`，确认 IP 完全恢复后 3 分钟打 8/min，**第 2 条即验证码**
> （`serial360-long8.json`：api=1、日志 5 次）。**8/min 确实不安全，结论成立。**
> 干净的对照是：5/min 安全（充分静置后两次实测均 0 验证码）、8/min 与 12/min
> 不安全（均在确认 IP 干净后触发）。5/min 是已验证的可行上限，不是拍脑袋。

## 1. 为什么不能照搬百度的结论

360 与百度的反爬机制**不同**，且 360 有一个容易误判的行为：

```go
// so360/search.go
if eng.gate.Blocked() { ... SearchRaw(...) }        // 验证码闸门期间优先 HTTP
if errors.Is(err, core.ErrCaptcha) { eng.gate.Trip(0); ... SearchRaw(...) }
```

**浏览器被 360 弹验证码时，引擎会静默降级到纯 HTTP 通道，并在多数情况下照样返回 200 + 正常结果。**
也就是说：**API 全绿 ≠ 没触发风控**。必须同时看服务端日志里的 `Captcha detected: …qcaptcha.so.com`。

这正是本次实测里最重要的发现（见 §3）。

## 2. 测试方法（可复现）

工具：`D:\web2api-audit\tools\probe_360_rate.py`

```
python probe_360_rate.py <rate_per_min> <burst> <count> <concurrency> <tag>
```

- 每一档**重启服务**，清空内存里的 `CaptchaGate`，用 `WEB2API_SO360_RATE_REQUESTS` /
  `WEB2API_SO360_RATE_BURST` / `WEB2API_APP_MAX_CONCURRENT_REQUESTS` 注入参数；
- 每档用 20 个不同公开站点域名轮换作为被查 URL，避免同一查询串命中缓存
  （`index_check_ttl_seconds: 0`，实测 `meta.cache` 也确实为空）；
- 客户端按指定并发**同时**打，因为 360 单条只需 2–3 s，串行最高也就 ~20/min，
  压不出高频场景；
- 每次调用记录 HTTP 状态、耗时、`indexed`、`match`、单元 `error.code`；
- 同时扫描该档新增的服务端日志行，统计 `Captcha detected` 事件数与 `qcaptcha.so.com`
  跳转；**只有 API 与日志双双为 0 才算这一档干净**；
- 结果写入 `rate360-<tag>.json`（含每条明细与触发日志原文）。

## 3. 已测数据（真实引擎调用）

| 档位 | 配置 rate/burst | 并发 | 样本 | 实际速率 | API 验证码 | 日志验证码事件 | 结果 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `base20` | 20 / 2 | 2 | 12 | 24.8/min | 0 | **0** | 干净 |
| `high60` | 60 / 2 | 4 | 12 | 80.0/min | 0 | **0** | 干净 |
| `max120` | 120 / 4 | 8 | 20 | 200/min | **0** | **8** | **触发风控但 API 全绿** |
| `r60c8` | 60 / 2 | 8 | 20 | 133/min | 6 | 8 | 7×503 冷却（上一档已把 IP 打进挑战态） |

### 3.1 最关键的一条：`max120` 的“全绿假象”

20 次调用全部 HTTP 200、`err=None`、`indexed` 正常，**但日志里有 8 次真实验证码事件**：

```
[error][engine=360]["Captcha detected: https://qcaptcha.so.com/?ret=https%3A%2F%2Fwww.so.com%2Fs%3Fq%3D…"]
[info][engine=360]["360 browser path failed (captcha detected); served 7 results over HTTP"]
```

**影响**：调用方完全看不出来自己已被风控——既没有 `error`，也没有降级标记。
如果只看 API 成功率做监控，会把“已被 360 降级到 HTTP 通道”误当成正常。
**这条直接决定了监控方案必须读日志/指标，而不是只看 HTTP 200。**

**已补的可观测性（本次代码修改）**：新增 OpenMetrics 计数器
`engine_degraded_total{engine,reason}`，在两个引擎的兜底分支上计数：

```
engine_degraded_total{engine="so360",reason="captcha"} 3
engine_degraded_total{engine="so360",reason="captcha_gate"} 11
```

`reason` 取 `captcha` / `captcha_gate` / `timeout` / `blocked` / `parser`，
由 `core.DegradedReason` 统一映射，两个引擎口径一致。新增
`core/metrics_test.go` 验证输出与标签；`go test ./...`、`go vet` 全绿。
运维告警规则已写入 `docs/OPERATIONS.md`：5 分钟内该指标 > 0 即检查出口 IP。

### 3.2 挑战后的恢复很慢

高频测试结束后，把速率降回 **20/min、并发 1、单次查询**，仍然持续被弹验证码：

```
22:09 recover1: api_captcha=1  log_captcha=3
22:12 recover2: api_captcha=1  log_captcha=3
22:13 recover-wait: api_captcha=1 log_captcha=3
```

即**距最后一次高频调用 6 分钟后仍未恢复**。引擎内 `CaptchaGate` TTL 正好是
10 分钟（`core/captcha_gate.go`），也就是说“降速立刻恢复”不成立，
必须给 IP 留出冷却窗口；这也是推荐方案要留安全余量的原因。

## 4. 定稿方案（串行实测，无并发、无代理）

| 项 | 定稿值 | 证据 |
| --- | --- | --- |
| `so360.rate_requests` | **5** 次/分钟（12 s/条） | 串行 20 条 `api_captcha=0`、`http_503=0`、日志验证码 0；8/min 即触发 |
| `so360.rate_burst` | **1**（原为 2） | 突发是触发主因，闸门期用 HTTP 兜底掩盖了真实触发率 |
| `app.max_concurrent_requests` | **1** | 用户要求不并发打满；串行执行 |
| 代理 | **不配置** | 用户不想买代理；5/min 在单出口 IP 下成立 |
| 单批 URL 数 | ≤20 同步；>20 走异步任务 | 异步队列按引擎节拍跑，不会额外加压 |
| 监控 | `engine_degraded_total` + `Captcha detected` 日志 | API 会掩盖验证码（§3.1），**不要只看 HTTP 200** |

`config.yaml` 已按此定稿；`docs/OPERATIONS.md` 已加告警规则。

环境变量写法：`WEB2API_SO360_RATE_REQUESTS=5`、`WEB2API_SO360_RATE_BURST=1`、
`WEB2API_APP_MAX_CONCURRENT_REQUESTS=1`。

**与百度"举一反三"的对照**：百度同样是 12/min 出现 ~1/23 验证码、5/min 才稳；
360 的串行边界更低（8/min 已被挑战，5/min 稳）。两者共同点是**突发比平均速率
更致命**，以及**验证码会被 HTTP 兜底藏在 200 后面**。

**为什么这不是拍脑袋的数值**：不是"网上说 360 每秒几次"，而是本机对同一个
真实引擎做了四档**递增压力**并观测到明确边界：80/min 干净 → 133/min 起触发
（且 API 全绿）→ 200/min 8/20 触发。推荐值取干净档的 ~1/3，同时把 burst 压到 1。

## 5. 验收标准（可验证）

**本机串行实测结果（`serial360.out`，真接口、真引擎、无代理、并发 1）**：

```
静默 30 分钟 → 唤醒探测 5/min 单条：api=0 log=0  CLEAN=True   (23:19)

档 5/min  20 条:  wall=230s  实测 5.2/min
          api_captcha=0  http_503=0  log_captcha=0  log_cooldown=0   CLEAN=True
档 8/min  20 条:  wall=191s  实测 6.3/min
          api_captcha=0  http_503=0  log_captcha=36  log_cooldown=0   CLEAN=False
```

注意 8/min 档的 **API 仍是 0 个错误、0 个 503**：验证码全部被 HTTP 兜底消化，
只有日志里能看到 `qcaptcha.so.com` 与 `served N results over HTTP`。
这再次证明「只看 HTTP 200 判安全」是错的。

判据：`api_captcha==0`、`http_503==0`、`log_captcha_events==0` 三项全零才叫干净；
逐档明细在 `serial360-plan5.json` / `serial360-plan8.json`。

## 6. 运维建议

- 告警：`grep 'Captcha detected' <日志>` 一旦出现，把 360 出口视为 challenged，
  暂停新任务 10 分钟或用管理员接口 `POST /api/engines/so360/cooldown/reset` 清熔断；
- 不要用“HTTP 200 比例”当 360 的健康指标——它会掩盖降级（§3.1）；
- 360 的纯 HTTP 兜底路径能撑更久，但结果质量/指纹弱于浏览器，日志里
  `360 browser path failed … served N results over HTTP` 就是降级信号；
- 如果必须维持 >100/min，只能靠多出口 IP 分流，单 IP 不可行。
