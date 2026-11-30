# 2026-11-30 控制台合并：调用与用量

## 决定

按此前给出的推荐执行：把「使用日志」与「API 调用日志」合并为一个导航、一个页面、两个视图，而不是保留两个相似表格。底层数据不合并：

- 计费明细（原使用日志）：来自 bbolt 用量账本，含 units / engines / urls / outcome，是配额、对账与统计的权威口径。
- 请求明细（原 API 调用日志）：来自 api_calls.log，含 method/path/status/latency/IP/request_id，覆盖管理面与被拒请求，用于排障。

页面页头直接写明上述口径，避免用户误把请求条数当业务调用量。

## 实现

| 位置 | 变更 |
| --- | --- |
| web/admin/index.html | 两个导航项合并为 #/calls（「调用与用量」） |
| web/admin/assets/app.js | pageCallLogs() 包装器：utabs 双视图、口径说明、旧路由 #/usage 与 #/api-calls 自动跳转到 #/calls；两个 pane 分别复用原 pageUsage() 与 pageAPICalls()，保留各自筛选、排序、分页与删除能力 |
| 关联字段 | UsageRecord / usageItemView 新增 request_id；writeUsage 从响应头 X-Request-ID 写入；GET /api/api-calls 新增精确 request_id 筛选。旧记录无该字段仍兼容，CSV 导出表头不变 |
| 跨视图定位 | 计费明细展开行显示 request_id 与「在请求明细中查看」按钮，点击后切到请求明细并自动填入该 ID 查询；事件监听改为单实例注册，避免重复渲染累积 |
| deploy/local-deploy.ps1 | 部署校验标记更新为 #/calls 与 pageCallLogs |
| docs/API.md | usage 示例增加 outcome / request_id，补充 GET /api/api-calls 筛选契约 |

## 验证

### 代码闸门

go test -count=1 ./...、go vet、go build、go test -race（Docker，platform 284.1s）、golangci-lint v2.13.2（0 issues）、node --check、git diff --check 全部通过。日志在 .tmp/merge-*.log。

新增/更新的测试：调用日志 request_id 精确筛选；用量记录落库后 API 返回 request_id 且可用同一 ID 反查调用日志。

### 真机浏览器（已部署实例 127.0.0.1:7000）

Chrome 158 与 Edge 158 各 12/12 通过（.tmp/merge-browser/result-chrome.json、result-edge.json）：

1. 合并导航存在、旧导航消失；
2. #/usage 与 #/api-calls 均自动跳到 #/calls；
3. 双视图 tab 与口径说明可见；
4. 默认计费明细有数据；
5. 计费详情显示 request_id；
6. 点击跨视图按钮切到请求明细并自动填入同一 ID；
7. 请求明细按该 ID 过滤只剩对应记录；
8. 管理员清空/删除控件仍可用；
9. 桌面 1440 与移动 390 无横向溢出；
10. 无脚本错误与静态资源错误。

截图：.tmp/merge-browser/merged-chrome-1440.png、merged-chrome-390.png 等；已人工查看，双视图、导航高亮、表格与移动端布局正常。

### 部署

local-deploy.ps1 输出 VERIFY_OK nav=8 js_markers=10 与 DEPLOY_OK backup_stamp=20261130-114026，服务 healthy。随后单独修正事件监听重复注册问题，并手动更新部署的 app.js 与缓存版本。期间一次缓存清理命令误把部署页 app.js?v= 前缀替换掉，已立即修复并重新跑完两个浏览器检查（12/12）。

## 边界

- 仍只在本机 127.0.0.1:7000 真机验收，未宣称公网生产可用。
- 未把三处 JSONL 轮转实现（logs/audit/api_calls）抽成共享组件：属于内部重构，收益是维护性，不影响本轮功能，留待后续单独处理。
- MCP 计费记录当前不带 request_id（底层 chargeUsage 没有请求上下文），因此 MCP 的跨视图定位暂不可用；收录查询与搜索链路可用。
