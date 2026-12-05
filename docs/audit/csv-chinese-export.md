# 批量任务结果导出中文化

## 问题

批量任务 `?format=csv` 下载的表头和值全为英文/枚举：`url,bing_indexed,bing_match,bing_matched_result_url,bing_total_results,baidu_error`，值为 `true/false/none/search_timeout`，使用者无法直接读懂。

## 改造

- 默认中文表头：`待查网址,必应-收录状态,必应-匹配方式,必应-命中网址,必应-结果数,必应-错误`。
- 默认中文值：`已收录/未收录`、`精确匹配/无/部分匹配`、`验证码/反爬拦截（captcha_detected）`、`引擎冷却中（engine_cooldown）`、`搜索超时（search_timeout）` 等；未知错误保留原码。
- 保留机器契约：`?format=csv&lang=en`（或 `style=raw`）输出旧英文表头与原始枚举值。
- 保留 UTF-8 BOM + CRLF 与公式注入防护。

## 验证

对已完成任务 `job_20261205T061558_e0ed9bc522`（21 条）在本机 7000 真实导出：

```csv
待查网址,必应-收录状态,必应-匹配方式,必应-命中网址,必应-结果数,必应-错误
https://www.qq.com/?w2a-prog=0,未收录,无,—,19,—
```

`lang=en` 仍为 `url,bing_indexed,...,false,none`。自动检查全部通过：BOM、中文表头、无英文默认表头、中文收录值、中文匹配值、英文兼容。

证据：`docs/audit/csv-chinese-export/`。
## 按引擎表头复核

真实任务导出分别验证：`baidu` → `百度-*`；`bing` → `必应-*`；`so360` 与别名 `360` → `360搜索-*`；`sogou` → `搜狗-*`（单测覆盖）。不再出现“查 360 输出百度列”的串台风险。证据：`docs/audit/csv-chinese-export/result.json`。
