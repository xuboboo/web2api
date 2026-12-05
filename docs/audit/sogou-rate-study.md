# 搜狗（Sogou）低频串行安全频率实测

## 方法与判据

沿用 360/百度已验证的串行探针：独立服务实例、单请求单 URL、无并发、无代理；每次调用记录 HTTP 状态、单元 error、cache、冷却信息；同时扫描服务端日志 `Captcha detected`/`antispider`/`cooldown`，并检查 `engine_degraded_total`。只有 API、日志、指标三类信号全为 0 才判干净。

真 URL：使用公开站点真实首页（qq/baidu/sohu/163/sina/jd/taobao/zhihu/bilibili/weibo 等），`index_check_ttl_seconds=0`，不带查询参数，保证每次真实打引擎。

## 探测过程中的自我审查

1. 初版探针在 metrics URL 上会形成 `/web-tool/web-tool/metrics` 双前缀，且服务器停止后才取指标；已修正为停止前取 `/web-tool/metrics`。
2. 初版给 URL 加了 `?w2a-sogou=...` 查询参数；搜狗对 URL 型查询更敏感，且缓存已关闭，已改为纯真实 URL。
3. 第一轮 5/min（16:25）在上次冷却到期后仅静默 5 分钟，首条即 `captcha_detected` 并再次进入 10 分钟冷却，说明 IP 仍处挑战态；5/min 不能照搬 360，必须延长静默并测试更低频率。
4. 60 分钟静默后单条唤醒干净；但 14 秒后开始 2/min 探针，首条与唤醒用了同一个 `www.qq.com` 查询，再次触发验证码。已给探针增加 URL 起始偏移，后续唤醒后静默 2 分钟并从不同 URL 开始。

## 数据（持续更新）

| 档位 | 配置 | 单元 | 有效速率 | API captcha | 冷却 | 日志 captcha | 结论 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| s5-1 | 5/min burst1 | 1 | 32.8/min（首条） | 1 | 1 | 3 | 不干净，IP 挑战态 |
| wake-s1 | 单条唤醒 | 1 | — | 0 | 0 | 0 | 干净，60 分钟静默后恢复 |
| s2-1 | 2/min burst1 | 1 | 37.6/min（首条） | 1 | 1 | 3 | 不干净；与唤醒探测重复同一 URL，14 秒内同查询触发 |
| s2-2 | 2/min burst1 | 1 | 37.4/min（首条） | 1 | 1 | 3 | 不干净；换 URL 且静默 2 分钟后仍触发 |
| wake-s4 | 单条唤醒（60 分钟静默后） | 1 | — | 1 | 1 | 3 | 不干净；当前出口 IP 已被持续标记 |
| s03-1 | 3 分钟/条 | 1 | 29.9/min（首条） | 1 | 1 | 3 | 不干净；唤醒已失败，数据无效 |

后续数据见 `qa/sogou-rate/sogou-*.json`，最终结论将同步到 `config.yaml`、批量任务 pace 与在线调试前端。
## 出口 IP 状态结论

连续两轮 60 分钟静默后，唤醒单条仍返回 `captcha_detected` + `engine_cooldown`，日志有 3 条 captcha 行。当前出口 IP 已被搜狗持续标记，继续在同一 IP 上做低频探测无法得到可信安全频率。需要更换干净出口 IP/代理，或等待更长时间后重测；在此之前不应修改搜狗配置。

## 更换出口 IP 后复核

| 档位 | 配置 | 单元 | 间隔 | 结果 |
| --- | --- | --- | --- | --- |
| wake-newip | 单条唤醒 | 1 | — | 干净（无 captcha/冷却） |
| s5-newip | 5/min（12 秒/条） | 1 | 12s | 首条干净；用户要求降速后停止 |
| s1-rand-1 | 1–2.5 分钟随机 | 2 | 91s | 第 2 条 captcha_detected + cooldown |

结论：即使更换出口 IP，搜狗对短时间内第二次请求仍极敏感；1–2.5 分钟随机间隔也不够。需要 60 分钟静默后重新唤醒，并测试更长间隔。

## 2–5 分钟慢速复核（再次换 IP）

| 档位 | 单元 | 间隔 | 结果 |
| --- | --- | --- | --- |
| wake-newip3 | 1 | — | 干净 |
| s2-5-r1 | 1 | 150s | captcha_detected + cooldown |

结论：2–5 分钟随机间隔仍不安全。改用 60 分钟静默 + 10–15 分钟随机间隔做最终候选验证；在此之前不改配置。

## 联网调研与最终方案

- 当前出口 `18.182.34.7` 反查为 `ec2-18-182-34-7.ap-northeast-1.compute.amazonaws.com`，是 AWS 东京数据中心 IP（[PTR 记录](https://ptrdb.com/18.182.34.0/24)）。调研一致建议搜狗避免数据中心/VPN IP，优先住宅或低风控 IP（[ErrLookup](https://errors.standardbeagle.com/jackwener/OpenCLI/sogou-weixin-blocked-this-search-request)）。
- 搜狗的 `antispider` 由同 IP/Cookie 的连续搜索、自动化会话、数据中心 IP 触发；触发后应停止并冷却，重试无意义（[ErrLookup](https://errors.standardbeagle.com/jackwener/OpenCLI/sogou-weixin-blocked-this-search-request)、[实战记录](https://blog.csdn.net/Ezrealer/article/details/106638037)）。
- 有效缓解：新建/预热 Cookie 会话、逐级 Referer、降低频率、触发即停；Cookie 中 `SNUID`/`SUV`/`ABTEST`/`SUID` 需由首页真实建立（[Taosheng777 记录](https://github.com/Taosheng777/taosheng-skills/commit/31fcc819ff15a34183b8d8720c06d85c36897e4d)）。
- 已落地：`sogou.rate_requests=1`、`rate_burst=1`、`cookie_rotate_every=1`、`homepage_warm_on_rotate=true`；`index_jobs.pace.sogou=120–300`；在线调试搜狗 1 条/次 + 2–5 分钟随机等待。
- 重要限制：在数据中心 IP 上，1–2.5 分钟随机间隔第 2 条仍触发验证码；代码只能降低概率，**要稳定仍需住宅/低风控出口 IP**。当前配置不再继续高频压测该 IP。

## 验证

1000 轮全代码审计：65000/65000 通过，哈希稳定；CI 同款全量闸门全绿（gofmt/tidy/race/vet/build/node/pace 65/65/contract/audit/lint/vuln）。

## 新“住宅 IP”唤醒复核（2026-12-06）

- 当前出口 `31.223.184.137`，WHOIS 为 `G-Core Labs Customer assignment`（JP），更接近托管/代理网络而非家庭宽带（[WHOIS](https://ip.sb/whois/31.223.184.0/24)）。
- 按 60 秒/条、无并发、单条真实 URL 唤醒：`captcha_detected` + `engine_cooldown`，日志 3 条 captcha，判定不干净。
- 结论：该出口已被搜狗风控；不再继续探测，避免加深封禁。需要真正的家庭宽带/移动运营商出口，或由用户完成一次人工验证后再测。

## ChinaNet 住宅 IP 唤醒（2026-12-06 00:13）

出口 `115.171.170.179` 属 `115.168.0.0/14` ChinaNet 北京段；单条真实 URL 唤醒仍返回 `captcha_detected` + `engine_cooldown`，日志 3 条 captcha。判定该出口仍处搜狗挑战态，停止连续探测，仅安排一次冷却后唤醒；若仍失败需人工完成验证或更换更干净家宽。

## 冷却后复测（00:28）

15 分钟静默后再次单条唤醒，`captcha_detected` + `engine_cooldown` 仍复现，日志 3 条 captcha；自动跳过后续批次。该 ChinaNet 出口虽为家宽段，但仍未通过搜狗初始风控。下一步需要你在真实浏览器打开搜狗并完成一次人工验证，或换另一条更干净的住宅出口；在此之前不再自动探测。

## 浏览器入口对照（00:29–00:31）

- 浏览器内出口与系统一致：`115.171.170.179`。
- 搜狗首页表单：`#query` → `https://www.sogou.com/web?query=...`。
- headless 与 headed Chrome 都从首页输入真实 URL，仍被重定向到 `/captcha`。
- 结论：不是直接 URL 入口、不是 headless 检测、不是频率；该出口 IP/会话已被搜狗标记。停止自动探测；需人工完成一次验证码或换更干净住宅出口。

## 首页预热失败即停（本轮修复）

发现：搜狗首页预热如果被挑战，旧实现只记 debug 日志，随后仍继续发 SERP 查询，等于在已标记会话上继续增加请求。已改为 `maybeRotateSession` 返回错误：首页 URL 出现 `captcha`/`antispider` 时记录 error、触发 CaptchaGate，并让 `Search` 立即返回 `core.ErrCaptcha`，不再发搜索请求。此改动防止加深封禁；不绕过验证码。

## 严格 2–5 分钟复核（00:57）

- 15 分钟静默 + 首条再等 2–5 分钟后开始。
- 第 1 条成功（3.0s，`indexed=true`）。
- 间隔 133.4 秒后第 2 条触发 `captcha_detected` + `engine_cooldown`。
- 结论：在 `115.171.170.179` 上，2–5 分钟节奏仍不能稳定；不再自动探测。需要人工完成验证码或换另一条更干净出口。
