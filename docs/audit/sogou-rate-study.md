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
