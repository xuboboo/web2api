#!/usr/bin/env python3
import json, os, shutil, subprocess, time, urllib.request
from playwright.sync_api import sync_playwright
ROOT=r"D:\web2api"; HERE=ROOT+r"\qa\bing-rate\diag"
EXE=r"C:\Users\豆豆\AppData\Local\Temp\w2a-progressive.exe"
BASE="http://127.0.0.1:19330/web-tool"; PW=os.environ["W2A_PASSWORD"]
if os.path.isdir(HERE): shutil.rmtree(HERE,ignore_errors=True)
os.makedirs(HERE,exist_ok=True)
cfg=open(ROOT+r"\config.yaml",encoding="utf-8").read()
cfg=cfg.replace("      min_seconds: 30\n      max_seconds: 66","      min_seconds: 1\n      max_seconds: 2")
open(HERE+r"\config.yaml","w",encoding="utf-8").write(cfg)
env=dict(os.environ); env.update({"WEB2API_SERVER_HOST":"127.0.0.1","WEB2API_SERVER_PORT":"19330","WEB2API_SERVER_CONFIG_PATH":HERE+r"\config.yaml","WEB2API_PLATFORM_DATA_DIR":HERE+r"\data","WEB2API_PLATFORM_ADMIN_PASSWORD":PW,"WEB2API_APP_BROWSER_PATH":r"C:\Program Files\Google\Chrome\Application\chrome.exe","WEB2API_APP_SAVE_LOG":"true"})
log=open(HERE+r"\server.log","w",encoding="utf-8",errors="replace")
srv=subprocess.Popen([EXE,"serve"],cwd=ROOT,env=env,stdout=log,stderr=subprocess.STDOUT)
reqs=[]; errs=[]
try:
    for _ in range(60):
        try: urllib.request.urlopen(BASE+"/health",timeout=2); break
        except Exception: time.sleep(0.5)
    with sync_playwright() as p:
        b=p.chromium.launch(headless=True,executable_path=r"C:\Program Files\Google\Chrome\Application\chrome.exe")
        pg=b.new_page()
        pg.on("request", lambda r: reqs.append((r.method,r.url)) if "/api/" in r.url else None)
        pg.on("requestfailed", lambda r: errs.append(("requestfailed",r.method,r.url,str(r.failure))) if "/api/" in r.url else None)
        def capture(resp):
            if resp.request.method=="POST" and "/api/playground/check" in resp.url:
                errs.append(("POST_STATUS",resp.status,resp.text()[:600]))
        pg.on("response", capture)
        pg.on("console", lambda m: errs.append(("console",m.type,m.text[:300])) if m.type=="error" else None)
        pg.on("pageerror", lambda e: errs.append(("pageerror",str(e)[:1000])))
        pg.goto(BASE+"/console/",wait_until="domcontentloaded",timeout=30000)
        pg.fill("#login-username","admin"); pg.fill("#login-password",PW); pg.click("#login-submit")
        pg.wait_for_timeout(3000)
        pg.evaluate("location.hash='#/playground'"); pg.wait_for_selector(".pg-textarea",timeout=15000)
        pg.locator(".pg-checks input[type=checkbox]").evaluate_all("els=>els.forEach(e=>e.checked=false)")
        pg.locator(".pg-checks input[value=bing]").evaluate("e=>{e.checked=true;e.dispatchEvent(new Event('change',{bubbles:true}))}")
        pg.fill(".pg-textarea","\n".join(["https://www.qq.com/?diag=%d"%i for i in range(21)]))
        pg.click("button:has-text('开始检测')")
        for i in range(8):
            pg.wait_for_timeout(3000)
            print("TICK",i,"HASH",pg.evaluate("location.hash"),"META",(pg.locator(".pg-meta").inner_text() if pg.locator(".pg-meta").count() else "")[:120],flush=True)
        b.close()
finally:
    srv.terminate()
    try: srv.wait(timeout=10)
    except: srv.kill()
    log.close()
open(HERE+r'\\errs.json','w',encoding='utf-8').write(json.dumps(errs,ensure_ascii=False,indent=2))
print("REQUESTS",json.dumps(reqs[-30:],ensure_ascii=False),flush=True)
print("ERRORS",json.dumps(errs[:20],ensure_ascii=False),flush=True)