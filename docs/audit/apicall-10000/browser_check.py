import os
import re
from pathlib import Path
from playwright.sync_api import sync_playwright, expect

BASE = 'http://127.0.0.1:7000/web-tool/'
OUT = Path('qa/api-calls-audit')
OUT.mkdir(parents=True, exist_ok=True)
ENGINES = {
    'chrome': r'C:\Program Files\Google\Chrome\Application\chrome.exe',
    'edge': r'C:\Program Files\Microsoft\Edge\Application\msedge.exe',
}
if not Path(ENGINES['edge']).exists():
    ENGINES['edge'] = r'C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe'

with sync_playwright() as pw:
    for name, exe in ENGINES.items():
        if not Path(exe).exists():
            print(name + ' SKIP: browser executable missing')
            continue
        browser = pw.chromium.launch(executable_path=exe)
        ctx = browser.new_context(viewport={'width': 1440, 'height': 900}, reduced_motion='reduce')
        page = ctx.new_page()
        issues = []
        page.on('pageerror', lambda e: issues.append('pageerror: ' + str(e)))
        page.on('response', lambda r: issues.append('%d %s' % (r.status, r.url))
                if r.url.startswith(BASE) and r.request.resource_type in {'script', 'stylesheet'} and r.status >= 400 else None)
        assert page.goto(BASE + 'console/', wait_until='domcontentloaded').status == 200
        expect(page.locator('#view-login')).to_be_visible()
        page.locator('#login-username').fill(os.environ['W2A_QA_USER'])
        page.locator('#login-' + os.environ['W2A_QA_PASSWORD_KEY']).fill(os.environ['W2A_QA_PASSWORD'])
        page.get_by_role('button', name='登录', exact=True).click()
        expect(page.locator('#app')).to_be_visible()

        page.evaluate('() => { location.hash = "#/api-calls" }')
        expect(page).to_have_url(BASE + 'console/#/api-calls')
        expect(page.get_by_role('heading', name=re.compile('API 调用日志')).first).to_be_visible()
        expect(page.locator('.nav-item[data-route="#/api-calls"].active')).to_have_count(1)
        expect(page.locator('table.table tbody tr').first).to_be_visible()
        rows = page.locator('table.table tbody tr').count()
        assert rows > 0, 'no API call log rows'
        expect(page.get_by_label('请求方法')).to_be_visible()
        expect(page.get_by_label('路径关键字')).to_be_visible()
        expect(page.get_by_label('状态码')).to_be_visible()
        page.screenshot(path=str(OUT / ('api-calls-' + name + '-1440.png')))

        page.set_viewport_size({'width': 390, 'height': 844})
        page.reload(wait_until='domcontentloaded')
        expect(page.locator('#app')).to_be_visible()
        assert page.evaluate('document.documentElement.scrollWidth <= innerWidth + 1'), (name, 'mobile overflow')
        page.screenshot(path=str(OUT / ('api-calls-' + name + '-390.png')))

        assert not issues, issues
        print('%s %s: PASS rows=%d desktop/mobile, no console errors' % (name, browser.version, rows))
        browser.close()
