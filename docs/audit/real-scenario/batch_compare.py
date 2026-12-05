#!/usr/bin/env python3
"""Real browser batch-task audit and comparison with playground round1."""
import json, os, time, urllib.request, urllib.error
from playwright.sync_api import sync_playwright
BASE="http://127.0.0.1:7000/web-tool"
PW=os.environ["W2A_PASSWORD"]
URLS=[
 "http://www.onlinedown.net/article/10049057.html",
 "http://www.onlinedown.net/article/10049071.html",
 "http://www.onlinedown.net/article/10049058.html",
 "http://www.onlinedown.net/article/10049056.html",
 "http://www.onlinedown.net/article/10049055.html",
]
ENGINES=["baidu","bing","so360"]

def call(path,method="GET",headers=None,body=None,timeout=60):
    h=dict(headers or {}); d=None
    if body is not None:
        d=json.dumps(body).encode(); h["Content-Type"]="application/json"
    req=urllib.request.Request(BASE+path,data=d,headers=h,method=method)
    try:
        with urllib.request.urlopen(req,timeout=timeout) as r:
            return r.status,r.read()
    except urllib.error.HTTPError as e:
        return e.code,e.read()

_,raw=call("/api/auth/login","POST",body={"username":"admin","password":PW})
token=json.loads(raw)["token"]; AH={"Authorization":"Bearer "+token}
_,raw=call("/api/keys","POST",AH,{"name":"batch-audit-key","daily_quota":1000})
keyinfo=json.loads(raw); key_id=keyinfo.get("id","")

submitted={}
def on_response(resp):
    if "/api/index/check/jobs" in resp.url and resp.request.method=="POST" and resp.status in (200,201,202):
        try: submitted["payload"]=resp.json()
        except Exception: pass

with sync_playwright() as p:
    b=p.chromium.launch(headless=False,executable_path=r"C:\Program Files\Google\Chrome\Application\chrome.exe")
    pg=b.new_page()
    pg.on("response",on_response)
    try:
        pg.goto(BASE+"/console/",wait_until="domcontentloaded",timeout=30000)
        pg.fill("#login-username","admin"); pg.fill("#login-password",PW); pg.click("#login-submit")
        pg.wait_for_timeout(2500)
        pg.evaluate("location.hash='#/jobs'")
        pg.wait_for_selector("textarea[aria-label='批量 URL']",timeout=15000)
        pg.fill("textarea[aria-label='批量 URL']","\n".join(URLS))
        pg.select_option("select[aria-label='批量查询引擎']","baidu,bing,so360")
        if key_id:
            try: pg.select_option("select[aria-label='计费密钥']",key_id)
            except Exception: pass
        print("BATCH_SUBMITTING",flush=True)
        print("KEY_OPTIONS",pg.locator("select[aria-label='计费密钥'] option").count(),flush=True)
        print("PREVIEW",pg.locator("#batch-preview").inner_text(),flush=True)
        pg.click("button:has-text('提交批量任务')")
        deadline=time.time()+120
        while time.time()<deadline and "payload" not in submitted:
            time.sleep(2)
    finally:
        b.close()

if "payload" not in submitted:
    raise SystemExit("batch submit failed")
job=submitted["payload"]; jid=job.get("job_id","")
if not jid:
    _,raw=call("/api/index/check/jobs?limit=20",headers=AH)
    jobs=json.loads(raw).get("jobs",[])
    cand=[j for j in jobs if set(j.get("engines",[]))==set(ENGINES)]
    if cand:
        jid=sorted(cand,key=lambda j:j.get("created_at",""),reverse=True)[0]["job_id"]
print("BATCH_JOB",jid,flush=True)
if not jid: raise SystemExit("no batch job id")

deadline=time.time()+7200; status=None
while time.time()<deadline:
    code,raw=call("/api/index/check/jobs/"+jid,headers=AH)
    status=json.loads(raw)
    if status.get("status") in ("done","failed","cancelled"): break
    time.sleep(5)
if not status or status.get("status")!="done":
    raise SystemExit("batch job not done: "+str(status)[:300])

_,raw=call("/api/index/check/jobs/"+jid+"/results",headers=AH)
payload=json.loads(raw)
_,zh=call("/api/index/check/jobs/"+jid+"/results?format=csv",headers=AH)
_,en=call("/api/index/check/jobs/"+jid+"/results?format=csv&lang=en",headers=AH)

def normalized(out):
    err=out.get("error")
    if err:
        return {"error":err.get("code"),"indexed":None,"match":None,"matched_url":None,"total":None}
    return {"error":None,"indexed":bool(out.get("indexed")),"match":out.get("match"),
            "matched_url":out.get("matched_result_url"),"total":out.get("total_results")}

batch={}
for row in payload.get("results",[]):
    for eng,out in (row.get("engines") or {}).items():
        if eng in ENGINES:
            batch[(row.get("url"),eng)]=normalized(out)

play_path=r"D:\web2api\qa\real-scenario\playground-rounds.json"
play={}
if os.path.exists(play_path):
    data=json.load(open(play_path,encoding="utf-8"))
    for rnd in data.get("rounds",[]):
        if rnd.get("round")=="round1_5urls":
            for row in rnd.get("rows",[]):
                play[(row["url"],row["engine"])]={k:row.get(k) for k in ["error","indexed","match","matched_url","total"]}

keys=set(play)|set(batch)
diffs=[]
for k in sorted(keys):
    if play.get(k)!=batch.get(k):
        diffs.append({"key":k,"playground":play.get(k),"batch":batch.get(k)})

csv_zh=zh.decode("utf-8-sig").splitlines()[0]
csv_en=en.decode("utf-8-sig").splitlines()[0]
out={"job_id":jid,"status":status.get("status"),"completed":status.get("completed"),
     "playground_units":len(play),"batch_units":len(batch),
     "diff_count":len(diffs),"diffs":diffs,
     "csv_zh_header":csv_zh,"csv_en_header":csv_en,
     "pass":status.get("status")=="done" and len(batch)==15 and len(play)==15 and not diffs}
open(r"D:\web2api\qa\real-scenario\batch-compare.json","w",encoding="utf-8").write(json.dumps(out,ensure_ascii=False,indent=2))
print("BATCH_COMPARE",json.dumps({"pass":out["pass"],"diffs":len(diffs),"batch_units":len(batch)},ensure_ascii=False),flush=True)
raise SystemExit(0 if out["pass"] else 1)
