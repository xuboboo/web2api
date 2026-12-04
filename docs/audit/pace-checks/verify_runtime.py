#!/usr/bin/env python3
"""Runtime single-engine contract check with hard assertions.

Usage: W2A_BIN=/path/to/web2api.exe W2A_PASSWORD=... python3 verify_runtime.py
The binary should be built from the current HEAD (see README.md).
"""
import json, os, shutil, subprocess, time, urllib.error, urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
HERE = ROOT / "docs" / "audit" / "pace-checks"
DATA = HERE / "runtime-data"
BIN = Path(os.environ.get("W2A_BIN", str(Path(os.environ.get("TEMP", "/tmp")) / "w2a-auditfix.exe")))
PORT = 19420
BASE = "http://127.0.0.1:%d" % PORT
PASS = os.environ["W2A_PASSWORD"]

if DATA.exists(): shutil.rmtree(DATA)
DATA.mkdir(parents=True)
cfg = DATA / "cfg.yaml"
cfg.write_text("server:\n  host: 127.0.0.1\n  port: 19420\n", encoding="utf-8")
env = os.environ | {
  "WEB2API_SERVER_CONFIG_PATH": str(cfg),
  "WEB2API_PLATFORM_DATA_DIR": str(DATA),
  "WEB2API_PLATFORM_ADMIN_USERNAME": "admin",
  "WEB2API_PLATFORM_ADMIN_PASSWORD": PASS,
  "WEB2API_SECURITY_ADMIN_RATE_PER_MINUTE": "5000",
  "WEB2API_SECURITY_ADMIN_RATE_PER_IP": "5000",
  "WEB2API_SECURITY_API_RATE_PER_MINUTE": "0",
  "WEB2API_SECURITY_UNAUTH_RATE_PER_MINUTE": "0",
  "WEB2API_SECURITY_LOGIN_LOCKOUT_FAILS": "100",
  "WEB2API_APP_SAVE_LOG": "true",
}
log = (HERE / "runtime-server.log").open("w", encoding="utf-8", errors="replace")
srv = subprocess.Popen([str(BIN), "serve"], cwd=str(ROOT), env=env, stdout=log, stderr=subprocess.STDOUT)

def req(method, path, body=None, token=None, key=None, timeout=30):
  headers = {}; data = None
  if body is not None:
    data = json.dumps(body).encode(); headers["Content-Type"] = "application/json"
  if token: headers["Authorization"] = "Bearer " + token
  if key: headers["X-API-Key"] = key
  r = urllib.request.Request(BASE + path, data=data, headers=headers, method=method)
  try:
    with urllib.request.urlopen(r, timeout=timeout) as x:
      raw = x.read().decode("utf-8", "replace")
      return x.status, json.loads(raw) if raw.lstrip().startswith(("{", "[")) else raw
  except urllib.error.HTTPError as e:
    raw = e.read().decode("utf-8", "replace")
    try: return e.code, json.loads(raw)
    except Exception: return e.code, raw
  except Exception as e: return 0, str(e)

try:
  for _ in range(80):
    if req("GET", "/web-tool/health")[0] == 200: break
    time.sleep(0.5)
  else: raise AssertionError("server not ready")
  status, login = req("POST", "/web-tool/api/auth/login", {"username": "admin", "password": PASS})
  assert status == 200 and login.get("token"), "admin login failed"
  token = login["token"]
  status, keyobj = req("POST", "/web-tool/api/keys", {"name": "pace-runtime", "daily_quota": 0}, token=token)
  assert status == 200 and keyobj.get("key"), "key creation failed"
  key = keyobj["key"]
  status, engines = req("GET", "/web-tool/v1/engines", key=key)
  assert status == 200, "engines endpoint failed"
  names = [e.get("engine") for e in engines.get("engines", [])]
  assert "so360" in names, "so360 missing from engines: %s" % names
  status, out = req("POST", "/web-tool/api/playground/check",
                    {"urls": ["https://example.test/pace"], "engines": ["baidu"]}, token=token)
  assert status == 200, "single-engine baidu playground failed: %s" % out
  assert isinstance(out, dict) and "results" in out, "unexpected playground payload"
  status, out2 = req("POST", "/web-tool/v1/index/check",
                     {"urls": ["https://example.test/pace"], "engines": ["so360"]}, key=key)
  assert status == 200, "single-engine so360 api failed: %s" % out2
  print("RUNTIME_OK engines=%s" % names, flush=True)
finally:
  srv.terminate()
  try: srv.wait(timeout=10)
  except subprocess.TimeoutExpired: srv.kill()
  log.close()
