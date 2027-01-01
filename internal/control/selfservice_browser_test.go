package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Optional integration smoke test, using the same Python Playwright dependency
// as scripts/test_modules.py. All state and browser sessions are disposable.
func TestSelfServiceBrowser(t *testing.T) {
	runSelfBrowser(t, selfBrowserScript)
}

func TestSelfSelectionBrowser(t *testing.T) {
	runSelfBrowser(t, selfSelectionScript)
}

func runSelfBrowser(t *testing.T, script string) {
	t.Helper()
	if os.Getenv("HOPAXIS_TEST_SELFSERVICE_UI") != "1" {
		t.Skip("set HOPAXIS_TEST_SELFSERVICE_UI=1 with Playwright WebKit installed")
	}
	s, _, _ := commerceConfirmationFixture(t)
	peer := join(t, s, "ix")
	browser := testConsole(t, s)
	admin := browser.login(t)
	var uid string
	if err := s.db.Update(func(tx *sql.Tx) error {
		var err error
		uid, err = commerceCreate(tx, "self@example.test", []byte("x"), "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if err := s.commerceSession(w, uid); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		tick := time.NewTicker(120 * time.Millisecond)
		defer tick.Stop()
		report := spec.Report{Status: spec.NodeStatus{ID: "ix", Drivers: []string{"native", "limits-v1", spec.SelfTargetFeature, spec.AddressFamilyFeature}}}
		for {
			select {
			case <-ctx.Done():
				done <- nil
				return
			case <-tick.C:
				rep, err := s.exchange(peer, report)
				if err != nil {
					done <- err
					return
				}
				if rep.Target != nil {
					report.Applied, report.Operation = rep.Target.Generation, rep.Target.Operation
				}
			}
		}
	}()
	cmd := exec.CommandContext(ctx, "python3", "-c", script)
	input, _ := json.Marshal([]string{strings.TrimSuffix(browser.base, "/api/v2"), admin.cookie.Value, w.Result().Cookies()[0].Value})
	cmd.Stdin = strings.NewReader(string(input))
	output, err := cmd.CombinedOutput()
	cancel()
	if e := <-done; e != nil {
		t.Error(e)
	}
	if err != nil {
		t.Fatalf("browser: %v\n%s", err, output)
	}
}

// Exercise the same responsive navigation a customer sees. Shared by the
// embedded portal test scripts run from the control package directory.
const browserPortalMenu = `
from pathlib import Path
import sys
sys.path.insert(0, str(Path('../../scripts').resolve()))
from test_ui import menu_item
def portalTab(page,key):
    menu_item(page,key,'#portal-nav').click()
`

const selfBrowserStart = browserPortalMenu + `
import sys, json
from playwright.sync_api import sync_playwright, expect
origin,admin,user=json.load(sys.stdin)
with sync_playwright() as p:
    browser=p.webkit.launch(headless=True)
    context=browser.new_context(ignore_https_errors=True,locale='zh-CN')
    context.route('**/*',lambda route: route.continue_() if route.request.url.startswith(origin+'/') else route.abort())
    context.add_cookies([dict(name=name,value=value,url=origin+'/',secure=True,httpOnly=True,sameSite='Strict') for name,value in (('__Host-hopaxis',admin),('__Host-hopaxis-user',user))])
    page=context.new_page()
    page.set_default_timeout(6000)
    page.on('pageerror',lambda err: print(err))
    page.on('response',lambda r: print(r.status,r.url) if r.status>=400 else None)
    loc=page.locator
    def submit():
        loc('#sheet button[type=submit]').click()
        expect(loc('#sheet')).to_be_hidden()
`

const selfBrowserScript = selfBrowserStart + `
    page.goto(origin+'/admin#selfservice',wait_until='networkidle')
    loc('[data-do=self-admin-edit]').click()
    loc('[name=first]').fill('20001')
    loc('[name=last]').fill('20003')
    for key,label in [('templates','入口'),('destinations','落地')]:
        loc('#sheet [name='+key+']').check()
        loc('#sheet [name='+key+'0]').fill(label)
    submit()
    expect(loc('#self-admin')).to_contain_text('已授权')
    page.set_viewport_size(dict(width=390,height=844))
    page.goto(origin+'/portal',wait_until='networkidle')
    portalTab(page,'selfservice')
    loc('[data-do=self-create]').click()
    loc('#sheet [name=name]').fill('测试 <b>名称</b>')
    loc('#sheet [name=port]').fill('20001')
    submit()
    expect(loc('#selfservice-portal')).to_contain_text('10.1.0.2:20001',timeout=9000)
    expect(loc('#selfservice-portal strong')).to_have_text('测试 <b>名称</b>')
    loc('[data-do=self-edit]').click()
    loc('#sheet [name=port]').fill('20002')
    loc('[data-self-preview]').click()
    expect(loc('[data-self-proposed]')).to_have_text('20002')
    with page.expect_response(lambda r:r.request.method=='POST' and r.url.endswith('/portal/selfservice')):
        loc('[data-self-recheck]').click()
    expect(loc('[data-self-proposed]')).to_have_text('20002')
    submit()
    expect(loc('#selfservice-portal')).to_contain_text('10.1.0.2:20002',timeout=9000)
    loc('[data-do=self-stop]').click()
    submit()
    expect(loc('#selfservice-portal .status')).to_have_text('已停用',timeout=9000)
    loc('[data-do=self-delete]').click()
    submit()
    expect(loc('#selfservice-portal')).to_contain_text('暂无规则')
    browser.close()
`

const selfSelectionScript = selfBrowserStart + `
    page.goto(origin+'/admin#commerce',wait_until='networkidle')
    loc('[data-do=biz-section][data-id=plans]').click()
    loc('[data-do=biz-offer]').click()
    loc('#sheet [name=name]').fill('随机选号套餐')
    loc('[data-self-wizard] summary').click()
    loc('[name=quick_label]').fill('公开入口')
    loc('[name=quick_first]').fill('20001')
    loc('[name=quick_last]').fill('20003')
    loc('[name=quick_limit]').fill('0')
    loc('[name=quick_addresses]').fill('45.244.171.0/24')
    loc('[data-self-fill]').click()
    expect(loc('[name=sp_random]')).to_be_checked()
    expect(loc('[name=sp_manual]')).not_to_be_checked()
    expect(loc('[name=sp_auto]')).not_to_be_checked()
    expect(loc('#sheet [name=public]')).to_be_checked()
    loc('#sheet [name=price]').fill('0')
    loc('#sheet button[type=submit]').click()
    expect(loc('#sheet-title')).to_have_text('确认发布')
    submit()
    expect(loc('#commerce')).to_contain_text('随机选号套餐')
    page.set_viewport_size(dict(width=390,height=844))
    page.goto(origin+'/portal',wait_until='networkidle')
    portalTab(page,'plans')
    loc('[data-do=buy]').click()
    submit()
    portalTab(page,'selfservice')
    expect(loc('#selfservice-portal')).to_contain_text('随机选号套餐')
    expect(loc('.self-rule')).to_have_count(0)
    loc('[data-do=self-create]').click()
    expect(loc('#sheet [name=port]')).to_be_hidden()
    loc('#sheet [name=name]').fill('只随机')
    loc('#sheet [name=target_host]:visible').fill('45.244.171.3')
    loc('#sheet [name=target_port]:visible').fill('443')
    loc('#sheet [name=listen_family]').select_option('ipv4')
    expect(loc('#sheet [name=target_family]')).to_have_value('')
    loc('#sheet [name=target_family]').select_option('ipv4')
    loc('#sheet button[type=submit]').click()
    expect(loc('[data-self-proposed]')).to_be_visible()
    old=loc('[data-self-proposed]').inner_text()
    loc('[data-self-reroll]').click()
    expect(loc('[data-self-proposed]')).not_to_have_text(old)
    chosen=loc('[data-self-proposed]').inner_text()
    assert chosen in ('20001','20002','20003')
    assert loc('.sheet-body').evaluate('el=>el.scrollWidth<=el.clientWidth+1')
    submit()
    expect(loc('.self-rule')).to_contain_text('10.1.0.2:'+chosen,timeout=9000)
    expect(loc('.self-rule')).to_contain_text('入口监听 · IPv4 → 目标连接 · IPv4')
    loc('[data-do=self-edit]').click()
    expect(loc('#sheet [name=listen_family]')).to_have_value('ipv4')
    expect(loc('#sheet [name=target_family]')).to_have_value('ipv4')
    loc('#sheet [name=allocation]').select_option('random')
    loc('#sheet button[type=submit]').click()
    expect(loc('[data-self-proposed]')).to_be_visible()
    changed=loc('[data-self-proposed]').inner_text()
    assert changed!=chosen
    submit()
    expect(loc('.self-rule')).to_contain_text('10.1.0.2:'+changed,timeout=9000)
    # Give the same template a second, independently checked source.
    page.goto(origin+'/admin#selfservice',wait_until='networkidle')
    loc('[data-do=self-admin-edit]').click()
    loc('#sheet [name=destination_mode]').select_option('custom')
    for k,v in [('first','20001'),('last','20003'),('target_ports','443'),('addresses','45.244.171.3')]:
        loc('#sheet [name='+k+']').fill(v)
    for k in ['templates','auto','random']:
        loc('#sheet [name='+k+']').check()
    loc('#sheet [name=templates0]').fill('临时入口')
    submit()
    expect(loc('#self-admin')).to_contain_text('临时入口')
    page.goto(origin+'/portal',wait_until='networkidle')
    portalTab(page,'selfservice')
    loc('[data-do=self-copy]').click()
    loc('#sheet [name=allocation]').select_option('random')
    expect(loc('[data-self-pick]')).to_have_count(2)
    loc('[data-self-pick=manual]').click()
    expect(loc('#sheet [name=source]')).to_have_value('manual')
    expect(loc('#sheet [name=target_host]:visible')).to_have_value('45.244.171.3')
    loc('#sheet [data-do=back]').click()
    loc('[data-do=self-move]').click()
    expect(loc('#sheet [name=source]')).to_have_value('manual')
    loc('#sheet button[type=submit]').click()
    expect(loc('[data-self-proposed]')).to_have_text(changed)
    submit()
    expect(loc('.self-rule')).to_contain_text('临时入口',timeout=9000)
    page.goto(origin+'/admin#selfservice',wait_until='networkidle')
    loc('[data-do=self-admin-revoke]').click()
    submit()
    expect(loc('.self-rule')).to_contain_text('授权已撤回',timeout=9000)
    page.goto(origin+'/portal',wait_until='networkidle')
    portalTab(page,'selfservice')
    loc('[data-do=self-move]').click()
    loc('#sheet button[type=submit]').click()
    expect(loc('[data-self-proposed]')).to_be_visible()
    submit()
    expect(loc('.self-rule')).to_contain_text('公开入口',timeout=9000)
    expect(loc('.self-rule')).to_contain_text('已确认',timeout=9000)
    browser.close()
`
