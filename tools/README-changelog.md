# 从 git commit 生成更新日志条目

脚本：`tools/changelog-from-git.py`（仅 Python 标准库）

用途：读取某个提交之后的 git log，按日期和分类自动生成符合 `web/site/changelog/index.html` 结构的 HTML 草稿，避免手工排版。

## 用法

```bash
# 1. 先看草稿，不改动任何文件（默认从 tools/changelog-state.json 记录的 last_commit 之后开始）
python3 /opt/web2api/tools/changelog-from-git.py

# 2. 指定起点（例如从某个提交之后开始）
python3 /opt/web2api/tools/changelog-from-git.py --since-commit bc73aff

# 3. 人工检查/润色草稿后，确认写入 HTML 并推进状态
python3 /opt/web2api/tools/changelog-from-git.py --since-commit bc73aff --insert
```

## 分类映射

| 提交前缀 | 页面分类 |
| --- | --- |
| `feat` / `feature` / `add` | 新增 |
| `fix` / `hotfix` / `security` | 修复 |
| `docs` | 公告 |
| `perf` / `refactor` / `style` / `chore` / `ci` / `build` | 优化 |
| 其它 | 更新（按优化样式显示） |

标题会去掉 Conventional Commits 前缀（如 `feat(seo): ...` → `...`），正文取 commit body 的第一段。

## 中文输出

脚本保证生成的条目是中文：

1. 先在 `tools/changelog-zh-map.json` 里按完整 subject 查找人工维护的中文标题/描述；
2. 找不到时，如果 commit subject 本身含中文，就直接用它；
3. 否则输出中文占位「功能更新（提交 xxxxxxx）」+「请为该提交补充中文说明。」，**不会把英文提交信息直接写到页面**。

所以新增功能后，推荐二选一：

- 用中文写 commit subject/body；
- 或把英文 subject 对应的中文标题/描述加到 `tools/changelog-zh-map.json`。

## 建议

- **先生成草稿再人工润色**，尤其是英文提交信息，建议改成中文标题/描述后再 `--insert`。写 commit 时把 body 第一段写成一句中文，生成质量最好。
- `--insert` 会把新条目插到第一个 `<section class="day">` 之前，并更新 `tools/changelog-state.json`；重复运行不会生成重复条目。
- 当前状态文件 `tools/changelog-state.json` 的 `last_commit` 是 `98cbab5`，即从这之后的提交才会进入下次草稿。
- 如果需要重做，直接编辑状态文件里的 `last_commit`，或用 `--since-commit` 指定起点。
