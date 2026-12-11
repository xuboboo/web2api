# 官网 SEO 与收录说明

本实例官网地址：`https://radar.ydsdoa.cn/web-tool/`。整个应用固定在 `/web-tool` 前缀下，SEO 配置也全部使用该前缀。

## 已做的优化（2026-12-11）

| 项 | 位置 | 说明 |
| --- | --- | --- |
| 标题 / 描述 / OG / Twitter 卡片 | `web/site/index.html`、`web/site/status/index.html` | 中文描述覆盖核心能力（四引擎收录、MCP、OpenAPI） |
| canonical | 同上 | `https://radar.ydsdoa.cn/web-tool/` 与 `/web-tool/status/`，避免重复页面权重分散 |
| JSON-LD 结构化数据 | 同上 | 首页用 `SoftwareApplication`，状态页用 `WebPage`，便于搜索引擎理解产品与页面性质 |
| sitemap.xml | `web/site/sitemap.xml` → `/web-tool/sitemap.xml` | 包含官网首页、状态页、API 文档页 3 个可公开页面 |
| robots.txt | `web/site/robots.txt` → `/web-tool/robots.txt` | 禁止抓控制台/API/MCP/V1，显式 `Allow` API 文档页，并声明 Sitemap |

## 需要你手动完成的一步：提交给搜索引擎

代码和站点配置只能让页面**可被抓取、可理解**，但搜索引擎不会自动立刻收录。请分别在以下平台提交 `https://radar.ydsdoa.cn/web-tool/sitemap.xml`：

- **百度搜索资源平台**：https://ziyuan.baidu.com/ → 添加网站 `radar.ydsdoa.cn` → 数据引入 → sitemap
- **Bing Webmaster Tools**：https://www.bing.com/webmasters/ → 添加站点 → Sitemaps → 提交 sitemap URL
- **Google Search Console**：https://search.google.com/search-console → 添加资源 → Sitemaps → 提交 `web-tool/sitemap.xml`

> 站长平台通常要求验证站点所有权（DNS TXT 或文件验证）。验证文件需要放在网站根目录时，可联系我把验证文件加到 `/web-tool/` 或主站根目录。

## 验证是否生效

```bash
# 站点地图
curl -s https://radar.ydsdoa.cn/web-tool/sitemap.xml

# robots
curl -s https://radar.ydsdoa.cn/web-tool/robots.txt

# 用本平台自己的收录查询检查（需要有效 API Key）
curl -s -X POST https://radar.ydsdoa.cn/web-tool/v1/index/check \
  -H "X-API-Key: $W2A_KEY" -H "Content-Type: application/json" \
  -d '{"urls":["https://radar.ydsdoa.cn/web-tool/"],"engines":["baidu","bing"]}'
```

## 注意事项

- canonical 中的域名写死为当前生产域名；若以后换域名，记得同步改 `web/site/index.html`、`web/site/status/index.html` 和 `web/site/sitemap.xml`。
- API 文档页在 `/web-tool/console/docs.html`，robots 里用 `Allow` 覆盖了 `Disallow: /web-tool/console/`，这样既能索引文档，又不会索引管理控制台。
- 页面是服务端静态 HTML（非 JS 渲染空壳），正文、标题、H1/H2 都在 HTML 里，对爬虫友好。
- 收录时间不由我们控制：提交 sitemap 后通常几天到几周不等；百度对新站较慢。

## 已验证

部署后实测：`/web-tool/robots.txt`（200）、`/web-tool/sitemap.xml`（200，3 条 URL）、首页/状态页 canonical 与 JSON-LD 均在 HTML 中；服务健康、四引擎正常。提交 sitemap 前用本平台查询自身首页，百度/必应均为 `indexed=false`（尚未收录，符合预期）。
