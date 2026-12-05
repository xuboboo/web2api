#!/usr/bin/env python3
"""Executable checks for agent-facing documentation constraints."""
import json, re, subprocess, sys
from pathlib import Path
ROOT = Path(__file__).resolve().parents[2]

TRACKED = subprocess.check_output(["git", "-C", str(ROOT), "ls-files"], text=True).splitlines()
ACTIVE = [rel for rel in TRACKED if rel.endswith(".md")]
ACTIVE += [
    "config.yaml", "skills/web2api-search/SKILL.md", "mcp/tools.go",
    "mcp/openapi.yaml", "mcp/llms.txt", "docs/internal/openapi-admin.yaml",
]
DEAD_TOKENS = ["radar.ydsdoa.cn", "mega_search", "any_search", "batch_extract"]
CONTRACT_FILES = ["README.md", "README.zh-CN.md", "docs/API.md", "docs/AGENT-README.md", "mcp/llms.txt", "mcp/openapi.yaml"]
EXEC_PREFIXES = ("tools/", "examples/", "web/", "skills/", "deploy/", "mcp/")
EXEC_SUFFIXES = (".py", ".js", ".mjs", ".ts", ".go", ".yaml", ".yml", ".md")

failures = []
for rel in ACTIVE:
    p = ROOT / rel
    if not p.exists():
        continue
    text = p.read_text(encoding="utf-8", errors="replace")
    if not rel.startswith(("docs/audit/", "docs/internal/audits/")):
        for tok in DEAD_TOKENS:
            if tok in text:
                failures.append(f"{rel}: stale agent token {tok!r}")
    for m in re.finditer(r"\[[^\]]*\]\(([^)]+)\)", text):
        target = m.group(1).split("#", 1)[0].strip()
        if not target or target.startswith(("/", "http://", "https://", "mailto:", "{{", "<")):
            continue
        resolved = (p.parent / target).resolve()
        if not resolved.exists():
            failures.append(f"{rel}: broken local link {target}")

for rel in TRACKED:
    if rel.startswith(EXEC_PREFIXES) and rel.endswith(EXEC_SUFFIXES):
        p = ROOT / rel
        if not p.exists():
            continue
        text = p.read_text(encoding="utf-8", errors="replace")
        for tok in DEAD_TOKENS:
            if tok in text:
                failures.append(f"{rel}: stale agent token {tok!r}")

skill = (ROOT / "skills/web2api-search/SKILL.md").read_text(encoding="utf-8", errors="replace")
tools_src = (ROOT / "mcp/tools.go").read_text(encoding="utf-8", errors="replace")
declared_tools = set(re.findall(r"\btool\w+\s*=\s*\"([^\"]+)\"", tools_src))
expected_tools = {"web_search", "check_indexed", "get_quota", "list_engines", "get_index_job", "cancel_index_job"}
if declared_tools != expected_tools:
    failures.append(f"mcp/tools.go tool set drift: {sorted(declared_tools)}")
for required in sorted(expected_tools):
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

# Billing / dedupe / concurrency contract checks (pre-launch audit).
public_spec = (ROOT / "mcp/openapi.yaml").read_text(encoding="utf-8", errors="replace")
admin_spec = (ROOT / "docs/internal/openapi-admin.yaml").read_text(encoding="utf-8", errors="replace")
llms = (ROOT / "mcp/llms.txt").read_text(encoding="utf-8", errors="replace")
api_doc = (ROOT / "docs/API.md").read_text(encoding="utf-8", errors="replace")
billing_sources = {"mcp/openapi.yaml": public_spec, "docs/internal/openapi-admin.yaml": admin_spec,
                   "mcp/llms.txt": llms, "docs/API.md": api_doc}
forbidden = ["重复 URL 也计入", "原始条数", "管理员,按每次成功调用计 1 单元",
             "管理员调用按每次成功调用计 1 单元",
             "`get_index_job`/`cancel_index_job`/`get_quota`/`list_engines` 按每次成功调用计 1 单元"]
for rel, text in billing_sources.items():
    for bad in forbidden:
        if bad in text:
            failures.append(f"{rel}: stale billing/dedupe wording {bad!r}")
if "max_concurrent_requests: 3" not in cfg_text:
    failures.append("config.yaml missing max_concurrent_requests: 3")
for rel in ("docs/CONFIGURATION.md", "docs/API.md", "deploy/README.md"):
    doc = (ROOT / rel).read_text(encoding="utf-8", errors="replace")
    if "max_concurrent_requests" in doc and "`3`" not in doc:
        failures.append(f"{rel}: max_concurrent_requests docs drifted from config.yaml")
for tool in sorted(expected_tools):
    if tool not in skill or tool not in public_spec:
        failures.append(f"tool {tool!r} missing from SKILL.md or public OpenAPI")

# Pre-launch UI/workflow checks.
ui_src = (ROOT / "web/admin/assets/app.js").read_text(encoding="utf-8", errors="replace")
release_wf = (ROOT / ".github/workflows/release.yml").read_text(encoding="utf-8", errors="replace")
docker_wf = (ROOT / ".github/workflows/docker.yml").read_text(encoding="utf-8", errors="replace")
integration_wf = (ROOT / ".github/workflows/integration.yml").read_text(encoding="utf-8", errors="replace")
if "setAuth(data && data.token" not in ui_src:
    failures.append("password change no longer refreshes local auth state")
if "第 1 次 10 分钟" in ui_src:
    failures.append("engine page still hardcodes global cooldown tiers")
if "Mcp-Session-Id（可选）" not in ui_src:
    failures.append("MCP session copy still claims mandatory header")
if "pgState.running && token === pgRunToken" not in ui_src or "syncStopBtn" not in ui_src:
    failures.append("parallel chain failure propagation or stop button sync missing")
if "baidu,sogou,so360" not in ui_src:
    failures.append("batch presets still lack Sogou combinations")
if "go test -race -count=1 ./..." not in release_wf:
    failures.append("release workflow lacks race gate")
if "needs: [verify-version, ci-gate]" not in docker_wf:
    failures.append("docker publish not gated on CI" )
if "pull_request:" not in integration_wf:
    failures.append("integration tests never run on PRs")

if failures:
    for f in failures:
        print("FAIL", f)
    raise SystemExit(1)
print(f"AGENT_DOC_CONTRACT_OK files={len(ACTIVE)}")
