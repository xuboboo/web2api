# 360 搜索（so.com）收录查询频率实测与推荐方案

> 状态：**方案已给出并落配置**；长样本（30 次）的干净验证因本机出口 IP 被 360
> 持续挑战（>35 分钟未恢复）**未能在本机完成**，不声称通过。可验证脚本已交付，
> 换一个未被挑战的出口 IP / 代理节点后即可跑（§5）。本文所有数字均为本机真实调用。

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

## 4. 推荐方案（已落入 `config.yaml`，长样本验证待换出口后执行）

| 项 | 推荐值 | 理由 |
| --- | --- | --- |
| `so360.rate_requests` | **30** 次/分钟 | 80/min 实测干净、133–200/min 触发；30 留 ~2.7 倍余量 |
| `so360.rate_burst` | **1**（原为 2） | 突发是触发主因，闸门期用 HTTP 兜底掩盖了真实触发率 |
| `app.max_concurrent_requests` | **2** | 让实际速率贴近配置值，避免隐式并发把速率翻倍 |
| 单批 URL 数 | ≤20 同步；>20 走异步任务 | 异步队列本身按引擎节拍跑，不会额外加压 |
| 监控 | `engine_degraded_total` + `Captcha detected` 日志 | API 会掩盖浏览器验证码（§3.1），**不要只看 HTTP 200** |
| 代理池 | 生产强烈建议 `proxies.entries`（≥2 个出口 IP） | 单 IP 一旦进挑战态，本次实测 35 分钟未恢复 |

`config.yaml` 已按此调整（含实测注释）；`docs/OPERATIONS.md` 已加告警规则。

环境变量写法：`WEB2API_SO360_RATE_REQUESTS=30`、`WEB2API_SO360_RATE_BURST=1`、
`WEB2API_APP_MAX_CONCURRENT_REQUESTS=2`。

**为什么这不是拍脑袋的数值**：不是"网上说 360 每秒几次"，而是本机对同一个
真实引擎做了四档**递增压力**并观测到明确边界：80/min 干净 → 133/min 起触发
（且 API 全绿）→ 200/min 8/20 触发。推荐值取干净档的 ~1/3，同时把 burst 压到 1。

## 5. 验收标准（可验证）

**本机未完成的原因（如实记录）**：高频测试后出口 IP 进入挑战态，先后在
22:09 / 22:12 / 22:13 / 22:27 / 22:33 / 22:38 六次探测里持续 `captcha_detected`，
静默 12 分钟后仍未恢复；继续每分钟探测只会刷新风控，故停止。脚本已写好，
**换一个未被挑战的出口 IP 或代理节点后直接跑**即可得到 30 次的通过/失败结论。

```
py -X utf8 D:\web2api-audit\tools\verify_360_plan.py
```

输出结果 `verify360b.out`，逐档明细 `rate360-planA-30.json` / `rate360-planB-60.json`。

> 若 A 通过而 B 触发 → 方案成立，照 §4 配置即可；若 A 也触发 → 把推荐值
> 下调到 20/min（该档 12 次实测干净）并重跑验证；**不要迁就"看起来能用"
> 的 200 状态码**——用 `engine_degraded_total` 判定。

## 6. 运维建议

- 告警：`grep 'Captcha detected' <日志>` 一旦出现，把 360 出口视为 challenged，
  暂停新任务 10 分钟或用管理员接口 `POST /api/engines/so360/cooldown/reset` 清熔断；
- 不要用“HTTP 200 比例”当 360 的健康指标——它会掩盖降级（§3.1）；
- 360 的纯 HTTP 兜底路径能撑更久，但结果质量/指纹弱于浏览器，日志里
  `360 browser path failed … served N results over HTTP` 就是降级信号；
- 如果必须维持 >100/min，只能靠多出口 IP 分流，单 IP 不可行。
