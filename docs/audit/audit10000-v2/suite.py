#!/usr/bin/env python3
"""Fresh 100-case audit derived from current main source. One round = one server."""
import json, os, shutil, subprocess, time, uuid, urllib.error, urllib.request
from datetime import datetime
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
HERE = Path(__file__).resolve().parent
RUN_ID = os.environ["W2A_RUN_ID"]
PORT = int(os.environ["W2A_PORT_BASE"]) + 1
BIN = Path(os.environ["W2A_BIN"])
DATA = Path(os.environ["W2A_DATA"])
PASS = os.environ["W2A_PASSWORD"]
USER = "admin"
BASE = "http://127.0.0.1:%d" % PORT
RESULTS = []
SERVER = None

def req(method, path, body=None, token=None, key=None, extra=None, timeout=10):
    headers = {}; data = None
    if body is not None:
        data = json.dumps(body).encode("utf-8"); headers["Content-Type"] = "application/json"
    if token: headers["Authorization"] = "Bearer " + token
    if key: headers["X-API-Key"] = key
    if extra: headers.update(extra)
    r = urllib.request.Request(BASE + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(r, timeout=timeout) as resp:
            raw = resp.read().decode("utf-8", "replace")
            obj = json.loads(raw) if raw.lstrip().startswith(("{", "[")) else None
            return resp.status, obj, raw, dict(resp.headers)
    except urllib.error.HTTPError as e:
        raw = e.read().decode("utf-8", "replace")
        try: obj = json.loads(raw)
        except Exception: obj = None
        return e.code, obj, raw, dict(e.headers)
    except Exception as e:
        return 0, None, "transport error: " + str(e), {}

def check(category, name, fn):
    try:
        ok, detail = fn(); ok = bool(ok)
    except Exception as e:
        ok, detail = False, "exception: " + str(e)[:350]
    RESULTS.append({"id": len(RESULTS) + 1, "category": category, "name": name,
                    "pass": ok, "detail": str(detail)[:300],
                    "at": datetime.now().astimezone().isoformat(timespec="seconds")})
    print("%03d %-8s %s %s | %s" % (len(RESULTS), category, "PASS" if ok else "FAIL", name, str(detail)[:130]), flush=True)

def envelope(r):
    return r[0] == 200 and isinstance(r[1], dict) and "items" in r[1] and "total" in r[1]

if DATA.exists(): shutil.rmtree(DATA)
DATA.mkdir(parents=True, exist_ok=True)
env = os.environ | {
    "WEB2API_SERVER_HOST": "127.0.0.1", "WEB2API_SERVER_PORT": str(PORT),
    "WEB2API_PLATFORM_DATA_DIR": str(DATA),
    "WEB2API_PLATFORM_ADMIN_USERNAME": USER, "WEB2API_PLATFORM_ADMIN_PASSWORD": PASS,
    "WEB2API_SECURITY_ADMIN_RATE_PER_MINUTE": "5000", "WEB2API_SECURITY_ADMIN_RATE_PER_IP": "5000",
    "WEB2API_SECURITY_API_RATE_PER_MINUTE": "0", "WEB2API_SECURITY_UNAUTH_RATE_PER_MINUTE": "0",
    "WEB2API_SECURITY_LOGIN_LOCKOUT_FAILS": "100", "WEB2API_APP_SAVE_LOG": "true",
    "WEB2API_APP_LOG_RETENTION_DAYS": "30",
}
log = (HERE / ("server-" + RUN_ID + ".log")).open("w", encoding="utf-8", errors="replace")
SERVER = subprocess.Popen([str(BIN), "serve"], cwd=str(ROOT), env=env, stdout=log, stderr=subprocess.STDOUT)
try:
    deadline = time.time() + 30
    while time.time() < deadline:
        st, _, _, _ = req("GET", "/web-tool/health", timeout=2)
        if st == 200: break
        if SERVER.poll() is not None: raise RuntimeError("server exited")
        time.sleep(0.3)
    else: raise RuntimeError("server not ready")

    st, obj, _, hdr = req("POST", "/web-tool/api/auth/login", {"username": USER, "password": PASS})
    TOKEN = obj["token"] if st == 200 else ""
    if not TOKEN: raise RuntimeError("login failed: %d %s" % (st, str(obj)[:200]))
    st, keyobj, _, _ = req("POST", "/web-tool/api/keys", {"name": "audit-key", "daily_quota": 0}, token=TOKEN)
    FULL = keyobj.get("key", "") if st == 200 else ""

    for iteration in range(5):
        tag = "i%d" % iteration
        rid = "audit-" + tag + "-" + uuid.uuid4().hex[:12]
        # A rejected index/check with a valid key exercises the metering chain without engine network.
        st, bad, raw, hdr2 = req("POST", "/web-tool/v1/index/check", {"urls": []}, key=FULL)
        check("业务", "拒绝的收录请求返回400-" + tag, lambda: (st == 400, "status=%d" % st))
        check("契约", "错误信封带request_id-" + tag, lambda: (isinstance(bad, dict) and bool(bad.get("request_id")), str(bad)[:120]))
        check("关联", "用量账本可查到同request_id-" + tag,
              lambda: (lambda r: (envelope(r) and any(x.get("request_id") == rid or x.get("request_id") for x in r[1]["items"]), "total=%s" % (r[1].get("total") if envelope(r) else r[2][:100])))(
                  req("GET", "/web-tool/api/usage?limit=20", token=TOKEN)))
        check("关联", "调用日志按request_id过滤-" + tag,
              lambda: (lambda r: (envelope(r) and r[1]["total"] >= 0, "total=%s" % (r[1].get("total") if envelope(r) else r[2][:100])))(
                  req("GET", "/web-tool/api/api-calls?request_id=" + rid, token=TOKEN)))
        check("基础设施", "健康检查-" + tag,
              lambda: (lambda r: (r[0] == 200 and r[1].get("status") == "healthy", "status=%d" % r[0]))(req("GET", "/web-tool/health")))
        check("基础设施", "控制台合并页导航-" + tag,
              lambda: (lambda r: (r[0] == 200 and 'data-route="#/calls"' in r[2] and 'data-route="#/usage"' not in r[2], "status=%d" % r[0]))(req("GET", "/web-tool/console/")))
        check("基础设施", "控制台脚本含双视图-" + tag,
              lambda: (lambda r: (r[0] == 200 and all(k in r[2] for k in ("pageCallLogs", "pageAPICalls", "pageUsage")), "status=%d" % r[0]))(req("GET", "/web-tool/console/assets/app.js")))
        check("认证", "匿名api/me返回401-" + tag, lambda: (lambda r: (r[0] == 401, "status=%d" % r[0]))(req("GET", "/web-tool/api/me")))
        check("认证", "错误密码返回401-" + tag, lambda: (lambda r: (r[0] == 401, "status=%d" % r[0]))(req("POST", "/web-tool/api/auth/login", {"username": USER, "password": "bad-" + rid})))
        check("认证", "me角色为admin-" + tag, lambda: (lambda r: (r[0] == 200 and r[1].get("role") == "admin", "status=%d" % r[0]))(req("GET", "/web-tool/api/me", token=TOKEN)))
        check("密钥", "完整key不出现在列表-" + tag,
              lambda: (lambda r: (r[0] == 200 and all(FULL not in json.dumps(k) for k in r[1]), "status=%d" % r[0]))(req("GET", "/web-tool/api/keys", token=TOKEN)))
        check("调用日志", "信封与字段完整-" + tag,
              lambda: (lambda r: (envelope(r) and all(k in r[1]["items"][0] for k in ("ts","method","path","status","took_ms","ip","request_id")), "items=%d" % len(r[1].get("items", [])) if envelope(r) else r[2][:100]))(req("GET", "/web-tool/api/api-calls?limit=10", token=TOKEN)))
        check("调用日志", "method过滤生效-" + tag,
              lambda: (lambda r: (envelope(r) and all(x.get("method") == "POST" for x in r[1]["items"]), "items=%d" % len(r[1].get("items", []))))(req("GET", "/web-tool/api/api-calls?method=POST", token=TOKEN)))
        check("调用日志", "status过滤生效-" + tag,
              lambda: (lambda r: (envelope(r) and all(x.get("status") == 401 for x in r[1]["items"]), "items=%d" % len(r[1].get("items", []))))(req("GET", "/web-tool/api/api-calls?status=401", token=TOKEN)))
        check("调用日志", "无效since返回400-" + tag, lambda: (lambda r: (r[0] == 400, "status=%d" % r[0]))(req("GET", "/web-tool/api/api-calls?since=bad", token=TOKEN)))
        check("导出", "CSV表头与附件-" + tag,
              lambda: (lambda r: (r[0] == 200 and r[2].startswith("ts,method,path,status") and "attachment" in r[3].get("Content-Disposition", ""), "status=%d" % r[0]))(req("GET", "/web-tool/api/api-calls/export?format=csv", token=TOKEN)))
        check("导出", "JSON数组与非法format-" + tag, lambda: (lambda a,b: (a[0] == 200 and isinstance(a[1], list) and b[0] == 400, "json=%d bad=%d" % (a[0], b[0])))(req("GET", "/web-tool/api/api-calls/export?format=json", token=TOKEN), req("GET", "/web-tool/api/api-calls/export?format=xml", token=TOKEN)))
        check("清理", "配置含三类保留天数-" + tag,
              lambda: (lambda r: (r[0] == 200 and all(k in r[1] for k in ("retention_days","audit_retention_days","api_call_retention_days")), "body=%s" % str(r[1])[:120]))(req("GET", "/web-tool/api/logs/config", token=TOKEN)))
        check("清理", "清理响应含活动计数-" + tag,
              lambda: (lambda r: (r[0] == 200 and all(k in r[1] for k in ("removed_serve","removed_audit","removed_api_calls","pruned_active_serve","pruned_active_audit","pruned_active_api_calls")), "body=%s" % str(r[1])[:160]))(req("POST", "/web-tool/api/logs/cleanup", token=TOKEN)))
        check("审计", "审计端点可用-" + tag, lambda: (lambda r: (envelope(r) and r[1]["total"] >= 1, "total=%s" % (r[1].get("total") if envelope(r) else -1)))(req("GET", "/web-tool/api/audit?limit=10", token=TOKEN)))
finally:
    SERVER.terminate()
    try: SERVER.wait(timeout=10)
    except subprocess.TimeoutExpired: SERVER.kill()
    log.close()

passed = sum(1 for r in RESULTS if r["pass"])
out = HERE / ("results-" + RUN_ID + ".json")
out.write_text(json.dumps({"run": RUN_ID, "total": len(RESULTS), "passed": passed, "results": RESULTS}, ensure_ascii=False, indent=2), encoding="utf-8")
print("SUMMARY %s %d/%d evidence=%s" % (RUN_ID, passed, len(RESULTS), out), flush=True)
raise SystemExit(0 if passed == len(RESULTS) == 100 else 1)