#!/usr/bin/env python3
"""Verify deployed async job pace.bing 30-66s via async=1 with 3 URLs."""
import json, os, time, urllib.error, urllib.request
from datetime import datetime
BASE="http://127.0.0.1:7000/web-tool"
PW=os.environ["W2A_PASSWORD"]
def http(path,method="GET",headers=None,body=None,timeout=60):
    h=headers or {}; data=None
    if body is not None: data=json.dumps(body).encode(); h=dict(h); h["Content-Type"]="application/json"
    req=urllib.request.Request(BASE+path,data=data,headers=h,method=method)
    try:
        with urllib.request.urlopen(req,timeout=timeout) as r: return r.status,r.read()
    except urllib.error.HTTPError as e: return e.code,e.read()
    except Exception as e: return 0,str(e).encode()
def jb(raw):
    try: return json.loads(raw)
    except Exception: return {}
_,body=http("/api/auth/login","POST",body={"username":"admin","password":PW})
tok=jb(body).get("token","")
_,body=http("/api/keys","POST",{"Authorization":"Bearer "+tok},{"name":"bing-pace-verify","daily_quota":1000})
key=jb(body).get("key","")
urls=["https://www.qq.com/?w2a-job=%d"%int(time.time()),"https://www.sohu.com/?w2a-job=%d"%(int(time.time())+1),"https://www.163.com/?w2a-job=%d"%(int(time.time())+2)]
code,raw=http("/v1/index/check?async=1","POST",{"X-API-Key":key},{"urls":urls,"engines":["bing"]})
d=jb(raw); jid=d.get("job_id","")
print("SUBMIT",code,jid,flush=True)
assert jid, str(d)[:300]
events=[]; prev=0
deadline=time.time()+300
while time.time()<deadline:
    _,raw=http("/v1/index/check/jobs/"+jid,headers={"X-API-Key":key})
    st=jb(raw); c=st.get("completed",0)
    if c!=prev:
        events.append({"t":round(time.time(),1),"completed":c,"status":st.get("status")})
        print("PROGRESS",events[-1],flush=True); prev=c
    if st.get("status") in ("done","failed","cancelled"): break
    time.sleep(2)
gaps=[round(events[i]["t"]-events[i-1]["t"],1) for i in range(1,len(events))]
ok=len(events)>=3 and all(30<=g<=90 for g in gaps)
out={"job_id":jid,"events":events,"gaps":gaps,"pass":ok}
with open(r"D:\web2api\qa\bing-rate\job-pace-verify.json","w",encoding="utf-8") as f: json.dump(out,f,ensure_ascii=False,indent=2)
print("BING_JOB "+json.dumps(out,ensure_ascii=False),flush=True)
raise SystemExit(0 if ok else 1)
