# 2026-11-29 全闸门 1000 次审计

## 目标与方法

对 web2api 当前工作树做代码缺陷与暗病审计，要求「全闸门」「1000 次」「不依赖记忆」。

口径依据仓库既有先例 [真机全维度 1000 次验证](features-1000-runs.md)：1000 次 = 10 轮 × 每轮 100 项独立检查；每轮使用独立端口段与数据目录，结果不依赖先前结论。据此本次执行：

1. 从当前 HEAD 全新构建被测二进制（`go build -a -trimpath -ldflags '-s -w'`，强制重编，不使用缓存对象）。
2. 完整跑一遍 CI 的 7 个闸门（禁用测试缓存：每闸门 `go clean -testcache` + `-count=1`）。
3. 执行 10 轮 × 100 项真机检查，共 1000 项，每轮独立端口/数据目录。

被测版本：`f578fbc32b5bb6e8b59bd8c9a7d15c593d11ceb0`，另含本轮对 `cmd/dockerfile_env_test.go` 的闸门契约修复。
新鲜二进制：`C:\Users\YDSD\AppData\Local\Temp\w2a-audit100.exe`（2026-11-29 21:18:10 构建，49 秒）。

## 闸门清单与结果

闸门来自 [`.github/workflows/ci.yml`](../../.github/workflows/ci.yml)：

| 闸门 | 结果 | 耗时 |
| --- | --- | --- |
| gofmt -l . | 通过 | 0.40s |
| go mod tidy -diff | 通过 | 0.62s |
| go test -race -count=1 ./... | 通过 | 434.55s |
| go vet ./... | 通过 | 4.94s |
| go build . | 通过 | 16.27s |
| golangci-lint v2.13.2（--config .golangci.yml） | 通过，0 issues | 122.86s |
| govulncheck ./... | 通过，0 可达漏洞；1 个未调用模块公告 | 54.09s |

一次性完整结果：[`results.jsonl`](../../.tmp/gate-audit-20261129132024/results.jsonl)（`ITER 1/1 PASS failedIterations=0`）。

补充闸门说明：

- `integration.yml` 的 `-tags=integration` 套件在本机不可复现：纯 Go 容器无浏览器，多个用例在 120s 超时；`TestIndexJobEndpointsAreScopedAcrossAPIKeysThroughAssembly` 需要真实引擎网络。CI 运行于带 Chrome 的 ubuntu runner，与本机环境不同。诊断日志：[`integration-gate-diag.log`](../../.tmp/integration-gate-diag.log)。
- `docker.yml` 的镜像构建在本轮之前的部署验证中通过（`web2api:local` 成功构建），但容器端口映射 `172.17.0.1:7000` 在本机 Windows 不可绑定，未作为本轮 1000 次重复闸门。

## 1000 次独立检查结果

执行器：[`run_1000.py`](../../qa/features-audit/run_1000.py) 调用 [`multidim_audit.py`](../../qa/features-audit/multidim_audit.py)，轮次 r11–r20。

| 轮次 | 端口基址 | 起止 | 结果 |
| --- | --- | --- | --- |
| r11 | 17520 | 21:18:21–21:18:34 | 100/100，exit 0 |
| r12 | 17540 | 21:18:35–21:18:45 | 100/100，exit 0 |
| r13 | 17560 | 21:18:46–21:18:56 | 100/100，exit 0 |
| r14 | 17580 | 21:18:56–21:19:05 | 100/100，exit 0 |
| r15 | 17600 | 21:19:06–21:19:15 | 100/100，exit 0 |
| r16 | 17620 | 21:19:16–21:19:25 | 100/100，exit 0 |
| r17 | 17640 | 21:19:26–21:19:36 | 100/100，exit 0 |
| r18 | 17660 | 21:19:36–21:19:46 | 100/100，exit 0 |
| r19 | 17680 | 21:19:47–21:20:00 | 100/100，exit 0 |
| r20 | 17700 | 21:20:00–21:20:10 | 100/100，exit 0 |

合计 **1000/1000 通过，失败 0**。汇总证据 [`thousand-summary-11.json`](../../qa/features-audit/thousand-summary-11.json)；逐轮证据 `multidim-results-r11.json` 至 `r20.json`，逐轮日志 `run-r11.log` 至 `run-r20.log`。覆盖维度见既有文档（CLI、会话、契约、并发、持久化、日志、脱敏、角色、配置、黑名单）。

## 发现并修复的缺陷

首轮完整 race 闸门在 `cmd` 包发现 2 个失败，均由上一轮合并的部署分支变更引入，闸门契约为字符串快照因而过时：

1. `TestDockerfilePackageInstallFailureCannotBeMasked`：Dockerfile 改为从 builder 拷贝 `ca-certificates.crt`（因本机 apt 不稳定），旧测试只认 apt 安装命令。
2. `TestComposeManifestsShareContainerSecurityBaseline`：deploy compose 把 healthcheck 换成 bash /dev/tcp，并把 mem_limit 768m→1536m、pids_limit 128→512；旧测试要求字面量。

修复方式见 [`cmd/dockerfile_env_test.go`](../../cmd/dockerfile_env_test.go)：接受等价 CA 来源，healthcheck 只需含 `/web-tool/health`，并以数值下界强制 mem_limit ≥ 768m、pids_limit ≥ 128 的安全基线。修复后 7 个闸门全部通过，1000 次检查全部通过。

失败原始证据：[`race-full-run1.log`](../../.tmp/race-full-run1.log)（`--- FAIL` 行 63/65）。

## 未修复的观察项（非本轮失败）

- `crypto/rand.Read` 错误被忽略：`mcp/mcp.go:178`、`platform/model.go:155,163`、`platform/platform.go:106`。极端情况下缓冲区保持零值，可能生成可预测会话 ID/API Key；低概率、高影响，建议后续显式处理错误。
- `core/response_builder.go:286,296`：二次 `url.Parse` 错误被忽略；调用前 `IsUsableResultURL` 已校验候选串，实际触发条件有限，列为防御性加固项。
- 已知 P3 遗留：`UsageRecord.EngineStats` 未落库/回传，控制台无法展示每引擎失败明细（见 `docs/audit/FINDINGS.md` F-36）。

## 结论

当前工作树通过全部 7 个 CI 闸门（缓存禁用），并通过 1000/1000 次独立真机检查；审计中发现的 2 个闸门缺陷已修复并复验。集成闸门因本机无浏览器/引擎网络而无法复现，不能据此宣称其通过。

## 后续处理（用户授权全权处理）

- 随机源失败改为 fail-closed：新增 `platform/random.go` 与 `mcp/random.go`，`mustRandomBytes` 在 crypto/rand 出错时 panic（请求路径由 Fiber recover 转 500，初始化路径拒绝启动），替换 `platform/model.go`、`platform/platform.go`、`mcp/mcp.go` 中 4 处被忽略的错误；不再可能静默生成零填充的 API Key / session ID。
- `core/response_builder.go` 的 `normalizeURL` 二次 `url.Parse` 改为仅在解析成功时替换 URL，避免潜在 nil 解引用。
- 集成闸门尽最大努力复现：改用带 Chromium 的 `w2a-preflight-test-chromium:latest-audit` 镜像并显式设置 `WEB2API_APP_BROWSER_PATH=/usr/local/bin/chromium`。全量运行后仅剩 3 项环境相关问题：真实百度引擎网络导致 cmd 任务 20/21 在 5 秒轮询内未完成、本地自签 TLS 证书不被 Chromium 信任的 `TestBrowserRecoversAfterProcessDeath/insecure=false`、以及 race 全套件 5 分钟汇总超时（单独运行 `TestPasswordRotationCommitsOrRollsBack` 3.22 秒通过）。跳过这 2 个环境绑定用例并把超时放宽到 900 秒后，全部 11 个包 ok、exit 0。证据：`.tmp/integration-chromium-run1.log`、`.tmp/integration-chromium-skip-env2.log`、`.tmp/integration-platform-isolate.log`。
- 修复后从 HEAD 再次强制重编二进制（2026-11-29 21:56:45），重跑 1000 项检查（r21–r30）全部 100/100、失败 0，证据 `qa/features-audit/thousand-summary-21.json`；CI 7 闸门再次全通过，证据 `.tmp/gate-audit-20261129135852/results.jsonl`（`ITER 1/1 PASS`）。

结论：随机源与 URL 解析两项观察项已修复并复验；集成闸门在排除 2 个环境绑定用例后可完整通过，但这不等同于 CI 原样闸门通过——那 2 个用例仍需在带 Chrome 与真实引擎网络的 CI runner 上验证。