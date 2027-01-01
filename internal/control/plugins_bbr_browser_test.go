package control

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Exercise actual TLS handlers and the bundled dashboard on loopback. The
// in-memory peer never starts a Node process or touches system parameters.
func TestPluginBBRBrowser(t *testing.T) {
	engine := os.Getenv("HOPAXIS_TEST_BBR_UI")
	if engine != "webkit" && engine != "chromium" {
		t.Skip("set HOPAXIS_TEST_BBR_UI=webkit or chromium with Python Playwright")
	}
	f := newBBRTestPeer(t)
	f.report.Status.Drivers = append(f.report.Status.Drivers, spec.PluginBBRAdvanced,
		spec.PluginBBRAuto, spec.PluginBBRHost+"docker-00112233445566778899aabbccddeeff")
	f.current.TCPKeepaliveTime = "7200"
	f.exchange(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-B", "-c", bbrBrowserScript)
	in, _ := json.Marshal([]string{engine, strings.TrimSuffix(f.admin.base, "/api/v2"), f.admin.cookie.Value})
	cmd.Stdin = bytes.NewReader(in)
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	tick := time.NewTicker(130 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("browser: %v\n%s", err, log.String())
			}
			if !slices.Equal(f.actions, []string{spec.PluginPlan, spec.PluginApply, spec.PluginRestore,
				spec.PluginInspect, spec.PluginApply, spec.PluginRestore}) || f.stored != nil || f.original != nil {
				t.Fatal("unexpected state", f.actions, f.stored)
			}
			return
		case <-tick.C:
			f.ack(t)
		}
	}
}

const bbrBrowserScript = `
import json,os,re,sys
from pathlib import Path
from playwright.sync_api import sync_playwright,expect
engine,origin,token=json.load(sys.stdin)
errors=[]
with sync_playwright() as p:
    driver=getattr(p,engine)
    opts={} if engine!='chromium' or Path(driver.executable_path).exists() else {'channel':'chrome'}
    browser=driver.launch(headless=True,**opts)
    try:
        ctx=browser.new_context(ignore_https_errors=True,locale='zh-CN',service_workers='block',
                                viewport={'width':1280,'height':900},reduced_motion='reduce')
        ctx.route('**/*', lambda r:r.continue_() if r.request.url.startswith(origin+'/') else r.abort())
        ctx.add_cookies([dict(name='__Host-hopaxis',value=token,url=origin+'/',secure=True,httpOnly=True,sameSite='Strict')])
        page=ctx.new_page()
        page.set_default_timeout(8000)
        page.on('pageerror',lambda e:errors.append(str(e)))
        page.on('response',lambda r:errors.append(str(r.status)+' '+r.url) if r.status>=400 else None)
        loc=page.locator
        def ready():
            expect(loc('body.busy')).to_have_count(0)
        def fit():
            overflow=page.evaluate("""Array.from(document.querySelectorAll(
                'html,main,#plugin-center,dialog[open],dialog[open] .sheet-body,#bbr-extra'))
                .filter(x=>x.scrollWidth>x.clientWidth+1).map(x=>x.className+' '+x.scrollWidth+'/'+x.clientWidth)""")
            assert not overflow,overflow
        def shot(name):
            folder=os.getenv('HOPAXIS_TEST_BBR_SCREENSHOTS')
            if folder and engine=='chromium':
                page.screenshot(path=Path(folder)/('bbr-'+name+'.png'),caret='initial')
        def click(selector):
            ready()
            loc(selector).click()
        def submit():
            click('#sheet [type=submit]')
            ready()
        def tab(name):
            click('[data-do=plugin-tab][data-id="'+name+'"]')
        def receipt(text):
            expect(loc('#sheet')).to_be_hidden()
            for _ in range(30):
                click('[data-do=plugin-refresh]')
                ready()
                if text in loc('#plugin-center .record').first.inner_text():
                    break
                page.wait_for_timeout(80)
            expect(loc('#plugin-center .record').first).to_contain_text(text)
            fit()
        page.goto(origin+'/admin#plugins',wait_until='networkidle')
        click('[data-id="bbr/install"]')
        submit()
        click('[data-id="bbr/bbr.plan"]')
        loc('#sheet [name=node]').select_option('ix')
        expect(loc('#bbr-legacy')).to_be_visible()
        expect(loc('#sheet [name=persist]')).to_be_disabled()
        loc('#sheet [name=node]').select_option('a')
        expect(loc('#bbr-extra')).to_be_visible()
        expect(loc('#sheet [name=persist]')).not_to_be_checked()
        click('#bbr-text summary')
        loc('#sheet [name=tuning_text]').fill('net.ipv4.tcp_keepalive_time = 600')
        loc('#sheet [name=tcp_rmem]').fill('4096 1 4096')
        submit()
        expect(loc('#sheet-error')).to_contain_text('4096')
        loc('#sheet [name=tcp_rmem]').fill('4096 131072 16777216')
        loc('#sheet [name=tcp_wmem]').fill('4096 16384 8388608')
        loc('#sheet [name=tcp_mtu_probing]').select_option('1')
        loc('#sheet [name=tcp_fastopen]').select_option('0')
        loc('#sheet [name=persist]').check()
        expect(loc('#sheet-error')).to_be_hidden()
        fit()
        shot('plan')
        page.set_viewport_size(dict(width=320,height=710))
        fit()
        submit()
        receipt('专用启动文件尚未创建')
        tab('plans')
        expect(loc('#plugin-center')).to_contain_text('TCP Fast Open 0')
        expect(loc('#plugin-center')).to_contain_text('保活空闲秒数 600')
        expect(loc('#plugin-center')).to_contain_text('写入启动配置')
        fit()
        for action,title,result in [('apply','创建专用文件','已核验专用启动文件'),('restore','还原至无专用文件','专用启动文件尚未创建')]:
            tab('store')
            click('[data-id="bbr/bbr.'+action+'"]')
            submit()
            expect(loc('#sheet')).to_contain_text(title)
            expect(loc('#sheet')).to_contain_text('/etc/sysctl.d/99-hopaxis-bbr.conf')
            expect(loc('#sheet')).to_contain_text('16777216')
            expect(loc('#sheet')).to_contain_text('TCP Fast Open')
            expect(loc('#sheet')).to_contain_text('保活空闲秒数')
            fit()
            shot(action+'-mobile')
            loc('#sheet [name=confirm_node]').fill('a')
            submit()
            expect(loc('#sheet')).to_be_visible()
            loc('#sheet [name=confirm_persist]').check()
            submit()
            receipt(result)
            if action=='apply':
                expect(loc('#toast.visible')).to_have_count(0)
                shot('managed')
                loc('#plugin-center .record .plugin-guide summary').first.click()
                expect(loc('#plugin-center .record').first).to_contain_text('还原目标')
                fit()
        # The quick action must inspect without overwriting the manual plan.
        tab('store')
        click('[data-do=bbr-quick]')
        expect(loc('#sheet [type=submit]')).to_be_disabled()
        expect(loc('#sheet [name=persist]')).to_be_checked()
        loc('#sheet [name=confirm_node]').select_option('ix')
        expect(loc('#bbr-install-host')).to_have_value(re.compile(r"^sudo sh ./setup-bbr.sh install --offline \. --id ix --fingerprint [a-f0-9]{64}$"))
        expect(loc('#sheet [type=submit]')).to_be_disabled()
        fit()
        loc('#sheet [name=confirm_node]').select_option('a')
        expect(loc('#bbr-quick')).to_contain_text('Docker 宿主机')
        expect(loc('#sheet [name=confirm_persist]')).not_to_be_checked()
        loc('#sheet [name=persist]').uncheck()
        expect(loc('#bbr-quick')).to_contain_text('只修改运行参数')
        expect(loc('#sheet [name=confirm_persist]')).to_have_count(0)
        loc('#sheet [name=persist]').check()
        expect(loc('#sheet [name=confirm_persist]')).to_be_visible()
        fit()
        shot('quick-mobile')
        loc('#sheet [name=confirm_persist]').check()
        submit()
        expect(loc('#plugin-center .record').first).to_contain_text('已核验专用启动文件')
        tab('plans')
        expect(loc('#plugin-center')).to_contain_text('保活空闲秒数 600')
        tab('store')
        click('[data-id="bbr/bbr.restore"]')
        submit()
        loc('#sheet [name=confirm_node]').fill('a')
        loc('#sheet [name=confirm_persist]').check()
        submit()
        receipt('专用启动文件尚未创建')
        assert not errors,errors
    finally:
        if errors: print(errors)
        browser.close()
`
