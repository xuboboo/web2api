# 2026-12-04 闭环报告：修复、1000 次回归与远端 CI

## 闭环范围

上一轮已修复并推送 3 个 P2（playground UI 20 条上限、202 poll_url 不可达、viewer 任务无归属）
与 3 个 P3，但**未重跑 1000 次回归**。本轮补完最后一项残留漏判并做完整闭环验证。

### 本轮新增修复：标题探测瞬时失败导致批量漏判

- 根因：`core/title_fetch.go` 标题探测一次失败（4 秒超时/DNS 抖动）就写入 5 分钟负缓存，
  随后回退到百度不响应的裸 URL 查询 → `indexed=false`。批量连续抓同站页面时更容易触发。
- 修复：
  - 探测失败立即重试 1 次（150 ms 间隔），共 2 次尝试；
  - 失败负缓存从 5 分钟降到 30 秒，避免一次抖动影响整个批次；
  - 保留原有的裸 URL 回退契约与 SSRF/DNS 重绑定防护。
- 回归单测：`TestFetchPageTitleRetriesTransientFailure`；更新负缓存测试以覆盖重试次数。

## 验证结果

| 项目 | 结果 |
| --- | --- |
| `go test -count=1 ./...` | 通过（exit 0） |
| `go vet ./...` | 通过（exit 0） |
| `go test -race -count=1 ./...` | 通过（exit 0，无竞态） |
| `go build .` | 通过（exit 0） |
| `node --check web/admin/assets/app.js` | 通过（exit 0） |
| **1000 次回归** | **1000/1000 通过，失败 0，10 轮退出码均 0** |
| 真实运行时验证 | 见下 |

1000 次回归使用独立目录 `qa/audit-1000-final/`，每轮独立端口（20420–20600）、独立数据目录、
独立进程；被测二进制为本轮从当前树新鲜构建。证据：`qa/audit-1000-final/summary-final.json`、
`results-r001.json`…`results-r010.json`、`run-r001.log`…`run-r010.log`。

## 真实运行时验证（最终二进制）

脚本：`qa/final-verify/verify.py`，证据：`qa/final-verify/results.json`

| 检查 | 结果 |
| --- | --- |
| playground 提交 21 条 URL | 202 + job_id |
| 202 `poll_url` | `/web-tool/api/index/check/jobs/{id}`，带 JWT GET → **200** |
| 用户指定 URL 在批量任务中 | `indexed=true / match=exact / total_results=9` |
| viewer 提交 playground 任务 | 自己的任务列表包含该 job，管理员可见全部 |

## 结论

3 个 P2 + 3 个 P3 + 标题探测漏判残留全部修复；全量闸门、1000 次回归、真实验证闭环通过。
剩余边界仍是既有的三类已知漏判（标题被大幅改写、外站转载压过原站、结果超出前 10 条）与
时间敏感性，这些属于搜索引擎视角的固有限制，不是本次可修复的代码缺陷。
