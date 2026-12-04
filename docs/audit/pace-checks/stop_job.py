#!/usr/bin/env python3
"""Verify 终止检测 also cancels the server-side async job."""
import json, os, shutil, subprocess, time, urllib.error, urllib.request
from pathlib import Path
from playwright.sync_api import sync_playwright
ROOT=Path(r'D:\web2api'); HERE=ROOT/'qa'/'browser-verify-20261205'; DATA=HERE/'data-stop-job'
BIN=Path(r'C:\Users\豆豆\AppData\Local\Temp\w2a-release.exe')
PORT=19305; BASE='http://127.0.0.1:%d'%PORT; PASS=os.environ['W2A_PASSWORD']
if DATA.exists(): shutil.rmtree(DATA)
DATA.mkdir(parents=True)
(DATA/'cfg.yaml').write_text('server:\n  host: 127.0.0.1\n  port: 19305\n', encoding='utf-8')
env=os.environ|{'WEB2API_SERVER_CONFIG_PATH':str(DATA/'cfg.yaml'),'WEB2API_PLATFORM_DATA_DIR':str(DATA),'WEB2API_PLATFORM_ADMIN_USERNAME':'admin','WEB2API_PLATFORM_ADMIN_PASSWORD':PASS,'WEB2API_SECURITY_ADMIN_RATE_PER_MINUTE':'5000','WEB2API_SECURITY_ADMIN_RATE_PER_IP':'5000','WEB2API_APP_SAVE_LOG':'true'}
log=(HERE/'stop-job-server.log').open('w',encoding='utf-8',errors='replace')
srv=subprocess.Popen([str(BIN),'serve'],cwd=str(ROOT),env=env,stdout=log,stderr=subprocess.STDOUT)
def req(m,p,b=None,tok=None):
 h={};d=None
 if b is not None: d=json.dumps(b).encode();h['Content-Type']='application/json'
 if tok:h['Authorization']='Bearer '+tok
 r=urllib.request.Request(BASE+p,data=d,headers=h,method=m)
 try:
  with urllib.request.urlopen(r,timeout=8) as x:
   raw=x.read().decode('utf-8','replace');return x.status,json.loads(raw) if raw.lstrip().startswith(('{','[')) else raw
 except urllib.error.HTTPError as e: return e.code,e.read().decode('utf-8','replace')
try:
 for _ in range(60):
  try:
   if req('GET','/web-tool/health')[0]==200:break
  except Exception: pass
  time.sleep(.5)
 job_id=None
 with sync_playwright() as pw:
  b=pw.chromium.launch(headless=True,executable_path=r'C:\Program Files\Google\Chrome\Application\chrome.exe')
  pg=b.new_page()
  pg.goto(BASE+'/web-tool/console/',wait_until='domcontentloaded',timeout=30000)
  pg.fill('#login-username','admin'); pg.fill('#login-password',PASS); pg.click('#login-submit')
  pg.wait_for_timeout(3000); assert pg.evaluate('location.hash')=='#/overview'
  pg.evaluate("location.hash='#/playground'"); pg.wait_for_selector('.pg-textarea',timeout=15000)
  pg.locator('.pg-checks input[type=checkbox]').evaluate_all("els=>els.forEach(e=>e.checked=false)")
  pg.locator('.pg-checks input[value=baidu]').evaluate("e=>{e.checked=true;e.dispatchEvent(new Event('change',{bubbles:true}))}")
  urls=['https://example.test/job-stop-%d'%i for i in range(21)]
  pg.fill('.pg-textarea','\n'.join(urls))
  pg.click('button:has-text("开始检测")')
  page_login=req('POST','/web-tool/api/auth/login',{'username':'admin','password':PASS})
  page_tok=page_login[1].get('token','')
  deadline=time.time()+30
  while time.time()<deadline:
   st,js=req('GET','/web-tool/api/index/check/jobs',tok=page_tok)
   if st==200 and js.get('jobs'):
    job_id=js['jobs'][0].get('job_id'); break
   time.sleep(1)
  assert job_id, 'no job found'
  pg.click('button:has-text("终止检测")')
  time.sleep(4)
  b.close()
 st,login=req('POST','/web-tool/api/auth/login',{'username':'admin','password':PASS})
 tok=login.get('token','')
 st,job=req('GET','/web-tool/api/index/check/jobs/'+job_id,tok=tok)
 print('JOB_ID',job_id,flush=True)
 print('JOB_STATUS',st, job.get('status') if isinstance(job,dict) else str(job)[:200],flush=True)
 assert st==200 and job.get('status') in ('cancelled','failed','done'), 'job not terminal after stop'
 assert job.get('status')!='done', 'job completed despite stop'
 print('STOP_JOB_OK',flush=True)
finally:
 srv.terminate()
 try:srv.wait(timeout=8)
 except:srv.kill()
 log.close()
