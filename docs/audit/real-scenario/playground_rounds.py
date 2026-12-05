#!/usr/bin/env python3
"""Real browser audit: two playground rounds with baidu+so360+bing."""
import json, os, time
from playwright.sync_api import sync_playwright
BASE="http://127.0.0.1:7000/web-tool"
PW=os.environ["W2A_PASSWORD"]
ENGINES={"baidu","so360","bing"}
ROUND1=[
 "http://www.onlinedown.net/article/10049057.html",
 "http://www.onlinedown.net/article/10049071.html",
 "http://www.onlinedown.net/article/10049058.html",
 "http://www.onlinedown.net/article/10049056.html",
 "http://www.onlinedown.net/article/10049055.html",
]
ROUND2=["https://www.qq.com/","https://www.163.com/","https://www.sina.com.cn/"]
responses=[]; browser_errors=[]

def on_response(resp):
    if "/api/playground/check" not in resp.url:
        return
    try:
        data=resp.json()
    except Exception:
        return
    try:
        body=json.loads(resp.request.post_data or "{}")
    except Exception:
        body={}
    responses.append({"url":resp.url,"status":resp.status,"body":body,"data":data,"at":time.time()})

def normalized(out):
    err=out.get("error")
    if err:
        return {"error":err.get("code"),"indexed":None,"match":None,"matched_url":None,"total":None}
    return {"error":None,"indexed":bool(out.get("indexed")),"match":out.get("match"),
            "matched_url":out.get("matched_result_url"),"total":out.get("total_results")}

def collect(expected_urls):
    merged={}
    for r in responses:
        for row in (r["data"].get("results") or []):
            u=row.get("url")
            if u not in expected_urls:
                continue
            for eng,out in (row.get("engines") or {}).items():
                if eng in ENGINES:
                    merged[(u,eng)]=normalized(out)
    return merged

def run_round(pg, name, urls):
    responses.clear()
    pg.goto(BASE+"/console/",wait_until="domcontentloaded",timeout=30000)
    pg.fill("#login-username","admin"); pg.fill("#login-password",PW); pg.click("#login-submit")
    pg.wait_for_timeout(2500)
    if pg.evaluate("location.hash") != "#/overview":
        raise RuntimeError("login failed: "+pg.evaluate("location.hash"))
    pg.evaluate("location.hash='#/playground'")
    pg.wait_for_selector(".pg-textarea",timeout=15000)
    pg.locator(".pg-checks input[type=checkbox]").evaluate_all("els=>els.forEach(e=>e.checked=false)")
    for eng in ["baidu","so360","bing"]:
        pg.locator(".pg-checks input[value='"+eng+"']").evaluate("e=>{e.checked=true;e.dispatchEvent(new Event('change',{bubbles:true}))}")
    pg.fill(".pg-textarea","\n".join(urls))
    checked=pg.locator(".pg-checks input[type=checkbox]:checked").evaluate_all("els=>els.map(e=>e.value)")
    print("ROUND_START",name,"checked",checked,"urls",len(urls),flush=True)
    start=time.time(); pg.click("button:has-text('开始检测')")
    expected=len(urls)*len(ENGINES)
    deadline=time.time()+5400
    last_change=time.time(); last_got=0; last_log=0
    while time.time()<deadline:
        now=time.time(); got=len(collect(urls))
        if got!=last_got or len(responses)!=last_log:
            last_change=now; last_got=got; last_log=len(responses)
            print("PROGRESS",name,"units",got,"/",expected,"chunks",len(responses),flush=True)
        if got>=expected:
            break
        if now-last_change>900:
            print("STALLED",name,"units",got,"chunks",len(responses),flush=True)
            break
        time.sleep(5)
    pg.wait_for_timeout(3000)
    merged=collect(urls)
    rows=[]
    for u in urls:
        for eng in ["baidu","so360","bing"]:
            v=merged.get((u,eng),{"error":"MISSING","indexed":None,"match":None,"matched_url":None,"total":None})
            rows.append({"url":u,"engine":eng,**v})
    out={"round":name,"urls":urls,"checked":checked,"expected_units":expected,
         "collected_units":len(merged),"wall_s":round(time.time()-start,1),
         "chunks":len(responses),"rows":rows,
         "pass":len(merged)==expected and all(r["error"]!="MISSING" for r in rows)}
    summary={"pass":out["pass"],"collected":len(merged),"expected":expected,"chunks":len(responses),"wall_s":out["wall_s"]}
    missing=[{"url":u,"engine":e} for u in urls for e in ["baidu","so360","bing"] if (u,e) not in merged]
    print("MISSING",name,json.dumps(missing,ensure_ascii=False),flush=True)
    print("STATUSES",name,json.dumps([r["status"] for r in responses],ensure_ascii=False),flush=True)
    print("ROUND_DONE",name,json.dumps(summary,ensure_ascii=False),flush=True)
    return out

with sync_playwright() as p:
    b=p.chromium.launch(headless=False,executable_path=r"C:\Program Files\Google\Chrome\Application\chrome.exe")
    pg=b.new_page()
    pg.on("response",on_response)
    pg.on("pageerror",lambda e: browser_errors.append(str(e)[:300]))
    try:
        r1=run_round(pg,"round1_5urls",ROUND1)
        r2=run_round(pg,"round2_3urls",ROUND2)
    finally:
        b.close()
out={"rounds":[r1,r2],"browser_errors":browser_errors}
open(r"D:\web2api\qa\real-scenario\playground-rounds.json","w",encoding="utf-8").write(json.dumps(out,ensure_ascii=False,indent=2))
print("ALL_DONE",json.dumps({"r1":r1["pass"],"r2":r2["pass"],"errors":len(browser_errors)},ensure_ascii=False),flush=True)
raise SystemExit(0 if r1["pass"] and r2["pass"] else 1)
