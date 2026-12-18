#!/usr/bin/env python3
"""Fresh source audit rounds; no cached conclusions."""
import hashlib, json, os, re, subprocess, sys
from datetime import datetime
from pathlib import Path
ROOT = Path(__file__).resolve().parents[3]
TARGETS = [
  'web/admin/assets/app.js', 'config.yaml', 'platform/model.go', 'platform/model_test.go',
  'docs/API.md', 'docs/CONFIGURATION.md', 'docs/audit/2026-12-05_pace-360-baidu.md',
  'docs/audit/pace-checks/check.js', 'core/index_job_csv_i18n.go',
  'core/index_job_http.go', 'core/index_job_manager.go', 'core/index_job_test.go', 'sogou/search.go', 'so360/search.go', 'bing/search.go', 'cmd/root.go', 'mcp/openapi.yaml',
  'core/middleware.go', 'platform/store_bolt.go', 'platform/job_submit.go',
  'mcp/tools.go', 'cmd/serve.go',
]
SOURCE_SUFFIXES = {'.go','.js','.mjs','.py','.yaml','.yml','.md','.sh','.ps1','.html','.css','.json','.txt'}
SOURCE_NAMES = {'Dockerfile', 'Makefile', 'go.mod', 'go.sum', '.dockerignore', '.gitignore', '.gitattributes'}

def load():
  out = {}
  for rel in TARGETS:
    raw = (ROOT / rel).read_bytes()
    out[rel] = {'text': raw.decode('utf-8','replace'), 'sha256': hashlib.sha256(raw).hexdigest()}
  tracked = os.fsdecode(subprocess.check_output(['git', '-C', str(ROOT), 'ls-files', '-z'])).split('\0')
  for rel in tracked:
    if rel in out or (Path(rel).name not in SOURCE_NAMES and Path(rel).suffix.lower() not in SOURCE_SUFFIXES):
      continue
    path = ROOT / rel
    raw = path.read_bytes()
    out[rel] = {'text': raw.decode('utf-8','replace'), 'sha256': hashlib.sha256(raw).hexdigest()}
  return out
def checks(src):
  js = src['web/admin/assets/app.js']['text']
  cfg = src['config.yaml']['text']
  model = src['platform/model.go']['text']
  report = src['docs/audit/2026-12-05_pace-360-baidu.md']['text']
  return [
    ('batch UI has so360 option', "value: 'so360', text: '360 搜索'" in js),
    ('batch UI three-engine option', "value: 'baidu,bing,so360', text: '百度 + Bing + 360'" in js),
    ('batch UI default includes so360', "value: 'baidu,so360', text: '百度 + 360', selected: true" in js),
    ('paced path exists', 'function runPacedCheck(urls, engines, startedAt)' in js),
    ('baidu paced server-side, not client-side', "if (eng === 'baidu') return" not in js),
    ('baidu handled by async job', 'function runAsyncCheck(urls, engines, startedAt)' in js),
    ('so360 chunk 1', "if (eng === 'so360') return 1;" in js),
    ('so360 wait 60000-180000', '60000 + Math.floor(Math.random() * 120001)' in js),
    ('single engine per request', 'engines: [eng]' in js or 'engines: [plan.eng]' in js),
    ('baidu routes to async job', "engines.indexOf('baidu') >= 0) return runAsyncCheck(" in js),
    ('submit invalidates old run', 'pgRunToken++;' in js),
    ('route change guard', "location.hash === '#/playground'" in js),
    ('timer is cancellable', 'pgState._paceTimers.push({ timer: t, resolve: resolve })' in js),
    ('fetch timeout supported', 'opts.timeoutMs > 0' in js and 'controller.abort()' in js),
    ('curl keeps full user request', '{ urls: urls.slice(), engines: engines.slice() }' in js and 'pgState.lastReq = { urls: chunk.slice()' not in js),
    ('waiting time shown', '下次请求等待 ' in js and 'waiting_ms' in js),
    ('progress announced', "'aria-live': 'polite'" in js and "role: 'status'" in js),
    ('timeout timer always cleared', '.finally(function () {' in js and 'clearTimeout(timeoutTimer)' in js),
    ('old 20-cap removed', '单次最多 20 条 URL' not in js),
    ('no stale empty-state ceiling', '单次 1–20 条 URL' not in js),
    ('DefaultEngines contains so360', '"so360"' in model and 'DefaultEngines' in model),
    ('config pace so360 60..180', 'min_seconds: 60' in cfg and 'max_seconds: 180' in cfg),
    ('stop control exists', "text: '终止检测'" in js),
    ('cancel helper exists', 'function cancelPlaygroundRun(' in js),
    ('in-flight fetch aborts', '.abort()' in js),
    ('config pace baidu chunk 1-2 + 60..150', re.search(r'baidu:\s*\n\s*chunk_min: 1\s*\n\s*chunk: 2\s*\n\s*min_seconds: 60\s*\n\s*max_seconds: 150', cfg)),
    ('bing rate 6 burst 1', 'rate_requests: 6' in cfg and 'rate_burst: 1' in cfg),
    ('bing pace 30..66', 'min_seconds: 30' in cfg and 'max_seconds: 66' in cfg),
    ('bing UI chunk 1', "if (eng === 'bing') return 1;" in src['web/admin/assets/app.js']['text']),
    ('bing UI wait 30..66s', '30000 + Math.floor(Math.random() * 37001)' in src['web/admin/assets/app.js']['text']),
    ('so360 bing sogou route to paced path', "engines.indexOf('so360') >= 0 || engines.indexOf('bing') >= 0 || engines.indexOf('sogou') >= 0" in js),
    ('async job renders progressive results', '只在完成数变化或任务结束时拉结果' in js and 'payload.results' in js),
    ('polling controllers not globally aborted', "opts.timeoutMs > 0 && typeof opts.onController === 'function'" in js),
    ('job GET calls pass null body', "api('GET', '/api/index/check/jobs/' + encodeURIComponent(jobID), {" not in js),
    ('poll only on completion change', 'completed === lastCompleted' in js),
    ('session rotation supported by all engines', all('maybeRotateSession' in src[p]['text'] for p in ['baidu/search.go','sogou/search.go','so360/search.go','bing/search.go'])),
    ('baidu session rotation enabled', 'v.SetDefault("baidu.cookie_rotate_every", 8)' in src['cmd/root.go']['text'] and 'v.SetDefault("baidu.homepage_warm_on_rotate", true)' in src['cmd/root.go']['text']),
    ('sogou session rotation enabled', 'v.SetDefault("sogou.cookie_rotate_every", 1)' in src['cmd/root.go']['text'] and 'v.SetDefault("sogou.homepage_warm_on_rotate", true)' in src['cmd/root.go']['text']),
    ('360 and bing rotation default off', all(x in src['cmd/root.go']['text'] for x in ['v.SetDefault("so360.cookie_rotate_every", 0)', 'v.SetDefault("so360.homepage_warm_on_rotate", false)', 'v.SetDefault("bing.cookie_rotate_every", 0)', 'v.SetDefault("bing.homepage_warm_on_rotate", false)'])),
    ('sogou rate 1 burst 1', 'rate_requests: 1' in cfg and 'rate_burst: 1' in cfg),
    ('sogou pace 120..300', 'min_seconds: 120' in cfg and 'max_seconds: 300' in cfg),
    ('sogou warm-up fails closed on captcha', 'Captcha detected during homepage warm-up' in src['sogou/search.go']['text'] and 'if err := sog.maybeRotateSession(ctx); err != nil' in src['sogou/search.go']['text']),
    ('sogou session rotation', 'maybeRotateSession' in src['sogou/search.go']['text'] and 'HomepageWarmOnRotate' in src['sogou/search.go']['text']),
    ('sogou UI chunk 1', "if (eng === 'sogou') return 1;" in js),
    ('sogou UI wait 120..300s', '120000 + Math.floor(Math.random() * 180001)' in js),
    ('engines run in parallel chains', 'var chains = engineQueue.map' in js and 'Promise.all(chains)' in js and 'max_concurrent_requests: 3' in cfg),
    ('playground result pagination', 'var unitRows = []' in js and 'pg-pager' in js and 'pgState.resultPage = 1' in js),
    ('csv headers follow selected engines', 'TestIndexJobCSVHeadersFollowSelectedEngines' in src['core/index_job_test.go']['text'] and 'csvEngineLabels' in src['core/index_job_csv_i18n.go']['text']),
    ('cooling job yields worker', 'm.requeueWaitingJob(' in src['core/index_job_manager.go']['text'] and 'waitRequeue' in src['core/index_job_manager.go']['text']),
    ('cooling job independence test', 'TestIndexJobWaitingEngineDoesNotBlockOtherJobs' in src['core/index_job_test.go']['text']),
    ('curl payload shell-escaped', ".replace(/'/g" in js),
    ('stop cancels server job', "api('DELETE', '/api/index/check/jobs/'" in js),
    ('stopped status state', "status === 'stopped'" in js and '已终止' in js),
    ('validation before cancelling a run or changing results', re.search(r'if \(input\.invalid\.length \|\| input\.count > 5000\).*?if \(pgState\.running\) cancelPlaygroundRun\(\);\s*pgState\.lastReq =', js, re.S)),
    ('persistent live region', 'var liveRegion = el(' in js),
    ('tab semantics', "role: 'tab'" in js and 'aria-selected' in js),
    ('schedule URL validation', 'badScheduleUrl' in js),
    ('onController requests abortable', "opts.timeoutMs > 0 || typeof opts.onController === 'function'" in js),
    ('cross-engine pacing', 'idx < plans.length - 1' in js),
    ('late job response cancels its own job', re.search(r"jobID = \(data && data\.job_id\) \|\| '';.*?if \(jobID && token !== pgRunToken\) api\('DELETE'.*?if \(jobID\) \{\s*pgState\._jobID = jobID;", js, re.S)),
    ('tablist and tabpanel', "role: 'tablist'" in js and "role: 'tabpanel'" in js),
    ('run state guard', 'pgState.running' in js and 'if (pgState.running) cancelPlaygroundRun();' in js),
    ('schedule rejects credential URLs', 'p.username || p.password' in js),
    ('terminal job status text', 'job_cancelled' in js and '任务已取消' in js),
    ('csv default Chinese headers', '待查网址' in src['core/index_job_csv_i18n.go']['text'] and '"百度"' in src['core/index_job_csv_i18n.go']['text'] and '-收录状态' in src['core/index_job_csv_i18n.go']['text']),
    ('csv readable error labels', '验证码/反爬拦截' in src['core/index_job_csv_i18n.go']['text'] and '引擎冷却中' in src['core/index_job_csv_i18n.go']['text']),
    ('csv raw language switch', 'lang=en' in src['docs/API.md']['text'] and 'style = CSVRaw' in src['core/index_job_http.go']['text']),
    ('429/503 default Retry-After', 'retryAfter <= 0 && (code == fiber.StatusTooManyRequests' in src['core/middleware.go']['text']),
    ('bolt ForEach mutation avoided', 'var stale [][]byte' in src['platform/store_bolt.go']['text'] and 'bucket.Delete(k)' in src['platform/store_bolt.go']['text']),
    ('platform cap injectable', 'func SetMaxBilledIndexJobURLs' in src['platform/job_submit.go']['text'] and 'platform.SetMaxBilledIndexJobURLs(config.IndexJobs.MaxURLs)' in src['cmd/serve.go']['text']),
    ('mcp cap injectable', 'func SetMaxJobURLs' in src['mcp/tools.go']['text'] and 'mcp.SetMaxJobURLs(config.IndexJobs.MaxURLs)' in src['cmd/serve.go']['text']),
    ('report present', '批量任务 360 默认引擎' in report and '百度 + 360' in report),
    ('full source snapshot', len(src) >= 400),
  ]
def main():
  count = int(sys.argv[1]) if len(sys.argv) > 1 else 100
  if count < 1:
    raise SystemExit('audit round count must be positive')
  rounds = []
  for i in range(1, count + 1):
    src = load()
    results = [{'name': n, 'pass': bool(ok)} for n, ok in checks(src)]
    rounds.append({
      'round': i,
      'at': datetime.now().astimezone().isoformat(timespec='seconds'),
      'sha256': {k: v['sha256'] for k, v in src.items()},
      'total': len(results),
      'passed': sum(1 for r in results if r['pass']),
      'failures': [r['name'] for r in results if not r['pass']],
    })
    if rounds[-1]['failures']:
      print('FAIL round %d: %s' % (i, rounds[-1]['failures']), flush=True)
  summary = {
    'count': len(rounds),
    'checks': sum(r['total'] for r in rounds),
    'passed': sum(r['passed'] for r in rounds),
    'failed_rounds': [r['round'] for r in rounds if r['failures']],
    'hashes_stable': all(r['sha256'] == rounds[0]['sha256'] for r in rounds),
  }
  out = Path(os.environ.get('W2A_AUDIT_OUTPUT', str(Path(os.environ.get('TEMP', '/tmp')) / 'w2a-audit-summary.json')))
  out.write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding='utf-8')
  print('SUMMARY rounds=%d checks=%d passed=%d failed=%s hashes_stable=%s' % (
    summary['count'], summary['checks'], summary['passed'],
    summary['failed_rounds'], summary['hashes_stable']), flush=True)
  raise SystemExit(0 if summary['passed'] == summary['checks'] and summary['hashes_stable'] else 1)
if __name__ == '__main__':
  main()
