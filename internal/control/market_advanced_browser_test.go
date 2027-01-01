package control

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Uses the authenticated loopback fixture. Only offline publishers are
// registered. All browser requests outside the test origin are aborted.
func TestMarketAdvancedBrowser(t *testing.T) {
	engine := os.Getenv("HOPAXIS_TEST_MARKET_ADVANCED")
	if engine != "webkit" && engine != "chromium" {
		t.Skip("set HOPAXIS_TEST_MARKET_ADVANCED=webkit or chromium")
	}
	opts := lightTestOptions(t)
	pub, _, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Setenv("HOPAXIS_MARKET_REGISTRY", fmt.Sprintf(`[{"kind":"market","id":"first","key":"%x"},{"kind":"market","id":"second","key":"%x"}]`, pub, pub))
	_, _, admin := appTestConsole(t, opts)
	ctx, cancel := context.WithTimeout(t.Context(), 70*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-B", "-c", advancedMarketBrowser)
	cmd.Stdin = strings.NewReader(marketJSON(t, []string{engine, strings.TrimSuffix(admin.base, "/api/v2"), admin.cookie.Value}))
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("browser %v\n%s", e, out)
	}
}

const advancedMarketBrowser = `
import json,sys,zipfile,hashlib
from pathlib import Path
from playwright.sync_api import sync_playwright,expect
engine,origin,token=json.load(sys.stdin)
with sync_playwright() as p:
    driver=getattr(p,engine)
    browser=driver.launch(headless=True,**({} if engine!='chromium' or Path(driver.executable_path).exists() else {'channel':'chrome'}))
    try:
        ctx=browser.new_context(ignore_https_errors=True,locale='zh-CN',service_workers='block',viewport={'width':1360,'height':920},reduced_motion='reduce')
        ctx.route('**/*',lambda r:r.continue_() if r.request.url.startswith(origin+'/') else r.abort())
        ctx.add_cookies([dict(name='__Host-hopaxis',value=token,url=origin+'/',secure=True,httpOnly=True,sameSite='Strict')])
        page=ctx.new_page()
        errors=[]
        page.on('pageerror',lambda e:errors.append(str(e)))
        page.on('response',lambda r:errors.append(str(r.status)+' '+r.url) if r.status>=400 else None)
        page.set_default_timeout(7000)
        loc=page.locator
        def click(selector):
            expect(loc('body.busy')).to_have_count(0)
            loc(selector).click()
            expect(loc('body.busy')).to_have_count(0)
        def act(name):
            click('[data-do="'+name+'"]')
        def submit():
            click('#sheet [type=submit]')
        def close():
            click('#sheet [data-do=close]')
        page.goto(origin+'/admin#apps',wait_until='networkidle')
        act('market-home')
        act('market-registry')
        expect(loc('#sheet [name=choice]')).to_have_count(2)
        for x in loc('#sheet [name=choice]').all():x.check()
        submit()
        expect(loc('.market-sources summary')).to_contain_text("3")
        act('market-release')
        with page.expect_download() as download:submit()
        file=download.value.path()
        expect(loc('#sheet')).to_contain_text(hashlib.sha256(file.read_bytes()).hexdigest())
        with zipfile.ZipFile(file) as z:
            assert 'hopaxis-store-duty-console.json' in z.namelist()
        close()
        act('market-archive')
        loc('#sheet [name=format]').select_option('tgz')
        with page.expect_download() as download:submit()
        file=download.value.path()
        close()
        act('market-upload')
        loc('#sheet [name=source]').select_option('example')
        loc('#sheet [name=bundle]').set_input_files(file)
        submit()
        expect(loc('#sheet-title')).to_have_text('校验通过')
        submit()
        act('apps-store')
        act('plugin-market')
        click('[data-do=plugin-acquire][data-id=duty-console]')
        click('[data-id="duty-console/install"]')
        submit()
        act('plugin-sidebar')
        loc('#sheet [name=s-duty]').check()
        submit()
        page.reload(wait_until="networkidle")
        click('.sidebar [data-do=plugin-sidebar-open]')
        expect(loc('#sheet')).to_contain_text("交班核对")
        with page.expect_download() as download:act('plugin-asset-save')
        assert "收发速率" in download.value.path().read_text()
        click('[data-do=plugin-page-operation][data-id="duty-console/host.traffic"]')
        expect(loc('#sheet [name=operation]')).to_have_value('host.traffic')
        close()
        page.set_viewport_size({'width':360,'height':860})
        page.goto(origin+'/admin#more')
        click('.feature-groups [data-do=plugin-sidebar-open]')
        expect(loc('#sheet')).to_contain_text("值班交接")
        assert loc('#sheet .sheet-body').evaluate("el=>el.scrollWidth<=el.clientWidth+1")
        close()
        assert not errors,errors
    finally:
        browser.close()
`
