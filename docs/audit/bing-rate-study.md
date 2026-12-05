# 必应（Bing）低频串行安全频率实测

## 方法

沿用 360 已验证的串行探针：每档重启独立服务、清空内存 CaptchaGate、无代理、`app.max_concurrent_requests=1`、单请求串行；同时检查 API 的 captcha/blocked/429/503、服务端日志 captcha/cooldown、以及 `engine_degraded_total` 指标。只有三者全为 0 才判定干净。
探针：`qa/bing-rate/probe_bing_serial.py`；机器可读数据：`docs/audit/bing-rate/*.json`。

## 数据

| 档位 | 配置 rate/burst | 批量 | 单元数 | 有效速率 | API captcha | 503 | 日志 captcha | 日志冷却 | 结论 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| cur60 | 60/3 | 1 | 20 | 20.7/min | 0 | 0 | 0 | 0 | 干净 |
| max1 | 120/3 | 1 | 20 | 17.4/min | 0 | 0 | 0 | 0 | 干净 |
| batch5 | 60/3 | 5 | 50 | 19.7/min | 0 | 0 | 0 | 0 | 干净 |
| safe20 | 20/1 | 1 | 20 | 15.3/min | 0 | 0 | 0 | 0 | 干净 |
| safe20-r2 | 20/1 | 1 | 20 | 16.7/min | 0 | 0 | 0 | 0 | 干净 |
| safe20-r3 | 20/1 | 1 | 20 | 16.6/min | 0 | 0 | 0 | 0 | 干净 |
| safe20-b5 | 20/1 | 5 | 50 | 15.4/min | 0 | 0 | 0 | 0 | 干净 |

## 结论

- 并发 1、无代理时，浏览器单条实际耗时使必应有效速率稳定在 **17–21/min**；把配置 rate 拉到 60/120 并不会提高实际吞吐，只会放宽突发预算。
- 当前线上 60/min + burst3 实测干净，但 burst3 与实测速率不一致，存在人为突发时放宽风险。
- **实测上限结论**：20/min + burst1 连续多次验证均 0 captcha、0 冷却、0 降级；5 条串行批量同样干净（其中高负载档偶发一次 `search_timeout`，非风控信号）。该数据证明必应比百度/360 宽松。
- **最终系统定稿（用户要求更保守）**：`bing.rate_requests: 6`（10 秒/条）、`bing.rate_burst: 1`、`index_jobs.pace.bing: 30–66 秒`，在线调试前端同样 **1 条/次 + 随机 30–66 秒**。即不再沿用 20/min 上限，而是留更大安全余量。

## 落地与验证

- 已写入 `config.yaml` 与 `docs/CONFIGURATION.md`，并在 `docs/audit/pace-checks/check.js`/`audit.py` 增加回归检查（45/45，100 轮 4500/4500）。
- 重建二进制、部署到本机 7000 后，使用同一探针按最终配置再次实测，确认生效。

## 部署后真实验证

本机 `127.0.0.1:7000` 用干净 HEAD `f7ef73b3563a` 重建并加载 `bing.rate_requests=20`/`rate_burst=1` 后，按 3 秒间隔串行提交 20 次必应收录查询：HTTP 全 200，0 captcha，0 429/503，0 降级指标，有效速率 16.6/min，判定干净。证据：`docs/audit/bing-rate/local-deploy-verify.json`。

## 当前配置 5 轮复核（2026-12-05 12:43 后）

对已部署本机 `127.0.0.1:7000`（`bing.rate_requests=20`、`rate_burst=1`、`max_concurrent_requests=1`）再做 5 轮 × 20 条串行真实查询，共 100 个单元，耗时 348.5 秒。

| 轮次 | 单元 | 有效速率 | API captcha | 429/503 | 降级指标 | 结论 |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | 20 | 17.3/min | 0 | 0 | 0 | 干净 |
| 2 | 20 | 17.9/min | 0 | 0 | 0 | 干净 |
| 3 | 20 | 17.1/min | 0 | 0 | 0 | 干净 |
| 4 | 20 | 16.7/min | 0 | 0 | 0 | 干净 |
| 5 | 20 | 17.2/min | 0 | 0 | 0 | 干净 |

服务端运行日志无 captcha/cooldown 行。证据：`docs/audit/bing-rate/live-rounds-20261205.json`。

## 第二次 5 轮复核（独立证据）

再次对同一已部署配置跑 5 轮 × 20 条，共 100 单元；本次使用 100 条带唯一查询参数的新 URL，`meta.cache="hit"` 为 0，确保每次都真实打引擎。有效速率 13.4–14.3/min，API captcha=0、429/503=0、降级指标=0，服务端日志无 captcha/cooldown。
证据：`docs/audit/bing-rate/live-rounds-repeat2-20261205.json`。

## 6/min + pace.bing 30–66 秒部署后验证

本机已重建部署到 `127.0.0.1:7000`，配置 `bing.rate_requests=6`、`rate_burst=1`、`index_jobs.pace.bing=30–66`。

- 在线调试：只勾必应，3 条 URL → 3 次单引擎请求，每次 1 条；请求结束到下一次开始的等待为 58.1s / 35.9s，落在 30–66s。
- 异步任务：`async=1` 提交 3 条必应 URL → job 完成 3/3，进度间隔 48.3s / 58.4s，落在 30–66s。

证据：`docs/audit/bing-rate/browser-ui-verify.json`、`job-pace-verify.json`。

## 在线调试页直接、逐步显示后台任务结果

发现并修复两个真实缺陷：`api()` 的 GET 轮询把 `onController` 选项误当 body 传入（浏览器报 GET 不能带 body），以及轮询 controller 被全局取消列表误 abort。修复后后台任务 202 会立即轮询；只在完成数变化时拉取结果并渲染，避免管理接口 429。

真浏览器验证（隔离实例，仅把 pace.bing 临时调到 1–2 秒以缩短耗时，代码与生产一致）：21 条 URL 提交后台任务后，任务未结束时页面已显示 1 行结果，最终显示 21 行。
证据：`docs/audit/bing-rate/progressive-proof.json`。