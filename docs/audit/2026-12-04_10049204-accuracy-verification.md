# 百度收录准确性专项复核：10049204.htm

## 结论（先说结果）

在当前工作树 **HEAD `e4dbccc`** 上，对 `https://www.onlinedown.net/article/10049204.htm`
用 **Go 1.27.4 新鲜构建的二进制**做了真实实测。**在线同步、在线调试、API 异步任务、
控制台批量任务、21 条真实异步批量任务**五条入口，结论完全一致：

```
indexed = true
match   = exact
matched_result_url = http://www.onlinedown.net/article/10049204.htm
total_results = 9
```

**这个 URL 的准确性已经修复，在线与批量没有差异。** 此前看到的“在线收录、批量未收录”
不是当前版本的行为。

## 实测证据（均为真实引擎查询，非缓存回放）

| 入口 | 请求 | 结果 | 证据 |
| --- | --- | --- | --- |
| 在线同步 API | `POST /v1/index/check` | 200，`indexed=true`，2017 ms | `qa/accuracy-10049204/sync.json` |
| 在线调试（控制台） | `POST /api/playground/check` | 200，`indexed=true`，2017 ms | `qa/accuracy-10049204/playground.json` |
| API 异步任务 | `POST /v1/index/check?async=1` | 202 → 任务 `indexed=1/not_indexed=0`，`indexed=true`，6281 ms | `qa/accuracy-10049204/async.json` |
| 控制台批量任务 | `POST /api/index/check/jobs`（带 Idempotency-Key） | 202 → `indexed=1/not_indexed=0`，`indexed=true`，6407 ms | `qa/accuracy-10049204/console-job.json` |
| **21 条真实异步批量** | `POST /v1/index/check`（21 个唯一 URL，目标列首位） | 202 job `job_2319f9…`，目标行 `indexed=true`，2297 ms | `qa/accuracy-10049204/batch21-target.json` |

服务均只启用 `baidu`（`index_title_probe=true`），独立端口与独立数据目录，
未使用旧二进制、未复用历史结果。脚本：`qa/accuracy-10049204/run.py`、
`run_console.py`、`run_batch21_target.py`。

## 为什么之前会看到不一致（查证过的三个原因）

1. **旧版本**：历史证据 `docs/audit/EVIDENCE.md` E12（2026-11-24）记录
   “21 条 onlinedown 文章 → indexed 4 / not_indexed 17”。这发生在标题探测修复引入之前。
   标题探测由 commit `68c5cb4`（11-24）加入；E64（11-25）完成 69 条低频采样 +
   三正三负同口径桌面百度人工对照，全部通过。当前工作树包含这些修复与后续 E74/E75/E82。
2. **结论是时间敏感快照**：`docs/audit/FINDINGS.md` §F-16 已明确，`not_indexed`
   表示“此刻搜不到”，历史样本中出现过 30 分钟后由 false 翻转为 true 的情况。
   它不是官方永久收录状态，不能跨时间比较。
3. **仍有残留漏判机制（本轮实测确认）**：批量连续抓取同一站点时，若某条页面的
   `<title>` 探测失败（4 秒超时或站点抖动），代码会回退到“裸 URL 作为查询词”；
   百度对这种查询常返回空结果，于是该行被判为 `not_indexed`。
   本轮 20 条同步批次的日志 `qa/accuracy-10049204/server3.log:42,47` 实测到：
   `No page title for .../10049187.htm; falling back to the URL-phrase index check`
   随后 `Baidu reported no results for this query`。失败的探测还会被负缓存 5 分钟。
   **目标 URL 10049204 的探测是成功的**，因此它在批量中同样判为收录。

## 建议

- 若批量结果中出现某条 `not_indexed`，先在服务日志搜索该 URL 是否有
  `No page title ... falling back to the URL-phrase`；有则属于上述漏判，不是真实未收录。
- 可考虑加固（本轮未改代码，避免影响当前已一致的行为）：标题探测失败时做一次短重试、
  把 4 秒超时放宽、并把失败负缓存 TTL 从 5 分钟降到 30 秒，让瞬时抖动不再直接变成漏判。
- 对外口径继续使用既有边界说明：标题被大幅改写、外站转载压过原站、结果超出前 10 条，
  这三种情况仍可能漏判（`docs/audit/FINDINGS.md:613`）。

## 边界

本次验证只针对用户指定的这一个 URL 与百度引擎，不宣称整体准确率或所有引擎都已验证；
测试使用本机出口 IP，未触发验证码（日志中 0 次 captcha）。
