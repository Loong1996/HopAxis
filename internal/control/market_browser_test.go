package control

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Optional integration test against the isolated controller and real UI.
func TestMarketBrowser(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_MARKET_UI") != "1" {
		t.Skip("set HOPAXIS_TEST_MARKET_UI=1 with Playwright WebKit installed")
	}
	t.Setenv("HOPAXIS_MARKET_SOURCES", "")
	_, _, admin := appTestConsole(t, lightTestOptions(t))
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-c", marketBrowserScript)
	cmd.Stdin = strings.NewReader(marketJSON(t, []string{strings.TrimSuffix(admin.base, "/api/v2"), admin.cookie.Value}))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser: %v\n%s", err, out)
	}
}

const marketBrowserScript = `
import json,sys
from playwright.sync_api import sync_playwright,expect
origin,token=json.load(sys.stdin)
with sync_playwright() as p:
    browser=p.webkit.launch(headless=True)
    ctx=browser.new_context(ignore_https_errors=True,locale='zh-CN',service_workers='block')
    ctx.route('**/*',lambda route:route.continue_() if route.request.url.startswith(origin+'/') else route.abort())
    ctx.add_cookies([dict(name='__Host-hopaxis',value=token,url=origin+'/',secure=True,httpOnly=True,sameSite='Strict')])
    page=ctx.new_page()
    errors=[]
    page.on('pageerror',lambda err:errors.append(str(err)))
    page.on('response',lambda resp:errors.append(str(resp.status)+' '+resp.url) if resp.status>=400 else None)
    page.set_default_timeout(5000)
    loc=page.locator
    def act(name):
        expect(loc('body.busy')).to_have_count(0)
        loc('[data-do=market-'+name+']').click()
    def submit():
        expect(loc('body.busy')).to_have_count(0)
        loc('#sheet button[type=submit]').click()
        expect(loc('#sheet')).to_be_hidden()
    try:
        page.goto(origin+'/admin#apps',wait_until='networkidle')
        act('home')
        loc('.market-sources summary').click()
        with page.expect_download() as download:
            act('download')
        path=download.value.path()
        act('upload')
        loc('#sheet [name=bundle]').set_input_files(path)
        loc('#sheet button[type=submit]').click()
        expect(loc('#sheet-title')).to_have_text('校验通过')
        submit()
        act('install')
        expect(loc('#sheet input[name=grant]')).to_have_count(5)
        for check in loc('#sheet input[name=grant]').all():
            check.check()
        submit()
        act('enable')
        submit()
        act('open')
        act('new')
        for key,val in [('title','测试 <em>事项</em>'),('owner','负责人'),('window','2026-12-30'),('hours','7')]:
            loc('#sheet [name=field-'+key+']').fill(val)
        loc('#sheet [name=field-severity]').select_option('紧急')
        submit()
        expect(loc('.market-record')).to_contain_text('<em>事项</em>')
        expect(loc('.market-record em')).to_have_count(0)
        act('edit')
        loc('#sheet [name=field-hours]').fill('9')
        submit()
        page.set_viewport_size(dict(width=375,height=800))
        for state in ['approved','done']:
            expect(loc('body.busy')).to_have_count(0)
            loc('[data-do=market-transition][data-id="1:'+state+'"]').click()
            submit()
        expect(loc('.market-stats strong')).to_have_text(['0','0','1','9'])
        expect(loc('[data-do=market-edit]')).to_have_count(0)
        assert page.evaluate('document.body.scrollWidth <= window.innerWidth')
        act('home')
        expect(loc('[data-do=market-disable]')).to_be_visible()
        assert page.evaluate('document.body.scrollWidth <= window.innerWidth')
        act('disable')
        submit()
        act('uninstall')
        submit()
        expect(loc('#module-market')).to_contain_text('已保留数据')
        act('purge')
        loc('[name=confirm]').fill('mod-maintenance')
        submit()
        expect(loc('[data-do=market-purge]')).to_have_count(0)
        act('exit')
        expect(loc('#apps-search')).to_be_visible()
        assert not errors, errors
    finally:
        if errors: print(errors)
        browser.close()
`
