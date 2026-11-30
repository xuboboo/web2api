# 2026-11-30 再次真机实测（全新采集，不依赖既有结论）

执行时间：2026-11-30 09:47–10:08 +08:00。所有结果均在本轮重新读取当前工作树、重新构建、重新起进程、重新发请求后产生；先前会话的通过记录未被当作证据。

## 本轮输入状态（重新读取）

- 分支 `feat/api-call-log-10000`，HEAD `02d7d9528e85a51f394372ea0e8bba7573960a0e`，工作树无已跟踪改动。
- 从当前源码重新构建候选二进制：`sha256=99c152f66da7f7b6928482ef43f3d0f4a8838efc2d2d060e471220493dfc2673`，大小 23,200,768 字节。
- 被测实例：
  - 隔离实例 `http://127.0.0.1:17890`，数据目录 `.tmp/retest-20261130/data2`（全新），进程由本轮启动并重启过一次。
  - 已部署实例 `http://127.0.0.1:7000`，凭据从 `C:\Users\YDSD\AppData\Local\web2api-local\admin.credential.xml` 重新读取。

## 一、真机 HTTP / 文件系统实测（48 项）

脚本：`.tmp/retest-20261130/retest_http.py`，每轮重新发现接口、重新登录、重新建密钥与 viewer 用户，检查项由当前源码重新推导。

分类与结果（最终轮 `.tmp/retest-20261130/http-fresh2.json`）：

| 分类 | 覆盖 | 结果 |
| --- | --- | --- |
| 基础设施 | health/ready/404/官网/控制台/OpenAPI/llms/控制台脚本 | 9/9 |
| 认证 | 错密 401、登录信封、匿名 401、me 角色 | 6/6 |
| 调用日志 | 信封、字段、时间倒序、method/status/path/前缀/since、limit/offset 边界 | 11/11 |
| 密钥与脱敏 | 创建、列表仅前缀、带 key 调公网 API、无 key 401、日志仅前缀不泄露完整 key | 6/6 |
| 落盘 | JSONL 存在、逐行可解析、字段完整、完整 key 未落盘、审计与 db 文件 | 6/6 |
| 回归 | 审计/用量/统计/运行时端点 | 4/4 |
| 并发 | 24 个并发请求全 200，日志计数增长 ≥24 | 2/2 |
| 角色 | 新建 viewer、viewer 登录、可读调用日志、不能访问用户管理（403） | 4/4 |

合计 **48/48 通过**（09:54:06–09:54:07）。

首次运行 47/48：失败项是脚本判据把一次故意无密钥的 401 调用也算进“仅含公开前缀”，属测试脚本错误，不是产品缺陷；已把判据限定为 `status=200` 后换新数据目录重跑，未复用旧状态。

## 二、重启持久化实测

流程：记录重启前 `calls_total=54`、keys=1、`api_calls.log` 53 行、最后一条 request_id → 真实 `Stop-Process` 后用同一数据目录重启 → 重新登录并核对。

结果（`.tmp/retest-20261130/persistence-result.json`）：登录正常、调用总数保留、密钥保留、日志行数保留、旧 request_id 仍可检索、重启后新调用追加成功（最终总数 60），**6/6 全部为 true**。

## 三、真实浏览器实测（Chrome 158 / Edge 158）

脚本：`.tmp/retest-20261130/browser_retest.py`。每实例每引擎 12 项：控制台打开、错误密码提示、登录、新页面标题与导航高亮、表格真实记录、method 筛选、status 筛选、桌面 1440 无横向溢出、移动 390 无横向溢出、移动端表格可见、退出登录、无脚本/静态资源错误。

| 实例 | Chrome | Edge |
| --- | --- | --- |
| 隔离实例 17890 | 12/12（`browser-isolated3-chrome.json`） | 12/12（`browser-isolated3-edge.json`） |
| 已部署实例 7000 | 12/12（`browser-deployed-chrome.json`） | 12/12（`browser-deployed-edge.json`） |

期间两次 11/12 均为测试脚本问题：一次是返回值写法错误，一次是未等待异步登录响应；改为 `expect(...).to_be_visible(timeout=8000)` 后重跑通过，被测系统未做任何改动。

人工看图：`.tmp/retest-20261130/browser-isolated3-chrome-1440.png` 与 `browser-deployed-edge-1440.png` 显示页面标题、导航高亮、7 列表格与真实记录均正常；`browser-isolated3-chrome-390.png` 显示移动端表格为横向滚动容器。另在部署实例上实测 `.table-wrap` 的 `scrollWidth=688 > clientWidth=356`、滚动后 `scrollLeft=332`，7 个表头齐全（时间/方法/路径/状态/耗时/调用方/请求 ID），可完整查看右侧列。截图 `mobile-table-scrolled.png`。

## 四、代码闸门（重新跑）

| 命令 | 结果 |
| --- | --- |
| `go test -count=1 ./...` | 全部包 ok（`test.log`） |
| `go vet ./...` | exit 0 |
| `go test -race -count=1 -p 1 ./...`（Docker） | 全部包 ok，platform 245.3s，exit 0（`race.log`） |
| `golangci-lint v2.13.2` | 0 issues，exit 0（`lint.log`） |
| `node --check web/admin/assets/app.js` | exit 0 |
| `git diff --check` | exit 0 |

## 五、边界与观察

- 真机 HTTP 检查只覆盖本机 HTTP/文件系统，未触发真实搜索引擎查询。
- 已部署实例仅监听 `127.0.0.1:7000`；本轮不宣称公网生产可用。
- 移动端表格需要横向滚动才能看到状态之后的列；未发现页面级横向溢出，属于可接受的窄屏数据表格呈现，若需要可在后续改为卡片式布局。
- 本轮测试脚本与证据位于 `.tmp/retest-20261130/`，尚未提交到版本库。
