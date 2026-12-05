# 首页预热 / Cookie 轮换逐引擎评估

| 引擎 | 代码实现 | 默认 | 评估依据 | 结论 |
| --- | --- | --- | --- | --- |
| 百度 | `maybeRotateSession` + DropLaneCookies + 首页预热 | `cookie_rotate_every=8`, `homepage_warm_on_rotate=true` | 12/min 约 1/23 验证码；5/min + 每 8 次轮换约 1/130 | 保持启用 |
| 搜狗 | 同上 | `1`, `true` | 数据中心 IP 下 2–5 分钟仍第 2 条触发；需每次轮换 + 住宅 IP | 保持启用 |
| 360 | 本次补齐同上实现 | `0`, `false` | 串行实测 5/min 20 条 0 验证码、0 冷却；8/min 触发且被 HTTP 兜底掩盖 | 默认不启用；IP 被标记时可手动开启 |
| 必应 | 本次补齐同上实现 | `0`, `false` | 20/min 多轮 0 captcha/冷却；最终系统定稿 6/min + 30–66 秒 | 默认不启用；IP 被标记时可手动开启 |

## 为什么不是四个都默认开启

- 轮换会带来额外首页导航，按 360/必应当前安全节奏没有必要，反而增加请求数和延迟。
- 360/必应此前配置允许 `cookie_rotate_every`/`homepage_warm_on_rotate` 但引擎未实现，属于契约不一致；本次补齐实现、默认关闭，让运维可按 IP 状态启用。
- 判据是已有实证报告：`docs/audit/360-rate-study.md`、`docs/audit/bing-rate-study.md`。

## 自动化防回归

`docs/audit/pace-checks/check.js` 与 `audit.py` 已加入断言：360/必应必须具备会话轮换实现，且不得默认启用；百度/搜狗必须保持启用。
## 验证

1000 轮全代码审计：69000/69000 通过、哈希稳定；CI 同款全量闸门全绿（gofmt/tidy/race/vet/build/node/pace 69/69/contract/audit/lint/vuln）。
