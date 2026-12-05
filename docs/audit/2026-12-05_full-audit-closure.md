# 2026-12-05 全面审计与闭环报告

## 范围

对“批量任务新增 360 与在线调试百度节奏对齐”计划做 100 轮不依赖记忆审计，并联网对照 OWASP DOM XSS、AbortController 超时/取消、WCAG 状态播报最佳实践；同时审计前端交互、后端契约、安全、文档与本机部署。

## 确认的真实缺陷与修复

1. [High] >20 条含百度/360 仍走客户端数小时长跑，与 UI "转后台任务" 矛盾 → >20 条统一走 runAsyncCheck。
2. [High] 无停止按钮、重提交取消逻辑不可达 → 新增“终止检测”，递增运行令牌、清除等待定时器、abort 所有 in-flight fetch。
3. [Medium] runAsyncCheck/分块路径无取消与路由守卫 → 全部加 token/hash 守卫，终态失败显示 409 而非 200。
4. [Medium] 进度分母错（请求数/URL 数混用）→ 按计划请求数统计。
5. [Medium] 标题探测失败仍用静态 TitleMatch，导致 Pass 2 被跳过 → Query 新增 IndexTitleProbeUsed，按实际标题查询成功与否决定匹配分支。
6. [Medium] async=1 且 ≤20 条在任务队列关闭时返回 400 而非 501 → middleware 只在 >20 条时拦截。
7. [Medium] REST/MCP 异步 202 用量行端点误记为 /api/index/check/jobs → 通过 context 传递真实端点。
8. [Medium] UI hint 声称所有请求单引擎但非节奏路径并非如此 → 文案校正；节奏引擎仍单引擎。
9. [Low] 复制 curl 与实际请求竞态 → 首次真实请求时才写 lastReq。
10. [Low] JSON 数字高亮破坏 HTML 实体 → 跳过 &#...; 实体。
11. [Low] playground 未执行 5000/URL 校验 → 提交时校验。
12. [Low] 定时巡检引擎选择重建丢失、缺搜狗/四引擎 → 持久化选择并补齐选项。
13. [High] 审计证据在 qa/ 被 gitignore、CI 不跑 → 证据迁至 docs/audit/pace-checks 并加入 CI（node --check + check.js + audit.py）。
14. [High] 本机 7000 部署仍是旧 UI → 更新二进制/web/config、cache-bust、重启并验证 STOP_BTN/SO360_OPT/BAIDU_PACE 均存在。

## 验证

- go test -count=1 ./...、go vet、go test -race、go build、node --check、check.js 26/26、audit.py 100 轮 2600/2600：全通过（gates.log）。
- 真浏览器：批量下拉默认 baidu,so360 且含搜狗/四引擎；3 条百度 URL 产生 2 次单引擎请求（2 条 + 1 条），两次请求间隔落在 2–5 分钟策略；终止按钮点击后请求数不再增加（browser-gap-derived.json（浏览器请求形状见 browser-results.json）、stop-proof.txt）。
- 运行时契约：四引擎含 so360，单引擎百度 playground 与单引擎 so360 API 均 200（verify_runtime.py）。
- 本机部署：127.0.0.1:7000 health healthy，部署的 app.js 含终止按钮、360 选项与百度节奏代码。

## 边界

- 业务准确率仍是搜索引擎时点快照，Known false negatives 继续按既有文档说明。
- 浏览器等待是前端 setTimeout；刷新页面会丢失在线调试进度（与既有在线调试一致），>20 条已转后台任务可在任务页继续。
- 本机服务由后台作业托管，作业停止则服务停止；如需开机常驻需注册服务/计划任务。

## 最终上线审计（同日 01:xx）

在首轮闭环后又做了一次从磁盘重读的最终审计：100 轮共 3300 项全部通过；33 项静态契约、全量闸门、真浏览器与接口验证均通过。
本轮新增修复：curl 命令 POSIX 单引号转义；终止按钮同时 DELETE 服务端异步任务（浏览器实测 job status=cancelled）；非法输入不再先写 lastReq/骨架屏；过期分块结果不再污染新运行；停止状态显示“已终止”；aria-live 改为持久区域；表格/JSON 标签补齐 tab 语义与方向键；控制器数量封顶；异步轮询删除死分支；定时巡检 URL 前端校验；admin 资源版本 bump。
后端新增修复：console/retry/schedule 的用量端点补 BasePath；202 回执补 note；API 文档统一为归一化去重后的计数与计费；CI 密钥门禁扩展到 .env/*.key/*.pem；ENVIRONMENT/CONFIGURATION 补 baidu pace 说明。
部署：本机 7000 端口已更新到最终构建（完成后再次重建以获得干净 VCS 戳），health healthy。
安全说明：之前误提交的隔离测试 secret.key 已从 HEAD 删除，且该隔离实例已销毁、密钥不用于任何部署，实质等同失效；历史提交仍在远端，如仓库公开请按已暴露处理并必要时清理历史。CI 门禁已阻止同类文件再次入库。
证据：docs/audit/pace-checks/（gates.log、browser-results.json、stop-job-proof.txt、check.js、audit.py）。

## 历史密钥说明

CI 的“Check no runtime secrets are tracked”只扫描 HEAD 树，不扫描 git 历史。历史提交中仍包含早期 `data-panelv2/secret.key` 与隔离审计实例的 `secret.key`/DB；这些实例均已销毁，当前本机与部署密钥不匹配，按已暴露处理但不再可用。未经仓库所有者明确同意不做历史改写与强制推送。

## 第二轮 10 次审计（同日 08:xx）

再次从磁盘执行 10 轮源码审计（4400/4400 通过）与 10 轮 100 项动态检查（1000/1000 通过），并联前端/后端/发布三组独立审查与联网最佳实践对照。
本轮新增修复：api() 在仅传 onController 时也创建 AbortController（异步轮询可真取消）；>20 条提交响应到达前终止时补发 DELETE 避免孤儿任务；跨引擎边界也插入随机间隔；buildCurl 保留完整用户请求快照；失败/取消任务不再显示 HTTP 409；playground 与调用日志页补齐 tablist/tabpanel/aria-controls/方向键/Home/End；只有运行中的任务才允许终止；定时巡检拒绝带凭据 URL；重复 URL 单元格 aria-hidden。
后端新增修复：429/503 统一默认 Retry-After=60；bbolt rebuildUsageIndex 改为先收集键再删除（避免 ForEach 中变更）；REST/MCP 的 5000 条硬编码上限改为由 index_jobs.max_urls 注入；新增对应回归测试。
历史密钥：git 历史中仍有早期测试 secret.key 与 DB，HEAD 与 CI 门禁只保证当前树干净；未经所有者同意不做历史改写与强推。浏览器节奏证据以 browser-gap-derived.json（服务端日志推导 160.3s/172.0s）为准。
证据：docs/audit/pace-checks/gates.log、check.js（44/44）、audit.py（100 轮 4400/4400）、browser-gap-derived.json、stop-job-proof.txt。
