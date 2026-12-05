#!/usr/bin/env python3
"""Verify deployed online-debug UI pacing via sequential response waits."""
import json, os, time
from playwright.sync_api import sync_playwright
BASE="http://127.0.0.1:7000/web-tool"
PW=os.environ["W2A_PASSWORD"]
rows=[]
with sync_playwright() as p:
    b=p.chromium.launch(headless=True,executable_path=r"C:\Program Files\Google\Chrome\Application\chrome.exe")
    pg=b.new_page()
    pg.goto(BASE+"/console/",wait_until="domcontentloaded",timeout=30000)
    pg.fill("#login-username","admin"); pg.fill("#login-password",PW); pg.click("#login-submit")
    pg.wait_for_timeout(3000)
    assert pg.evaluate("location.hash")=="#/overview"
    pg.evaluate("location.hash='#/playground'"); pg.wait_for_selector(".pg-textarea",timeout=15000)
    pg.locator(".pg-checks input[type=checkbox]").evaluate_all("els=>els.forEach(e=>e.checked=false)")
    pg.locator(".pg-checks input[value=bing]").evaluate("e=>{e.checked=true;e.dispatchEvent(new Event('change',{bubbles:true}))}")
    stamp=int(time.time())
    urls=["https://www.qq.com/?w2a-ui=%d"%stamp,"https://www.sohu.com/?w2a-ui=%d"%(stamp+1),"https://www.163.com/?w2a-ui=%d"%(stamp+2)]
    pg.fill(".pg-textarea","\n".join(urls))
    pred=lambda r: r.request.method=="POST" and "/api/playground/check" in r.url
    with pg.expect_response(pred, timeout=240000) as info:
        pg.click("button:has-text('开始检测')")
    resp=info.value
    body=json.loads(resp.request.post_data or "{}")
    out=json.loads(resp.text() or "{}")
    end=time.time(); took=(out.get("meta") or {}).get("took_ms",0)/1000.0
    rows.append({"end":round(end,1),"start":round(end-took,1),"took":round(took,1),"urls":body.get("urls"),"engines":body.get("engines")})
    print("REQ",1,rows[-1],flush=True)
    for i in range(2,4):
        with pg.expect_response(pred, timeout=240000) as info2:
            pass
        resp=info2.value
        body=json.loads(resp.request.post_data or "{}")
        out=json.loads(resp.text() or "{}")
        end=time.time(); took=(out.get("meta") or {}).get("took_ms",0)/1000.0
        rows.append({"end":round(end,1),"start":round(end-took,1),"took":round(took,1),"urls":body.get("urls"),"engines":body.get("engines")})
        print("REQ",i,rows[-1],flush=True)
    b.close()
gaps=[round(rows[i]["start"]-rows[i-1]["end"],1) for i in range(1,len(rows))]
ok=len(rows)==3 and all(x["engines"]==["bing"] and len(x["urls"])==1 for x in rows) and all(30<=g<=66 for g in gaps)
out={"rows":rows,"gaps":gaps,"pass":ok}
with open(r"D:\web2api\qa\bing-rate\browser-ui-verify.json","w",encoding="utf-8") as f: json.dump(out,f,ensure_ascii=False,indent=2)
print("BING_UI "+json.dumps(out,ensure_ascii=False),flush=True)
raise SystemExit(0 if ok else 1)
