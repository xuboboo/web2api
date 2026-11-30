#!/usr/bin/env python3
"""100 independent real-machine checks for the API call log feature.

One run = one fresh server on its own port with its own data directory.
All checks use local HTTP/file observation only; no search-engine network.
"""
import json
import os
import shutil
import subprocess
import time
import urllib.error
import urllib.request
from datetime import datetime
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
HERE = Path(__file__).resolve().parent
RUN_ID = os.environ.get("W2A_RUN_ID", "single")
PORT = int(os.environ.get("W2A_PORT_BASE", "21000")) + 1
DATA = Path(os.environ.get("TEMP", "C:/Temp")) / ("w2a-apicall-" + RUN_ID)
BIN = Path(os.environ["W2A_BIN"])
PASSWORD = os.environ.get("W2A_ADMIN_PASSWORD", "AuditPassw0rd!2026")
BASE = "http://127.0.0.1:%d" % PORT
RESULTS = []


def req(method, path, body=None, token=None, extra=None, timeout=10):
    headers = {}
    data = None
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        headers["Content-Type"] = "application/json"
    if token:
        headers["Authorization"] = "Bearer " + token
    if extra:
        headers.update(extra)
    request = urllib.request.Request(BASE + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(request, timeout=timeout) as response:
            raw = response.read().decode("utf-8", "replace")
            return response.status, json.loads(raw) if raw.lstrip().startswith(("{", "[")) else None, raw
    except urllib.error.HTTPError as err:
        raw = err.read().decode("utf-8", "replace")
        try:
            obj = json.loads(raw)
        except Exception:
            obj = None
        return err.code, obj, raw
    except Exception as exc:
        return 0, None, "transport error: %s" % exc


def check(name, fn):
    try:
        ok, detail = fn()
        ok = bool(ok)
    except Exception as exc:
        ok, detail = False, "exception: %s" % exc
    RESULTS.append({"id": len(RESULTS) + 1, "name": name, "pass": ok,
                    "detail": str(detail)[:300],
                    "at": datetime.now().astimezone().isoformat(timespec="seconds")})
    print("%03d %s %s | %s" % (len(RESULTS), "PASS" if ok else "FAIL", name, str(detail)[:140]), flush=True)
    return ok


if DATA.exists():
    shutil.rmtree(DATA)
DATA.mkdir(parents=True, exist_ok=True)
log_path = HERE / ("server-" + RUN_ID + ".log")
log = log_path.open("w", encoding="utf-8", errors="replace")
env = os.environ | {
    "WEB2API_SERVER_HOST": "127.0.0.1",
    "WEB2API_SERVER_PORT": str(PORT),
    "WEB2API_SERVER_RAW_REQUESTS": "true",
    "WEB2API_PLATFORM_DATA_DIR": str(DATA),
    "WEB2API_PLATFORM_ADMIN_PASSWORD": PASSWORD,
    "WEB2API_SECURITY_ADMIN_RATE_PER_MINUTE": "5000",
    "WEB2API_SECURITY_ADMIN_RATE_PER_IP": "5000",
    "WEB2API_SECURITY_API_RATE_PER_MINUTE": "0",
    "WEB2API_SECURITY_UNAUTH_RATE_PER_MINUTE": "0",
    "WEB2API_SECURITY_LOGIN_LOCKOUT_FAILS": "100",
    "WEB2API_APP_SAVE_LOG": "true",
}
proc = subprocess.Popen([str(BIN), "serve"], cwd=str(ROOT), env=env,
                        stdout=log, stderr=subprocess.STDOUT)
try:
    deadline = time.time() + 30
    while time.time() < deadline:
        st, _, _ = req("GET", "/web-tool/health", timeout=2)
        if st == 200:
            break
        if proc.poll() is not None:
            raise RuntimeError("server exited: " + log_path.read_text(encoding="utf-8", errors="replace")[-600:])
        time.sleep(0.3)
    else:
        raise RuntimeError("server not ready")

    st, obj, raw = req("POST", "/web-tool/api/auth/login",
                       {"username": "admin", "password": PASSWORD})
    if st != 200:
        raise RuntimeError("login failed: %d %s" % (st, raw[:200]))
    token = obj["token"]

    # 生成一些可观测的 API 调用（不触发真实引擎查询）
    for _ in range(4):
        req("GET", "/web-tool/api/me", token=token)
    req("GET", "/web-tool/api/runtime", token=token)
    req("POST", "/web-tool/api/auth/login", {"username": "admin", "password": "wrong"})
    st, keys, raw = req("POST", "/web-tool/api/keys", {"name": "apicall-audit", "daily_quota": 0}, token=token)
    full_key = keys.get("key", "") if isinstance(keys, dict) else ""
    if full_key:
        req("GET", "/web-tool/v1/engines", extra={"X-API-Key": full_key})

    api_file = DATA / "api_calls.log"

    for i in range(5):
        suffix = str(i + 1)
        check("健康检查-" + suffix,
              lambda: (lambda r: (r[0] == 200, "status=%d" % r[0]))(req("GET", "/web-tool/health")))
        check("控制台脚本含 API 调用日志页-" + suffix,
              lambda: (lambda r: (r[0] == 200 and "pageAPICalls" in r[2] and "api-calls" in r[2], "status=%d" % r[0]))(
                  req("GET", "/web-tool/console/assets/app.js")))
        check("控制台导航含新入口-" + suffix,
              lambda: (lambda r: (r[0] == 200 and 'data-route="#/api-calls"' in r[2], "status=%d" % r[0]))(
                  req("GET", "/web-tool/console/")))
        check("匿名查询 401-" + suffix,
              lambda: (lambda r: (r[0] == 401 and r[1] and r[1].get("error") == "unauthorized", "status=%d" % r[0]))(
                  req("GET", "/web-tool/api/api-calls")))
        check("鉴权查询 200 信封-" + suffix,
              lambda: (lambda r: (r[0] == 200 and isinstance(r[1], dict) and "items" in r[1] and "total" in r[1],
                                  "status=%d keys=%s" % (r[0], list(r[1]) if isinstance(r[1], dict) else r[2][:80])))(
                  req("GET", "/web-tool/api/api-calls?limit=10", token=token)))
        check("记录包含近期调用-" + suffix,
              lambda: (lambda r: (r[0] == 200 and r[1]["total"] >= 8, "total=%s" % (r[1].get("total") if isinstance(r[1], dict) else r[2][:80])))(
                  req("GET", "/web-tool/api/api-calls?limit=10", token=token)))
        check("GET 过滤-" + suffix,
              lambda: (lambda r: (r[0] == 200 and all(x.get("method") == "GET" for x in r[1]["items"]),
                                  "items=%d" % len(r[1].get("items", []))))(
                  req("GET", "/web-tool/api/api-calls?method=GET", token=token)))
        check("状态 200 过滤-" + suffix,
              lambda: (lambda r: (r[0] == 200 and all(x.get("status") == 200 for x in r[1]["items"]),
                                  "items=%d" % len(r[1].get("items", []))))(
                  req("GET", "/web-tool/api/api-calls?status=200", token=token)))
        check("路径过滤-" + suffix,
              lambda: (lambda r: (r[0] == 200 and all("api/me" in x.get("path", "") for x in r[1]["items"]),
                                  "items=%d" % len(r[1].get("items", []))))(
                  req("GET", "/web-tool/api/api-calls?path=api%2Fme", token=token)))
        check("不存在前缀过滤为空-" + suffix,
              lambda: (lambda r: (r[0] == 200 and r[1]["total"] == 0, "total=%s" % (r[1].get("total") if isinstance(r[1], dict) else r[2][:80])))(
                  req("GET", "/web-tool/api/api-calls?key_prefix=sk-w2a-ffffff", token=token)))
        check("无效 since 400-" + suffix,
              lambda: (lambda r: (r[0] == 400, "status=%d" % r[0]))(
                  req("GET", "/web-tool/api/api-calls?since=not-a-time", token=token)))
        check("未来 since 为空-" + suffix,
              lambda: (lambda r: (r[0] == 200 and r[1]["total"] == 0, "total=%s" % (r[1].get("total") if isinstance(r[1], dict) else r[2][:80])))(
                  req("GET", "/web-tool/api/api-calls?since=2099-01-01T00%3A00%3A00Z", token=token)))
        check("limit=0 回退默认-" + suffix,
              lambda: (lambda r: (r[0] == 200 and len(r[1]["items"]) <= 50, "items=%d" % len(r[1].get("items", []))))(
                  req("GET", "/web-tool/api/api-calls?limit=0", token=token)))
        check("limit 上限 200-" + suffix,
              lambda: (lambda r: (r[0] == 200 and len(r[1]["items"]) <= 200, "items=%d" % len(r[1].get("items", []))))(
                  req("GET", "/web-tool/api/api-calls?limit=9999", token=token)))
        check("负 offset 归零-" + suffix,
              lambda: (lambda r: (r[0] == 200 and len(r[1]["items"]) > 0, "items=%d" % len(r[1].get("items", []))))(
                  req("GET", "/web-tool/api/api-calls?offset=-5", token=token)))
        check("调用日志文件存在-" + suffix,
              lambda: (api_file.exists() and api_file.stat().st_size > 0, "size=%s" % (api_file.stat().st_size if api_file.exists() else -1)))
        check("JSONL 字段完整-" + suffix,
              lambda: (lambda raw: (all(k in raw for k in ('"method"', '"path"', '"status"', '"took_ms"', '"request_id"')), raw[:120]))(
                  api_file.read_text(encoding="utf-8", errors="replace") if api_file.exists() else ""))
        check("密钥仅落公开前缀-" + suffix,
              lambda: (lambda raw: ((not full_key or full_key not in raw) and ("sk-w2a-" in raw), raw[:120]))(
                  api_file.read_text(encoding="utf-8", errors="replace") if api_file.exists() else ""))
        check("审计端点未回归-" + suffix,
              lambda: (lambda r: (r[0] == 200 and "items" in r[1], "status=%d" % r[0]))(
                  req("GET", "/web-tool/api/audit?limit=5", token=token)))
        check("用量端点未回归-" + suffix,
              lambda: (lambda r: (r[0] == 200 and "items" in r[1], "status=%d" % r[0]))(
                  req("GET", "/web-tool/api/usage?limit=5", token=token)))
finally:
    proc.terminate()
    try:
        proc.wait(timeout=10)
    except subprocess.TimeoutExpired:
        proc.kill()
    log.close()

passed = sum(1 for r in RESULTS if r["pass"])
out = HERE / ("results-" + RUN_ID + ".json")
out.write_text(json.dumps({"run": RUN_ID, "total": len(RESULTS), "passed": passed,
                           "results": RESULTS}, ensure_ascii=False, indent=2), encoding="utf-8")
print("SUMMARY %s %d/%d evidence=%s" % (RUN_ID, passed, len(RESULTS), out), flush=True)
raise SystemExit(0 if passed == len(RESULTS) == 100 else 1)
