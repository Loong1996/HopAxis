package control

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The controller and web app are real. This test-only authenticated peer
// returns labelled local samples and never performs DNS or public requests.
func TestHealthPublicBrowser(t *testing.T) {
	engine := os.Getenv("HOPAXIS_TEST_PUBLIC_BROWSER")
	if engine != "chromium" && engine != "webkit" {
		t.Skip("set HOPAXIS_TEST_PUBLIC_BROWSER to chromium or webkit")
	}
	s, _ := fixture(t)
	node := join(t, s, "a")
	admin := testConsole(t, s).login(t)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	done := make(chan error, 1)
	announced := make(chan struct{}, 1)
	go func() {
		tick := time.NewTicker(75 * time.Millisecond)
		defer tick.Stop()
		r := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"native", spec.HealthFeature}}, HealthChecks: &spec.HealthReport{Manifest: &spec.HealthManifest{State: "ready", Policy: spec.HealthPermission{Version: 1, Public: spec.HealthPublicIDs()}}}}
		count := 0
		for {
			select {
			case <-ctx.Done():
				done <- nil
				return
			case <-tick.C:
			}
			reply, e := s.exchange(node, r)
			if e != nil {
				done <- e
				return
			}
			if r.HealthChecks != nil && r.HealthChecks.Manifest != nil {
				announced <- struct{}{}
			}
			r.HealthChecks = nil
			if reply.HealthChecks == nil || reply.HealthChecks.Task == nil {
				continue
			}
			job := reply.HealthChecks.Task
			samples := []spec.HealthResult{
				{State: "ok", Code: "public_reachable", HTTP: 200, LatencyMS: 22},
				{State: "ok", Code: "public_available", HTTP: 200, Region: "HK", LatencyMS: 31},
				{State: "ok", Code: "public_region", HTTP: 451, Region: "US", LatencyMS: 115},
				{State: "ok", Code: "public_login", HTTP: 401, LatencyMS: 78},
				{State: "ok", Code: "public_unknown", HTTP: 503, LatencyMS: 44},
				{State: "failed", Code: "network", LatencyMS: 100},
				{State: "unavailable", Code: "family"},
			}
			sample := samples[count%len(samples)]
			sample.ID = job.ID
			count++
			r.HealthChecks = &spec.HealthReport{Result: &sample}
		}
	}()
	select {
	case <-announced:
	case e := <-done:
		t.Fatal(e)
	case <-time.After(10 * time.Second):
		t.Fatal("no fixture reply")
	}
	input, _ := json.Marshal([]string{strings.TrimSuffix(admin.base, "/api/v2"), admin.cookie.Value, engine, os.Getenv("HOPAXIS_TEST_PUBLIC_CAPTURE")})
	cmd := exec.CommandContext(ctx, "python3", "-B", "-c", publicBrowserTest)
	cmd.Stdin = strings.NewReader(string(input))
	output, err := cmd.CombinedOutput()
	cancel()
	if e := <-done; e != nil {
		t.Error(e)
	}
	if err != nil {
		t.Fatalf("browser %v\n%s", err, output)
	}
}

const publicBrowserTest = `
import sys,json
from pathlib import Path
from playwright.sync_api import sync_playwright,expect
origin,cookie,engine,output=json.load(sys.stdin)
sys.path.insert(0,str(Path.cwd().parents[1]/'scripts'))
from test_ui import launch
with sync_playwright() as p:
    browser=launch(p,engine)
    context=browser.new_context(ignore_https_errors=True,locale='zh-CN',reduced_motion='reduce',viewport={'width':1380,'height':940})
    context.route('**/*',lambda r:r.continue_() if r.request.url.startswith(origin+'/') else r.abort())
    context.add_cookies([dict(name='__Host-hopaxis',value=cookie,url=origin+'/',secure=True,httpOnly=True,sameSite='Strict')])
    page=context.new_page()
    page.set_default_timeout(10000)
    issues=[]
    page.on('pageerror',lambda e:issues.append(str(e)[:80]))
    loc=page.locator
    def click(key):loc('[data-do='+key+']:visible').first.click()
    def picture(name):
        if output:
            path=Path(output)/('public-'+engine)
            path.mkdir(exist_ok=True,parents=True)
            assert page.evaluate("Array.from(document.querySelectorAll('#sheet,.sheet-body,.public-row')).every(x=>x.scrollWidth<=x.clientWidth+1)")
            page.screenshot(path=path/(name+'.png'))
    page.goto(origin+'/admin#health-probes',wait_until='networkidle')
    click('public-open')
    loc('[name=public_enabled]').check()
    loc('[name=public_confirm]').check()
    click('public-settings')
    expect(loc('[name=public_service]')).to_have_count(12)
    for choice in loc('[name=public_service]').all():choice.check()
    loc('[name=public_run_ok]').check()
    picture('local-samples-approved')
    click('public-run')
    box=loc('#public-results')
    expect(box).to_contain_text('24/24',timeout=25000)
    for text in ('入口可达','明确可用','地区受限','需要登录或验证','无法判断','网络故障','该地址族不可用'):
        expect(box).to_contain_text(text)
    box.locator('.public-row').nth(3).scroll_into_view_if_needed()
    picture('local-samples')
    click('close')
    page.set_viewport_size({'width':390,'height':844})
    page.evaluate("localStorage.setItem('hopaxis-language','en')")
    page.reload(wait_until='networkidle')
    click('public-open')
    expect(box).to_contain_text('Region restricted')
    box.locator('.public-row').nth(3).scroll_into_view_if_needed()
    picture('local-samples-mobile-en')
    assert not issues,issues
    browser.close()
`
