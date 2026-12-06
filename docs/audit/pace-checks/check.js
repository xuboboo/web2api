const fs = require('fs');
const path = require('path');
const root = process.cwd();
const src = fs.readFileSync(path.join(root, 'web/admin/assets/app.js'), 'utf8');
const cfg = fs.readFileSync(path.join(root, 'config.yaml'), 'utf8');
const model = fs.readFileSync(path.join(root, 'platform/model.go'), 'utf8');
const report = fs.readFileSync(path.join(root, 'docs/audit/2026-12-05_pace-360-baidu.md'), 'utf8');
const mw = fs.readFileSync(path.join(root, 'core/middleware.go'), 'utf8');
const bolt = fs.readFileSync(path.join(root, 'platform/store_bolt.go'), 'utf8');
const submit = fs.readFileSync(path.join(root, 'platform/job_submit.go'), 'utf8');
const mcptools = fs.readFileSync(path.join(root, 'mcp/tools.go'), 'utf8');
const serve = fs.readFileSync(path.join(root, 'cmd/serve.go'), 'utf8');
const csvI18n = fs.readFileSync(path.join(root, 'core/index_job_csv_i18n.go'), 'utf8');
const csvHTTP = fs.readFileSync(path.join(root, 'core/index_job_http.go'), 'utf8');
const apiDoc = fs.readFileSync(path.join(root, 'docs/API.md'), 'utf8');
const jobMgr = fs.readFileSync(path.join(root, 'core/index_job_manager.go'), 'utf8');
const jobTest = fs.readFileSync(path.join(root, 'core/index_job_test.go'), 'utf8');
const sogouSrc = fs.readFileSync(path.join(root, 'sogou/search.go'), 'utf8');
const so360Src = fs.readFileSync(path.join(root, 'so360/search.go'), 'utf8');
const bingSrc = fs.readFileSync(path.join(root, 'bing/search.go'), 'utf8');
const baiduSrc = fs.readFileSync(path.join(root, 'baidu/search.go'), 'utf8');
const rootCfg = fs.readFileSync(path.join(root, 'cmd/root.go'), 'utf8');
const checks = [
  ['batch UI has so360 option', /value: 'so360', text: '360 搜索'/.test(src)],
  ['batch UI three-engine option', /value: 'baidu,bing,so360', text: '百度 \+ Bing \+ 360'/.test(src)],
  ['batch UI default includes so360', /value: 'baidu,so360', text: '百度 \+ 360', selected: true/.test(src)],
  ['paced path exists', /function runPacedBaidu\(urls, engines, startedAt\)/.test(src)],
  ['baidu chunk 1-2', /if \(eng === 'baidu'\) return \(Math\.random\(\) < 0\.5 \? 1 : 2\);/.test(src)],
  ['baidu wait 120000-300000', /if \(eng === 'baidu'\) return 120000 \+ Math\.floor\(Math\.random\(\) \* 180001\);/.test(src)],
  ['so360 chunk 1', /if \(eng === 'so360'\) return 1;/.test(src)],
  ['so360 wait 60000-180000', /if \(eng === 'so360'\) return 60000 \+ Math\.floor\(Math\.random\(\) \* 120001\);/.test(src)],
  ['single engine per request', /engines: \[(eng|plan\.eng)\]/.test(src)],
  ['baidu OR so360 routes to paced path', /engines\.indexOf\('baidu'\) >= 0 \|\| engines\.indexOf\('so360'\) >= 0/.test(src)],
  ['submit invalidates old run', /pgRunToken\+\+;/.test(src)],
  ['route change stops old loop', /location\.hash === '#\/playground'/.test(src)],
  ['pending timer is cancellable', /pgState\._paceTimers\.push\(\{ timer: t, resolve: resolve \}\)/.test(src)],
  ['fetch timeout supported', /opts\.timeoutMs > 0/.test(src) && /controller\.abort\(\)/.test(src)],
  ['curl keeps full user request', src.includes('{ urls: urls.slice(), engines: engines.slice() }') && !src.includes('pgState.lastReq = { urls: chunk.slice()')],
  ['waiting time shown', /下次请求等待 /.test(src) && /waiting_ms/.test(src)],
  ['progress announced', /'aria-live': 'polite'/.test(src) && /role: 'status'/.test(src)],
  ['timeout timer always cleared', /\.finally\(function \(\) \{/.test(src) && /clearTimeout\(timeoutTimer\)/.test(src)],
  ['old 20-cap removed', !/单次最多 20 条 URL/.test(src)],
  ['no stale empty-state ceiling', !/单次 1–20 条 URL/.test(src)],
  ['DefaultEngines contains so360', /"so360"/.test(model) && /DefaultEngines/.test(model)],
  ['config pace so360 60..180', /min_seconds: 60/.test(cfg) && /max_seconds: 180/.test(cfg)],
  ['stop control exists', /text: '终止检测'/.test(src)],
  ['cancel helper exists', /function cancelPlaygroundRun\(/.test(src)],
  ['in-flight fetch aborts', /c\.abort\(\)/.test(src)],
  ['config pace baidu 120..300', /baidu:\s*\n\s*min_seconds: 120\s*\n\s*max_seconds: 300/.test(cfg)],
  ['bing rate 6 burst 1', /bing:\s*\n\s*(?:#.*\n\s*)*rate_requests: 6\s*\n\s*rate_burst: 1/.test(cfg)],
  ['bing pace 30..66', /bing:\s*\n\s*#.*\n\s*min_seconds: 30\s*\n\s*max_seconds: 66/.test(cfg)],
  ['bing UI chunk 1', /if \(eng === 'bing'\) return 1;/.test(src)],
  ['bing UI wait 30..66s', /if \(eng === 'bing'\) return 30000 \+ Math\.floor\(Math\.random\(\) \* 37001\);/.test(src)],
  ['bing triggers paced path', /engines\.indexOf\('baidu'\) >= 0 \|\| engines\.indexOf\('so360'\) >= 0 \|\| engines\.indexOf\('bing'\) >= 0/.test(src)],
  ['async job renders progressive results', /只在完成数变化或任务结束时拉结果/.test(src) && /payload\.results/.test(src)],
  ['polling controllers not globally aborted', /opts\.timeoutMs > 0 && typeof opts\.onController === 'function'/.test(src)],
  ['job GET calls pass null body', !/api\('GET', '\/api\/index\/check\/jobs\/' \+ encodeURIComponent\(jobID\), \{/.test(src)],
  ['poll only on completion change', /completed === lastCompleted/.test(src)],
  ['csv default Chinese headers', /待查网址/.test(csvI18n) && /"百度"/.test(csvI18n) && /-收录状态/.test(csvI18n)],
  ['csv readable error labels', /验证码\/反爬拦截/.test(csvI18n) && /引擎冷却中/.test(csvI18n)],
  ['csv raw language switch', /lang=en/.test(apiDoc) && /style = CSVRaw/.test(csvHTTP)],
  ['session rotation supported by all engines', [/maybeRotateSession/.test(baiduSrc), /maybeRotateSession/.test(so360Src), /maybeRotateSession/.test(bingSrc), /maybeRotateSession/.test(sogouSrc)].every(Boolean)],
  ['baidu session rotation enabled', /v\.SetDefault\("baidu\.cookie_rotate_every", 8\)/.test(rootCfg) && /v\.SetDefault\("baidu\.homepage_warm_on_rotate", true\)/.test(rootCfg)],
  ['sogou session rotation enabled', /v\.SetDefault\("sogou\.cookie_rotate_every", 1\)/.test(rootCfg) && /v\.SetDefault\("sogou\.homepage_warm_on_rotate", true\)/.test(rootCfg)],
  ['360 and bing rotation default off', /v\.SetDefault\("so360\.cookie_rotate_every", 0\)/.test(rootCfg) && /v\.SetDefault\("so360\.homepage_warm_on_rotate", false\)/.test(rootCfg) && /v\.SetDefault\("bing\.cookie_rotate_every", 0\)/.test(rootCfg) && /v\.SetDefault\("bing\.homepage_warm_on_rotate", false\)/.test(rootCfg)],
  ['sogou rate 1 burst 1', /sogou:\s*\n\s*(?:#.*\n\s*)*rate_requests: 1\s*\n\s*rate_burst: 1/.test(cfg)],
  ['sogou pace 120..300', /sogou:\s*\n\s*(?:#.*\n\s*)*min_seconds: 120\s*\n\s*max_seconds: 300/.test(cfg)],
  ['sogou warm-up fails closed on captcha', /Captcha detected during homepage warm-up/.test(sogouSrc) && /if err := sog\.maybeRotateSession\(ctx\); err != nil/.test(sogouSrc)],
  ['sogou session rotation', /CookieRotateEvery/.test(sogouSrc) && /HomepageWarmOnRotate/.test(sogouSrc) && /maybeRotateSession/.test(sogouSrc)],
  ['sogou UI chunk 1', /if \(eng === 'sogou'\) return 1;/.test(src)],
  ['sogou UI wait 120..300s', /if \(eng === 'sogou'\) return 120000 \+ Math\.floor\(Math\.random\(\) \* 180001\);/.test(src)],
  ['sogou triggers paced path', /engines\.indexOf\('sogou'\) >= 0/.test(src)],
  ['engines run in parallel chains', /var chains = engineQueue\.map/.test(src) && /Promise\.all\(chains\)/.test(src) && /max_concurrent_requests: 3/.test(cfg)],
  ['playground result pagination', /var unitRows = \[\]/.test(src) && /pg-pager/.test(src) && /pgState\.resultPage = 1/.test(src)],
  ['csv headers follow selected engines', /TestIndexJobCSVHeadersFollowSelectedEngines/.test(jobTest) && /csvEngineLabels/.test(csvI18n)],
  ['cooling job yields worker', /m\.requeueWaitingJob\(id\)/.test(jobMgr) && /waitRequeue/.test(jobMgr)],
  ['cooling job independence test', /TestIndexJobWaitingEngineDoesNotBlockOtherJobs/.test(jobTest)],
  ['curl payload shell-escaped', src.includes(".replace(/'/g")],
  ['stop cancels server job', /api\('DELETE', '\/api\/index\/check\/jobs\/'/.test(src)],
  ['stopped status state', /status === 'stopped'/.test(src) && /'已终止'/.test(src)],
  ['validation before cancelling a run or changing results', /if \(urls\.length > 5000\)[\s\S]*?if \(badUrl\)[\s\S]*?if \(pgState\.running\) cancelPlaygroundRun\(\);\s*pgState\.lastReq =/.test(src)],
  ['persistent live region', /var liveRegion = el\('div'/.test(src)],
  ['tab semantics', /role: 'tab'/.test(src) && /aria-selected/.test(src)],
  ['schedule URL validation', /badScheduleUrl/.test(src)],
  ['onController requests abortable', /opts\.timeoutMs > 0 \|\| typeof opts\.onController === 'function'/.test(src)],
  ['cross-engine pacing', /idx < plans\.length - 1/.test(src)],
  ['late job response cancels its own job', /jobID = \(data && data\.job_id\) \|\| '';\s*if \(!active\(\)\)[\s\S]*?if \(jobID\) api\('DELETE',[\s\S]*?if \(jobID\) \{\s*pgState\._jobID = jobID;/.test(src)],
  ['tablist and tabpanel', /role: 'tablist'/.test(src) && /role: 'tabpanel'/.test(src)],
  ['run state guard', /pgState\.running/.test(src) && /if \(pgState\.running\) cancelPlaygroundRun\(\)/.test(src)],
  ['schedule rejects credential URLs', /p\.username \|\| p\.password/.test(src)],
  ['terminal job status text', /job_cancelled/.test(src) && /任务已取消/.test(src)],
  ['429/503 default Retry-After', /retryAfter <= 0 && \(code == fiber\.StatusTooManyRequests/.test(mw)],
  ['bolt ForEach mutation avoided', /var stale \[\]\[\]byte/.test(bolt) && /bucket\.Delete\(k\)/.test(bolt)],
  ['platform cap injectable', /func SetMaxBilledIndexJobURLs/.test(submit) && /platform\.SetMaxBilledIndexJobURLs\(config\.IndexJobs\.MaxURLs\)/.test(serve)],
  ['mcp cap injectable', /func SetMaxJobURLs/.test(mcptools) && /mcp\.SetMaxJobURLs\(config\.IndexJobs\.MaxURLs\)/.test(serve)],
  ['report present', /批量任务 360 默认引擎/.test(report) && /百度 \+ 360/.test(report)],
];
let pass = 0;
for (const [name, ok] of checks) {
  console.log((ok ? 'PASS ' : 'FAIL ') + name);
  if (ok) pass++;
}
console.log('SUMMARY ' + pass + '/' + checks.length);
process.exit(pass === checks.length ? 0 : 1);
