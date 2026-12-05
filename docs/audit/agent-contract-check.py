#!/usr/bin/env python3
"""Executable checks for agent-facing documentation constraints."""
import json, re, sys
from pathlib import Path
ROOT = Path(__file__).resolve().parents[2]

ACTIVE = [
    "README.md", "README.zh-CN.md", "STATE.md", "config.yaml",
    "docs/AGENT-README.md", "docs/API.md", "docs/ARCHITECTURE.md",
    "docs/QUICKSTART.md", "docs/CONFIGURATION.md", "docs/ENVIRONMENT.md",
    "docs/ADDING_AN_ENGINE.md", "docs/CONTRIBUTING.md", "docs/TESTING.md",
    "docs/DEPLOYMENT.md", "docs/INSTALL.md", "docs/OPERATIONS.md",
    "docs/RELEASE_CHECKLIST.md", "skills/web2api-search/SKILL.md",
    "deploy/README.md", "tools/README-baidu-batch.md", "examples/README.md",
    "docs/audit/bing-rate-study.md",
    "docs/audit/csv-chinese-export.md", "docs/audit/sogou-rate-study.md",
    "docs/audit/pace-checks/README.md",
]
DEAD_TOKENS = ["radar.ydsdoa.cn", "mega_search", "any_search", "batch_extract"]
CONTRACT_FILES = ["README.md", "README.zh-CN.md", "docs/API.md", "docs/AGENT-README.md", "mcp/llms.txt", "mcp/openapi.yaml"]

failures = []
for rel in ACTIVE:
    p = ROOT / rel
    if not p.exists():
        continue
    text = p.read_text(encoding="utf-8", errors="replace")
    for tok in DEAD_TOKENS:
        if tok in text:
            failures.append(f"{rel}: stale agent token {tok!r}")
    for m in re.finditer(r"\[[^\]]*\]\(([^)]+)\)", text):
        target = m.group(1).split("#", 1)[0].strip()
        if not target or target.startswith(("http://", "https://", "mailto:", "{{", "<")):
            continue
        resolved = (p.parent / target).resolve()
        if not resolved.exists():
            failures.append(f"{rel}: broken local link {target}")

skill = (ROOT / "skills/web2api-search/SKILL.md").read_text(encoding="utf-8", errors="replace")
tools_src = (ROOT / "mcp/tools.go").read_text(encoding="utf-8", errors="replace")
for required in ["web_search", "check_indexed", "get_quota", "list_engines", "get_index_job", "cancel_index_job"]:
    if required not in skill:
        failures.append(f"skill missing required tool {required!r}")
for dead in ["mega_search", "any_search", "batch_extract", "extract", "duckduckgo", "ecosia", "yandex"]:
    if dead in skill:
        failures.append(f"skill references dead tool {dead!r}")

for rel in CONTRACT_FILES:
    p = ROOT / rel
    if not p.exists():
        continue
    text = p.read_text(encoding="utf-8", errors="replace")
    if "baidu" not in text and "百度" not in text:
        failures.append(f"{rel}: missing engine list")

quick = (ROOT / "docs/QUICKSTART.md").read_text(encoding="utf-8", errors="replace")
if "用户名 + IP" in quick:
    failures.append("docs/QUICKSTART.md: stale lockout wording")
if "units = URL 数 × 引擎数" in quick and "仅成功单元" not in quick:
    failures.append("docs/QUICKSTART.md: billing text must mention successful units")


# Executable doc↔code contract checks that replaced manual prose lists.
root_src = (ROOT / "cmd/root.go").read_text(encoding="utf-8", errors="replace")
setdefault_count = root_src.count("v.SetDefault(")
env_text = (ROOT / "docs/ENVIRONMENT.md").read_text(encoding="utf-8", errors="replace")
m = re.search(r"(\d+) 个 `v\.SetDefault", env_text)
if not m or int(m.group(1)) != setdefault_count:
    failures.append(f"ENVIRONMENT.md SetDefault count mismatch: doc={m.group(1) if m else None} code={setdefault_count}")

cfg_text = (ROOT / "config.yaml").read_text(encoding="utf-8", errors="replace")
conf_text = (ROOT / "docs/CONFIGURATION.md").read_text(encoding="utf-8", errors="replace")
if "172.20.0.1/32" in cfg_text and "172.20.0.1/32" not in conf_text:
    failures.append("CONFIGURATION.md trusted_proxies missing repo value 172.20.0.1/32")
if "trust_proxy_headers: true" in cfg_text and "| `true` | `true` | TLS 反代场景开启" in conf_text:
    failures.append("CONFIGURATION.md trust_proxy_headers repo column drifted from config.yaml")

public_spec = (ROOT / "mcp/openapi.yaml").read_text(encoding="utf-8", errors="replace")
if "serverInfo: { name: web2api, version:" in public_spec:
    failures.append("mcp/openapi.yaml hardcodes runtime version in serverInfo example")
tools_go = (ROOT / "mcp/tools.go").read_text(encoding="utf-8", errors="replace")
for token, pattern in [("limit max 100", "maximum: 100"), ("urls cap 5000", "默认 5000"), ("engines enum", "so360")]:
    if pattern not in public_spec:
        failures.append(f"mcp/openapi.yaml missing {token}")


# Current executable-contract assertions added after the last audit.
if "rate_requests: 6" not in cfg_text or "min_seconds: 30" not in cfg_text or "max_seconds: 66" not in cfg_text:
    failures.append("config.yaml missing Bing 6/min + pace 30..66 contract")
api_text = (ROOT / "docs/API.md").read_text(encoding="utf-8", errors="replace")
if "待查网址" not in api_text or "lang=en" not in api_text:
    failures.append("docs/API.md missing Chinese CSV default or lang=en compatibility note")
csv_i18n = (ROOT / "core/index_job_csv_i18n.go").read_text(encoding="utf-8", errors="replace")
if "待查网址" not in csv_i18n or "验证码/反爬拦截" not in csv_i18n:
    failures.append("CSV exporter lost Chinese headers or readable error labels")
exp_dir = ROOT / "docs/audit/agent-doc-experiment"
for name, key in (("objective-results.json", "hidden_pass"), ("stress-results.json", "stress_pass")):
    path = exp_dir / name
    if not path.exists():
        failures.append(f"missing experiment evidence {name}")
        continue
    try:
        rows = json.loads(path.read_text(encoding="utf-8"))
        if len(rows) != 9 or not all(row.get(key) for row in rows):
            failures.append(f"experiment evidence {name} does not cover 9 clean runs")
    except Exception as exc:
        failures.append(f"cannot parse experiment evidence {name}: {exc}")

if failures:
    for f in failures:
        print("FAIL", f)
    raise SystemExit(1)
print(f"AGENT_DOC_CONTRACT_OK files={len(ACTIVE)}")
