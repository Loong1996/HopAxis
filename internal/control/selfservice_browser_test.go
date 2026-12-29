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
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		tick := time.NewTicker(120 * time.Millisecond)
		defer tick.Stop()
		report := spec.Report{Status: spec.NodeStatus{ID: "ix", Drivers: []string{"native"}}}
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
	cmd := exec.CommandContext(ctx, "python3", "-c", selfBrowserScript)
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

const selfBrowserScript = `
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
    page.goto(origin+'/#selfservice',wait_until='networkidle')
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
    loc('[data-do=tab][data-id=selfservice]').click()
    loc('[data-do=self-create]').click()
    loc('#sheet [name=name]').fill('测试 <b>名称</b>')
    loc('#sheet [name=port]').fill('20001')
    submit()
    expect(loc('#selfservice-portal')).to_contain_text('10.1.0.2:20001',timeout=9000)
    expect(loc('#selfservice-portal strong')).to_have_text('测试 <b>名称</b>')
    loc('[data-do=self-edit]').click()
    loc('#sheet [name=port]').fill('20002')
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
