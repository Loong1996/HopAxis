package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The real TLS mux and web assets run on a loopback fixture. Only the
// simulated enrolled node produces results, including the DNS comparison.
func TestHealthCalendarBrowser(t *testing.T) {
	engine := os.Getenv("HOPAXIS_TEST_PUBLIC_BROWSER")
	if engine != "chromium" && engine != "webkit" {
		t.Skip("set HOPAXIS_TEST_PUBLIC_BROWSER to chromium or webkit")
	}
	s, admin, tick, m := managedCalendarFixture(t)
	m.Policy.Public = []string{"youtube"}
	m.Policy.ReferenceDNS = "45.244.171.4"
	tick(&spec.HealthReport{Manifest: &m}, nil)
	settlementCheck(t, s.db.Update(func(tx *sql.Tx) error { return sampleQualityHosts(tx, time.Now()) }))
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		timer := time.NewTicker(250 * time.Millisecond)
		defer timer.Stop()
		var next *spec.HealthReport
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				response := tick(next, nil)
				next = nil
				if h := response.HealthChecks; h != nil && h.Task != nil {
					x := spec.HealthResult{ID: h.Task.ID, State: "ok", Code: "reachable", HTTP: h.Task.Expected, LatencyMS: 23}
					if h.Task.Scope == "public" {
						x.Code = "public_reachable"
						x.HTTP = 200
						if h.Task.CompareDNS {
							x.DNS = "different"
						}
					}
					next = &spec.HealthReport{Result: &x}
				}
			}
		}
	}()
	input, _ := json.Marshal([]string{strings.TrimSuffix(admin.base, "/api/v2"), admin.cookie.Value, engine, os.Getenv("HOPAXIS_TEST_PUBLIC_CAPTURE")})
	cmd := exec.CommandContext(ctx, "python3", "-B", "-c", qualityBrowserTest)
	cmd.Stdin = strings.NewReader(string(input))
	raw, e := cmd.CombinedOutput()
	cancel()
	<-stopped
	if e != nil {
		t.Fatalf("browser %v\n%s", e, raw)
	}
}

const qualityBrowserTest = `
import sys,json
from pathlib import Path
from playwright.sync_api import sync_playwright,expect
origin,cookie,engine,output=json.load(sys.stdin)
sys.path.insert(0,str(Path.cwd().parents[1]/'scripts'))
from test_ui import launch
with sync_playwright() as p:
    browser=launch(p,engine)
    context=browser.new_context(ignore_https_errors=True,locale='zh-CN',reduced_motion='reduce',viewport={'width':1390,'height':930})
    context.route('**/*',lambda r:r.continue_() if r.request.url.startswith(origin+'/') else r.abort())
    context.add_cookies([dict(name='__Host-hopaxis',value=cookie,url=origin+'/',secure=True,httpOnly=True,sameSite='Strict')])
    page=context.new_page()
    page.set_default_timeout(8000)
    issues=[]
    page.on('pageerror',lambda e:issues.append(str(e)[:90]))
    loc=page.locator
    def go(path):
        page.goto(origin+path,wait_until='networkidle')
        print(path,page.title(),flush=True)
    def click(key):loc('[data-do='+key+']:visible').first.click()
    def submit():loc('#sheet button[type=submit]').click()
    def picture(name):
        assert page.evaluate("Array.from(document.querySelectorAll('#quality-calendar,#sheet[open],.sheet-body,.public-row,.sb-public,#panel-journal')).every(x=>x.scrollWidth<=x.clientWidth+2)"),name
        if output and engine=='chromium':
            path=Path(output)/('calendar-'+engine)
            path.mkdir(exist_ok=True,parents=True)
            page.screenshot(path=path/(name+'.png'))
    try:
        go('/admin#observe')
        click('observe-calendar')
        expect(loc('.quality-grid button')).to_have_count(30)
        expect(loc('#quality-calendar')).to_contain_text('在线 1 分钟')
        loc('.quality-grid button').first.click()
        expect(loc('#quality-calendar')).to_contain_text('当天没有记录')
        loc('.quality-grid button').last.click()
        expect(loc('.quality-graph')).to_be_visible()
        picture('calendar')
        click('close')
        loc('[data-do=observe-view][data-id=link]').click()
        click('observe-path-calendar')
        loc('[name=q_scope]').select_option('segment-0')
        expect(loc('.quality-grid button')).to_have_count(30)
        click('close')
        go('/admin#health-probes')
        click('probe-add')
        loc('[name=probe_alias]').fill('站点健康')
        loc('[name=probe_endpoint]').select_option('1')
        loc('[name=probe_url]').fill('https://status.example.test/health/ready')
        loc('[name=probe_confirm]').check()
        submit()
        expect(loc('[data-probe-id]')).to_have_count(1)
        click('probe-add')
        loc('[name=probe_alias]').fill('固定目标')
        loc('[name=probe_endpoint]').select_option('0')
        submit()
        cards=loc('[data-probe-id]')
        expect(cards).to_have_count(2)
        if engine=='chromium':
            cards.last.drag_to(cards.first)
        else:
            click('probe-up')
        expect(cards.first).to_contain_text('固定目标')
        click('probe-refresh')
        expect(cards.first).to_contain_text('固定目标')
        expect(cards.last).to_contain_text('23 ms',timeout=12000)
        cards.last.locator('[data-do=probe-calendar]').click()
        expect(loc('#quality-calendar')).to_contain_text('成功 1')
        page.set_viewport_size({'width':390,'height':844})
        picture('service-mobile')
        click('close')
        click('public-open')
        loc('[name=public_enabled]').check()
        loc('[name=public_confirm]').check()
        click('public-settings')
        loc('[name=public_service][value=youtube]').check()
        loc('[name=public_compare]').check()
        loc('[name=public_run_ok]').check()
        click('public-run')
        expect(loc('#public-results')).to_contain_text('2/2')
        expect(loc('#public-results')).to_contain_text('解析结果不同')
        loc('#public-results').scroll_into_view_if_needed()
        picture('dns-mobile')
        click('close')
        go('/admin#statusboard')
        click('metrics-config')
        loc('[name=slug]').fill('/north/site-1')
        click('metrics-add')
        loc('[data-metrics-host] [name=alias]').fill('北区')
        loc('[data-metrics-host] [name=hours]').select_option('720')
        loc('[data-metrics-host] [name=receive]').check()
        submit()
        submit()
        expect(loc('#sheet a[href="/north/site-1"]')).to_be_visible()
        go('/north/site-1')
        loc('#metrics-output a').first.click()
        expect(loc('.metric-table')).to_contain_text('接收速率')
        expect(loc('.metric-table')).not_to_contain_text('内存')
        expect(loc('.spark svg')).to_be_visible()
        loc('#metric-window').select_option('24')
        picture('public-mobile')
        go('/admin#support-pack')
        loc('#panel-journal summary').first.click()
        loc('[name=log_area]').select_option('monitor')
        click('logs-filter')
        expect(loc('#panel-events')).to_contain_text('监控与诊断')
        picture('logs-mobile')
        with page.expect_download() as pending:click('logs-save')
        rows=json.loads(pending.value.path().read_text())
        assert rows and all(row['area']=='monitor' for row in rows)
        click('logs-clear')
        submit()
        expect(loc('#panel-events')).to_contain_text('匹配 0 条')
        assert not issues,issues
    except Exception:
        print(issues,page.locator('body').inner_text()[-800:],flush=True)
        raise
    finally:
        browser.close()
`
