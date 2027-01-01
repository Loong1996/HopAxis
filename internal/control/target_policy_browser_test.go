package control

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Uses only the loopback TLS fixture, with real policy handlers and a
// disposable WebKit profile. A mock peer ACKs each assignment in order.
func TestTargetPolicyBrowser(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_TARGET_UI") != "1" {
		t.Skip("enable with HOPAXIS_TEST_TARGET_UI=1 and Python Playwright WebKit")
	}
	f := newSettlementSite(t)
	admin := testConsole(t, f.Server).login(t)
	cur, err := current(f.db)
	settlementCheck(t, err)
	c := cur.Catalog
	c.Services = []spec.Service{
		{ID: "ui-live", Name: "<b>线路</b>", TemplateID: "tpl", Target: "dest.test:443"},
		{ID: "ui-owned", Owner: "portal-test", TemplateID: "tpl", Target: "dest.test:443"},
	}
	submit(t, f.Server, c, cur.Revision)
	targetFinish(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-B", "-c", targetBrowserScript)
	in, _ := json.Marshal([]string{strings.TrimSuffix(admin.base, "/api/v2"), admin.cookie.Value})
	cmd.Stdin = bytes.NewReader(in)
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	settlementCheck(t, cmd.Start())
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("browser: %v\n%s", err, log.String())
			}
			return
		case <-tick.C:
			d, err := active(f.db)
			settlementCheck(t, err)
			if d.Job.ID != "" {
				f.ack(t, d.Job.Nodes[d.Job.Completed])
			}
		}
	}
}

const targetBrowserScript = `
import json, sys
from playwright.sync_api import sync_playwright, expect
origin, token = json.load(sys.stdin)
errors = []
with sync_playwright() as p:
    browser = p.webkit.launch(headless=True)
    try:
        context = browser.new_context(ignore_https_errors=True, locale='zh-CN', service_workers='block')
        context.route('**/*',lambda route: route.continue_() if route.request.url.startswith(origin+'/') else route.abort())
        context.add_cookies([dict(name='__Host-hopaxis',value=token,url=origin+'/',secure=True,httpOnly=True,sameSite='Strict')])
        page = context.new_page()
        page.set_default_timeout(6000)
        page.on('pageerror',lambda e: errors.append(str(e)))
        page.on('response',lambda r: print(r.status,r.url) if r.status>=400 else None)
        loc=page.locator
        page.goto(origin+'/admin#target-policy',wait_until='networkidle')
        expect(loc('#target-policy')).to_contain_text('保存名单不会自动')
        def edit(value,action):
            loc('[data-do=target-edit]').click()
            if value:
                expect(loc('[name=target_mode]')).to_have_value('manual')
                loc('[name=target_mode]').select_option('ordinary')
            else:
                expect(loc('[name=target_mode]')).to_have_value('ordinary')
            loc('[name=targets]').fill(value)
            loc('#sheet button[type=submit]').click()
            expect(loc('#sheet')).to_contain_text(action+' 1')
            expect(loc('#sheet')).to_contain_text('<b>线路</b>')
            loc('#sheet button[type=submit]').click()
            expect(loc('#sheet')).to_be_hidden()
        edit('DEST.TEST.:0443','将停用')
        expect(loc('#target-last')).to_contain_text('部分成功',timeout=10000)
        expect(loc('#target-results')).to_contain_text('联动已停用')
        expect(loc('[data-do=target-keep]')).to_be_visible()
        page.set_viewport_size(dict(width=360,height=780))
        assert page.evaluate('document.documentElement.scrollWidth <= innerWidth+1')
        loc('[data-do=target-retry]').click()
        expect(loc('#sheet')).to_contain_text('未授权托管联动')
        page.keyboard.press('Escape')
        expect(loc('#sheet')).to_be_hidden()
        edit('','将恢复')
        expect(loc('#target-last')).to_contain_text('已完成',timeout=10000)
        expect(loc('#target-policy')).to_contain_text('暂无待处理线路')
        loc('[data-do=method-edit]').click()
        loc('[name=block_method][value="driver/native"]').check()
        loc('[name=target_mode]').select_option('manual')
        loc('#sheet button[type=submit]').click()
        expect(loc('#sheet')).to_contain_text('停用转发方式')
        expect(loc('#sheet')).to_contain_text('命中转发方式')
        loc('#sheet button[type=submit]').click()
        expect(loc('#target-policy')).to_contain_text('全站已停用')
        loc('[data-do=method-edit]').click()
        expect(loc('[name=block_method][value="driver/native"]')).to_be_checked()
        assert page.evaluate('document.documentElement.scrollWidth <= innerWidth+1')
        assert not errors, errors
    finally:
        browser.close()
`
