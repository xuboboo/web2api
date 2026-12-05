#!/usr/bin/env python3
"""Verify exported CSV headers follow the job engine, including 360 alias."""
import json, os, urllib.error, urllib.request
BASE="http://127.0.0.1:7000/web-tool"; PW=os.environ["W2A_PASSWORD"]
def call(path,method="GET",headers=None,body=None):
 h=dict(headers or {}); d=None
 if body is not None: d=json.dumps(body).encode(); h["Content-Type"]="application/json"
 req=urllib.request.Request(BASE+path,data=d,headers=h,method=method)
 try:
  with urllib.request.urlopen(req,timeout=30) as r: return r.status,r.read()
 except urllib.error.HTTPError as e: return e.code,e.read()
_,raw=call("/api/auth/login","POST",body={"username":"admin","password":PW})
tok=json.loads(raw)["token"]; H={"Authorization":"Bearer "+tok}
_,raw=call("/api/keys","POST",H,{"name":"csv-engine-verify","daily_quota":1000})
key=json.loads(raw)["key"]; KH={"X-API-Key":key}
_,raw=call("/api/index/check/jobs?limit=20",headers=H)
jobs=json.loads(raw).get("jobs",[])
def find_job(engine):
 for j in jobs:
  if engine in j.get("engines",[]) and j.get("total",0)>0:
   return j["job_id"]
 return ""
def header(jid):
 code,raw=call("/api/index/check/jobs/"+jid+"/results?format=csv",headers=H)
 if code!=200: raise RuntimeError("csv failed %s %s"%(jid,raw[:200]))
 return raw.decode("utf-8-sig").splitlines()[0]
def make_cancel_header(engine):
 code,raw=call("/v1/index/check?async=1","POST",KH,{"urls":["https://www.qq.com/"],"engines":[engine]})
 d=json.loads(raw); jid=d.get("job_id","")
 assert code==202 and jid, "submit failed "+str(raw[:200])
 call("/api/index/check/jobs/"+jid,"DELETE",H)
 return header(jid)
checks={}
for engine,label,forbidden in [
 ("baidu","百度-收录状态",["必应-","360搜索-","搜狗-"]),
 ("bing","必应-收录状态",["百度-","360搜索-","搜狗-"]),
]:
 jid=find_job(engine)
 h=header(jid) if jid else ""
 checks[engine]=bool(h) and label in h and all(x not in h for x in forbidden)
 print(engine,h,flush=True)
for engine in ["so360","360"]:
 h=make_cancel_header(engine)
 checks[engine]=("360搜索-收录状态" in h and all(x not in h for x in ["百度-","必应-","搜狗-"]))
 print(engine,h,flush=True)
out={"headers":checks,"pass":all(checks.values())}
open(r"D:\web2api\qa\csv-engine-verify\result.json","w",encoding="utf-8").write(json.dumps(out,ensure_ascii=False,indent=2))
print(json.dumps(out,ensure_ascii=False),flush=True)
raise SystemExit(0 if out["pass"] else 1)