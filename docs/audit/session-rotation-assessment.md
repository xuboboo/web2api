# 首页预热 / Cookie 轮换逐引擎评估

| 引擎 | 代码实现 | 默认 | 评估依据 | 结论 |
| --- | --- | --- | --- | --- |
| 百度 | `maybeRotateSession` + DropLaneCookies + 首页预热 | `cookie_rotate_every=8`, `homepage_warm_on_rotate=true` | 12/min 约 1/23 验证码；5/min + 每 8 次轮换约 1/130 | 保持启用 |
| 搜狗 | 同上 | `1`, `true` | 数据中心 IP 下 2–5 分钟仍第 2 条触发；需每次轮换 + 住宅 IP | 保持启用 |
| 360 | 本次补齐同上实现 | `8`, `true` | 与百度对齐；避免配置遗漏导致会话老化 | 默认启用，无需配置键 |
| 必应 | 本次补齐同上实现 | `8`, `true` | 与百度对齐；避免配置遗漏导致会话老化 | 默认启用，无需配置键 |

## 为什么不是四个都默认开启

- 轮换会带来额外首页导航，按 360/必应当前安全节奏没有必要，反而增加请求数和延迟。
- 360/必应此前配置允许 `cookie_rotate_every`/`homepage_warm_on_rotate` 但引擎未实现，属于契约不一致；本次补齐实现并按百度默认 `8/true` 开启，无需运维配置。
- 判据是已有实证报告：`docs/audit/360-rate-study.md`、`docs/audit/bing-rate-study.md`。

## 自动化防回归

`docs/audit/pace-checks/check.js` 与 `audit.py` 已加入断言：四个引擎都必须具备会话轮换实现并默认开启（baidu/so360/bing 为 8/true，sogou 为 1/true）。
## 验证

1000 轮全代码审计：69000/69000 通过、哈希稳定；CI 同款全量闸门全绿（gofmt/tidy/race/vet/build/node/pace 69/69/contract/audit/lint/vuln）。

## 默认开启复核

按用户要求，360/必应已按百度默认 `cookie_rotate_every=8`、`homepage_warm_on_rotate=true` 开启，无需配置键；SetDefault 从 87 增至 91。1000 轮审计 69000/69000 通过，全量闸门与 E2E 全绿。
