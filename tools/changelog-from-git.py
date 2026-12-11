#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""从 git commit 生成 Web2API 更新日志条目（仅 Python 标准库）。

默认只输出草稿到 stdout，不改动任何文件；确认内容后再用 --insert 写入 HTML。
写入后会更新 tools/changelog-state.json 的 last_commit，避免下次重复生成。
"""
import argparse, datetime, json, os, re, subprocess, sys

WEEKDAYS = ["周一", "周二", "周三", "周四", "周五", "周六", "周日"]
RULES = [
    (r"^(feat|feature|add)\b", "new", "新增"),
    (r"^(fix|hotfix|bugfix)\b", "fix", "修复"),
    (r"^(security)\b", "fix", "修复"),
    (r"^(docs|doc)\b", "notice", "公告"),
    (r"^(perf|refactor|style|chore|ci|build|test)\b", "improve", "优化"),
]

def git(repo, args):
    return subprocess.run(["git", "-C", repo] + args, check=True,
                          stdout=subprocess.PIPE, stderr=subprocess.PIPE).stdout.decode("utf-8", "replace")

def load_zh_map(path):
    try:
        with open(path, encoding="utf-8") as f:
            return json.load(f)
    except Exception:
        return {}

def chinese_text(s):
    return bool(re.search(r"[\u4e00-\u9fff]", s))

def classify(subject):
    for pattern, cls, label in RULES:
        if re.match(pattern, subject, re.I):
            return cls, label
    return "improve", "更新"

def clean_title(subject):
    return re.sub(r"^[A-Za-z]+(?:\([^)]*\))?!?:\s*", "", subject).strip() or subject

def clean_desc(body, fallback):
    for line in body.splitlines():
        line = line.strip()
        if line and not line.startswith("Co-authored-by:"):
            return line[:220]
    return fallback[:220]

def date_group(raw):
    d = datetime.datetime.strptime(raw[:16], "%Y-%m-%d %H:%M")
    return "%d 年 %d 月 %d 日" % (d.year, d.month, d.day), WEEKDAYS[d.weekday()], d.strftime("%H:%M")

def load_state(path):
    try:
        with open(path, encoding="utf-8") as f:
            return json.load(f)
    except Exception:
        return {}

def save_state(path, commit):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as f:
        json.dump({"last_commit": commit}, f, ensure_ascii=False, indent=2)
        f.write("\n")

def collect(repo, since, zh_map):
    fmt = "%ad%x1f%h%x1f%s%x1f%b%x1e"
    out = git(repo, ["log", "--reverse", "--date=format:%Y-%m-%d %H:%M",
                     "--pretty=format:" + fmt, since + "..HEAD"])
    groups = {}
    for record in out.split("\x1e"):
        if not record.strip():
            continue
        parts = record.strip("\n").split("\x1f")
        if len(parts) < 3:
            continue
        raw_date, sha, subject = parts[0], parts[1], parts[2]
        body = parts[3] if len(parts) > 3 else ""
        date, weekday, time = date_group(raw_date)
        cls, label = classify(subject)
        if subject in zh_map:
            title = zh_map[subject]["title"]
            desc = zh_map[subject]["desc"]
        elif chinese_text(subject):
            title = clean_title(subject)
            desc = clean_desc(body, title)
            if not chinese_text(desc):
                desc = "本次更新：" + title + "。"
        else:
            # 无中文映射时只输出中文占位，不把英文提交信息直接写到首页
            title = "功能更新（提交 " + sha[:7] + "）"
            desc = "请为该提交补充中文说明。"
        groups.setdefault(date, {"weekday": weekday, "items": []})["items"].append((time, cls, label, title, desc))
    return groups

def render(groups):
    parts = []
    for date, block in groups.items():
        y, mo, d = re.findall(r"\d+", date)[:3]
        anchor = "d%s-%02d-%02d" % (y, int(mo), int(d))
        parts.append('<section class="day" id="' + anchor + '"><div class="day-head"><h2>' + date + '</h2><span class="weekday">' + block["weekday"] + '</span></div><ul class="entries">')
        for time, cls, label, title, desc in block["items"]:
            parts.append('<li class="entry"><time class="time">' + time + '</time><span class="tag ' + cls + '">' + label + '</span><div class="entry-body"><h3>' + title + '</h3><p>' + desc + '</p></div></li>')
        parts.append("</ul></section>")
    return "\n".join(parts) + "\n"

def main():
    ap = argparse.ArgumentParser(description="从 git commit 生成更新日志草稿")
    ap.add_argument("--repo", default="/opt/web2api", help="仓库路径")
    ap.add_argument("--state", default=None, help="状态文件，默认 <repo>/tools/changelog-state.json")
    ap.add_argument("--html", default=None, help="更新日志 HTML，默认 <repo>/web/site/changelog/index.html")
    ap.add_argument("--since-commit", default=None, help="从这个提交之后开始（不含该提交）")
    ap.add_argument("--zh-map", default=None, help="英文提交到中文条目的映射文件，默认 <repo>/tools/changelog-zh-map.json")
    ap.add_argument("--insert", action="store_true", help="把草稿写入 HTML 并更新状态；默认只打印草稿")
    args = ap.parse_args()

    state_path = args.state or os.path.join(args.repo, "tools", "changelog-state.json")
    html_path = args.html or os.path.join(args.repo, "web", "site", "changelog", "index.html")
    state = load_state(state_path)
    zh_map = load_zh_map(args.zh_map or os.path.join(args.repo, "tools", "changelog-zh-map.json"))
    since = args.since_commit or state.get("last_commit")
    if not since:
        print("未记录 last_commit，请用 --since-commit 指定起点", file=sys.stderr)
        return 2

    groups = collect(args.repo, since, zh_map)
    draft = render(groups)
    if not draft.strip():
        print("没有新提交可生成")
        return 0
    if not args.insert:
        print(draft)
        return 0

    with open(html_path, encoding="utf-8") as f:
        html = f.read()
    marker = '<section class="day">'
    if marker in html:
        html = html.replace(marker, draft + marker, 1)
    else:
        html = html.replace("</main>", draft + "</main>", 1)
    with open(html_path, "w", encoding="utf-8") as f:
        f.write(html)
    save_state(state_path, git(args.repo, ["rev-parse", "HEAD"]).strip())
    print("已写入 %s（%d 天，%d 条）" % (html_path, len(groups), sum(len(g["items"]) for g in groups.values())))
    return 0

if __name__ == "__main__":
    sys.exit(main())