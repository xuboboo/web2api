#!/usr/bin/env python3
"""Serial-only Bing frequency probe: one URL/request, no concurrency, no proxy.

Adapted from the proven 360 serial probe. A tier is clean only when API captcha,
HTTP 503 cooldown, server-log captcha/cooldown and degraded metric are all zero.
"""
import json, os, shutil, subprocess, sys, time, urllib.error, urllib.request
from datetime import datetime

ROOT = r"D:\web2api"
HERE = ROOT + r"\qa\bing-rate"
EXE = r"C:\Users\豆豆\AppData\Local\Temp\w2a-final-head.exe"
BASE = "http://127.0.0.1:7088"
PW = os.environ["W2A_PASSWORD"]
BROWSER = r"C:\Program Files\Google\Chrome\Application\chrome.exe"
RATE = int(sys.argv[1]); COUNT = int(sys.argv[2]); TAG = sys.argv[3]
BURST = int(sys.argv[4]) if len(sys.argv) > 4 else 1
BATCH = int(sys.argv[5]) if len(sys.argv) > 5 else 1
GAP = float(sys.argv[6]) if len(sys.argv) > 6 else -1
INTERVAL = GAP if GAP >= 0 else (60.0 / RATE if RATE > 0 else 0.0)
DEPLOY = HERE + r"\deploy-" + TAG
LOG = DEPLOY + r"\server.log"
URLS = [
 "https://www.qq.com/","https://www.baidu.com/","https://www.sohu.com/","https://www.163.com/",
 "https://www.sina.com.cn/","https://www.jd.com/","https://www.taobao.com/","https://www.zhihu.com/",
 "https://www.bilibili.com/","https://www.weibo.com/","https://news.qq.com/","https://www.toutiao.com/",
 "https://www.xinhuanet.com/","https://www.people.com.cn/","https://www.cctv.com/","https://www.ifeng.com/",
 "https://www.36kr.com/","https://www.cnbeta.com.tw/","https://www.oschina.net/","https://www.csdn.net/",
]

def http(path, method="GET", headers=None, body=None, timeout=180):
    h = headers or {}
    data = json.dumps(body).encode() if body is not None else None
    if data: h = dict(h); h["Content-Type"]="application/json"
    req = urllib.request.Request(BASE+path, data=data, headers=h, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return r.status, r.read()
    except urllib.error.HTTPError as e:
        return e.code, e.read()
    except Exception as e:
        return 0, str(e).encode()

def jb(raw):
    try: return json.loads(raw)
    except Exception: return {}

if os.path.isdir(DEPLOY): shutil.rmtree(DEPLOY, ignore_errors=True)
os.makedirs(DEPLOY, exist_ok=True)
env = {k:v for k,v in os.environ.items() if k.upper() not in ("NO_PROXY","HTTPS_PROXY","HTTP_PROXY","ALL_PROXY")}
env.update({"WEB2API_SERVER_HOST":"127.0.0.1","WEB2API_SERVER_PORT":"7088",
 "WEB2API_PLATFORM_DATA_DIR":DEPLOY+r"\data","WEB2API_PLATFORM_ADMIN_PASSWORD":PW,
 "WEB2API_APP_BROWSER_PATH":BROWSER,"WEB2API_BING_RATE_REQUESTS":str(RATE),
 "WEB2API_BING_RATE_BURST":str(BURST),"WEB2API_APP_MAX_CONCURRENT_REQUESTS":"1",
 "WEB2API_APP_SAVE_LOG":"true"})
log = open(LOG,"w",encoding="utf-8",errors="replace")
srv = subprocess.Popen([EXE,"serve"],cwd=ROOT,env=env,stdout=log,stderr=subprocess.STDOUT)
try:
    for _ in range(80):
        if http("/web-tool/health")[0]==200: break
        if srv.poll() is not None: raise RuntimeError("server exited")
        time.sleep(0.5)
    else: raise RuntimeError("server not ready")
    _, body = http("/web-tool/api/auth/login","POST",body={"username":"admin","password":PW})
    token = jb(body).get("token","")
    _, body = http("/web-tool/api/keys","POST",{"Authorization":"Bearer "+token},{"name":"bing-"+TAG,"daily_quota":1000})
    key = jb(body).get("key","")
    if not key: raise RuntimeError("key failed")
    KH={"X-API-Key":key}
    rows=[]; start=time.time(); challenge=False
    for i in range(COUNT):
        target=start+i*INTERVAL
        if time.time()<target: time.sleep(target-time.time())
        batch=[URLS[(i*BATCH+j)%len(URLS)] for j in range(BATCH)]
        url="+".join(batch)
        t0=time.time(); code,raw=http("/web-tool/v1/index/check","POST",KH,{"urls":batch,"engines":["bing"]})
        took=round(time.time()-t0,1); d=jb(raw)
        unit=((d.get("results") or [{}])[0].get("engines") or {}).get("bing",{})
        err=unit.get("error") or {}
        err_code=err.get("code") if isinstance(err,dict) else None
        if code!=200 and isinstance(d,dict): err_code=err_code or d.get("error")
        row={"i":i,"t":datetime.now().strftime("%H:%M:%S"),"url":url,"batch":BATCH,"code":code,
             "took":took,"indexed":unit.get("indexed"),"err":err_code,
             "cache":(d.get("meta") or {}).get("cache")}
        rows.append(row)
        print(f"{row['t']} #{i:02d} {code} {took}s idx={row['indexed']} err={err_code}",flush=True)
        if err_code in ("captcha_detected","blocked") or code in (429,503):
            challenge=True; break
    wall=time.time()-start
    lines=open(LOG,encoding="utf-8",errors="replace").read().splitlines()
    capt=[x for x in lines if "captcha detected" in x.lower()]
    cool=[x for x in lines if "cooldown" in x.lower()]
    deg=[x for x in lines if "degraded" in x.lower()]
    _, metraw = http("/web-tool/metrics")
    metlines=[x for x in metraw.decode("utf-8","replace").splitlines() if x.startswith("engine_degraded_total{")]
    bad_metric=[x for x in metlines if not x.endswith(" 0")]
    api_capt=sum(1 for r in rows if r["err"] in ("captcha_detected","blocked"))
    api_503=sum(1 for r in rows if r["code"] in (429,503))
    eff=round(len(rows)*BATCH/wall*60,1) if wall else 0
    summary={"tag":TAG,"rate_config":RATE,"burst":BURST,"batch":BATCH,"count":len(rows),"units":len(rows)*BATCH,
      "wall_s":round(wall,1),"effective_rate":eff,"api_captcha":api_capt,"api_429_503":api_503,
      "log_captcha":len(capt),"log_cooldown":len(cool),"log_degraded":len(deg),"bad_metric":bad_metric,
      "clean":api_capt==0 and api_503==0 and not capt and not cool and not bad_metric,
      "captcha_lines":capt[-5:],"rows":rows}
    with open(HERE+("\\bing-"+TAG+".json"),"w",encoding="utf-8") as f:
        json.dump(summary,f,ensure_ascii=False,indent=2)
    print(f"== {TAG} rate={RATE} burst={BURST} eff={eff}/min clean={summary['clean']} "
          f"api_capt={api_capt} api_503={api_503} log_capt={len(capt)} log_cool={len(cool)}",flush=True)
finally:
    srv.terminate()
    try: srv.wait(timeout=20)
    except subprocess.TimeoutExpired: srv.kill()
    log.close()
