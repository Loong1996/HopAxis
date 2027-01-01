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
)

// Run against a real TLS mux, isolated SQLite and two fresh portal sessions.
// The only simulated component is the Node acknowledging assignments.
func TestCommerceInventoryBrowser(t *testing.T) {
	engine := os.Getenv("HOPAXIS_TEST_INVENTORY_UI")
	if engine != "webkit" && engine != "chromium" {
		t.Skip("set HOPAXIS_TEST_INVENTORY_UI=webkit or chromium with Python Playwright")
	}
	f := newMeteredStockSite(t)
	line := f.openLine(t, grantStock(f.stock(t, 0, 0, 0, -1), f.user, "line-a"))
	f.closeLine(t, line)
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-B", "-c", inventoryBrowserScript)
	payload, err := json.Marshal([]string{engine, strings.TrimSuffix(f.admin.base, "/api/v2"), f.admin.cookie.Value, f.alice.cookie.Value, f.bob.cookie.Value, f.user})
	settlementCheck(t, err)
	cmd.Stdin = bytes.NewReader(payload)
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
				t.Fatalf("%v\n%s", err, log.String())
			}
			f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE state='completed'")
			f.stock(t, 1, 0, 1, 1)
			return
		case <-tick.C:
			d, err := active(f.db)
			settlementCheck(t, err)
			if d.Job.ID != "" {
				f.ack(t, d.Job.Nodes[d.Job.Completed])
				settlementCheck(t, f.meteredReconcile())
				settlementCheck(t, f.commerceReconcile())
			}
		}
	}
}

const inventoryBrowserScript = `
import json,sys
from pathlib import Path
from playwright.sync_api import expect,sync_playwright
engine,origin,admin,alice,bob,user=json.load(sys.stdin)
errors=[]
with sync_playwright() as p:
    driver=getattr(p,engine)
    opts={} if engine!='chromium' or Path(driver.executable_path).exists() else {'channel':'chrome'}
    browser=driver.launch(headless=True,**opts)
    def session(token,path,portal=False):
        ctx=browser.new_context(ignore_https_errors=True,locale='zh-CN',service_workers='block',reduced_motion='reduce')
        ctx.route('**/*',lambda r:r.continue_() if r.request.url.startswith(origin+'/') else r.abort())
        name='__Host-hopaxis-user' if portal else '__Host-hopaxis'
        ctx.add_cookies([dict(name=name,value=token,url=origin+'/',secure=True,httpOnly=True,sameSite='Strict')])
        page=ctx.new_page()
        page.on('pageerror',lambda err: errors.append(str(err)))
        page.on('response',lambda r: errors.append(str(r.status)+' '+r.url) if r.status>=400 else None)
        page.set_default_timeout(6000)
        page.goto(origin+path,wait_until='networkidle')
        return page
    def act(page,name):
        expect(page.locator('body.busy')).to_have_count(0)
        page.locator('[data-do='+name+']').click()
    def submit(page,twice=True):
        for _ in range(2 if twice else 1):
            expect(page.locator('body.busy')).to_have_count(0)
            page.locator('#sheet [type=submit]').click()
        expect(page.locator('#sheet')).to_be_hidden()
    try:
        manager=session(admin,'/admin#metered')
        loc=manager.locator
        act(manager,'metered-inventory')
        loc('#sheet [name=stock]').fill('1')
        loc('#sheet [name=rule_limit]').fill('1')
        submit(manager)
        expect(loc('#metered-inventory')).to_contain_text('剩余名额 0')
        act(manager,'metered-restock')
        submit(manager)
        expect(loc('#metered-inventory')).to_contain_text('剩余名额 1')
        act(manager,'metered-grant')
        loc('#sheet [name=account]').select_option(user)
        loc('#sheet [name=service]').select_option('line-b')
        loc('#sheet [type=submit]').click()
        expect(loc('#sheet-error')).to_contain_text('规则上限')
        manager.keyboard.press('Escape')
        act(manager,'metered-delete')
        expect(loc('#sheet')).to_contain_text('确认删除')
        submit(manager,False)
        manager.goto(origin+'/admin#metered',wait_until='networkidle')
        manager.reload(wait_until='networkidle')
        expect(loc('#metered-inventory')).to_contain_text('剩余名额 2')
        act(manager,'metered-grant')
        loc('#sheet [name=account]').select_option(user)
        loc('#sheet [name=service]').select_option('line-b')
        submit(manager)
        customer=session(alice,'/portal',True)
        customer.locator('#portal-group-card').click()
        customer.locator('[data-do=tab][data-id=metered]').click()
        expect(customer.locator('#metered-portal')).to_contain_text('本账户持有规则 1 / 1')
        manager.goto(origin+'/admin#commerce',wait_until='networkidle')
        manager.reload(wait_until='networkidle')
        loc('[data-do=biz-section][data-id=plans]').click()
        act(manager,'biz-offer')
        loc('#sheet [name=name]').fill('Limited')
        loc('#sheet [name=price]').fill('1')
        loc('#sheet [name=public]').check()
        loc('#sheet [name=stock_mode]').select_option('sold')
        loc('#sheet [name=stock]').fill('2')
        loc('#sheet [name=max_quantity]').fill('2')
        submit(manager)
        expect(loc('#commerce')).to_contain_text('剩余可购期数 2')
        customer.set_viewport_size(dict(width=375,height=820))
        customer.reload(wait_until='networkidle')
        customer.locator('[data-do=tab][data-id=plans]').click()
        expect(customer.locator('#portal-plans')).to_contain_text('剩余可购期数 2')
        act(customer,'buy')
        customer.locator('#sheet [name=quantity]').fill('2')
        submit(customer,False)
        guest=session(bob,'/portal',True)
        guest.locator('[data-do=tab][data-id=plans]').click()
        expect(guest.locator('#portal-plans')).to_contain_text('已售罄')
        expect(guest.locator('[data-do=buy]')).to_have_count(0)
        manager.reload(wait_until='networkidle')
        loc('[data-do=biz-section][data-id=plans]').click()
        expect(loc('#commerce')).to_contain_text('累计售出 2')
        act(manager,'biz-restock')
        submit(manager)
        guest.reload(wait_until='networkidle')
        guest.locator('[data-do=tab][data-id=plans]').click()
        expect(guest.locator('#portal-plans')).to_contain_text('剩余可购期数 1')
        expect(guest.locator('[data-do=buy]')).to_have_count(1)
        assert customer.evaluate('document.documentElement.scrollWidth <= innerWidth+1')
        assert not errors,errors
    finally:
        if errors: print(errors)
        browser.close()
`
