---
name: web2api-search
description: Query current search results and URL index status through a self-hosted Web2API server (baidu / bing / sogou / so360) via MCP or REST. Use when the answer depends on current information or engine-specific index status and Web2API tools are available.
---

# Web2API search and index checks

Use the real MCP tools exposed by Web2API: `web_search`, `check_indexed`, `get_quota`,
`list_engines`, `get_index_job`, `cancel_index_job`. Only these six tools exist; no legacy tools or extra engines are available.

## Workflow

1. Configure your MCP client with server URL `{BASE}/mcp` and `X-API-Key` (or admin JWT). Do not hardcode a third-party demo host.
2. `web_search` one engine first; keep `limit` at 10. Prefer primary sources by rank/domain; skip ads.
3. `check_indexed` counts each URL × engine. Up to 20 URLs answer synchronously; more return `job_id` — poll with `get_index_job`, cancel with `cancel_index_job`.
4. Cite the URL you actually read/search. `indexed=false` means “not in the first 10 results now”, not permanent non-indexation.
5. On `captcha_detected`/`blocked`/`rate_limited`, read `Retry-After`, do not retry the same engine more than once, and switch engine or wait for cooldown.
