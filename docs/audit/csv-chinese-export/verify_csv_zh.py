#!/usr/bin/env python3
import json, os, urllib.request
BASE="http://127.0.0.1:7000/web-tool"
PW=os.environ["W2A_PASSWORD"]
def call(path, method="GET", headers=None, body=None):
    h=dict(headers or {}); d=None
    if body is not None:
        d=json.dumps(body).encode(); h["Content-Type"]="application/json"
    req=urllib.request.Request(BASE+path, data=d, headers=h, method=method)
    with urllib.request.urlopen(req, timeout=30) as r:
        return r.status, r.read()
d=json.loads(call("/api/auth/login","POST",body={"username":"admin","password":PW})[1])
tok=d["token"]; AH={"Authorization":"Bearer "+tok}
jobs=json.loads(call("/api/index/check/jobs?limit=10",headers=AH)[1])
job=next((j for j in jobs.get("jobs",[]) if j.get("status")=="done" and j.get("total",0)>0), None)
if not job: raise SystemExit("no completed job")
jid=job["job_id"]
k=json.loads(call("/api/keys","POST",AH,{"name":"csv-zh-verify","daily_quota":1000})[1])["key"]
KH={"X-API-Key":k}
try:
    _,zh=call("/api/index/check/jobs/"+jid+"/results?format=csv",headers=AH)
except Exception as e:
    print("ZH_ERR",jid,repr(e),flush=True); raise
_,en=call("/api/index/check/jobs/"+jid+"/results?format=csv&lang=en",headers=AH)
open(r"D:\web2api\qa\csv-zh-verify.csv","wb").write(zh)
open(r"D:\web2api\qa\csv-en-raw.csv","wb").write(en)
zh_text=zh.decode("utf-8-sig"); en_text=en.decode("utf-8-sig")
header=zh_text.splitlines()[0]; raw_header=en_text.splitlines()[0]
bom=bytes([0xEF,0xBB,0xBF])
checks=[
  ("bom", zh.startswith(bom)),
  ("zh headers", "待查网址" in header and "收录状态" in header and "匹配方式" in header and "错误" in header),
  ("no raw header in zh", "url,bing_indexed" not in header),
  ("raw header preserved", "url,bing_indexed" in raw_header),
  ("zh indexed value", "已收录" in zh_text or "未收录" in zh_text),
  ("zh match value", "精确匹配" in zh_text or "无" in zh_text),
]
ok=all(v for _,v in checks)
out={"job_id":jid,"total":job.get("total"),"zh_header":header,"raw_header":raw_header,
     "zh_bytes":len(zh),"raw_bytes":len(en),"checks":checks,"pass":ok}
open(r"D:\web2api\qa\csv-verify-result.json","w",encoding="utf-8").write(json.dumps(out,ensure_ascii=False,indent=2))
print(json.dumps(out,ensure_ascii=False),flush=True)
raise SystemExit(0 if ok else 1)