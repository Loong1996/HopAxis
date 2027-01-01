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

// Use the TLS test console and separate browser cookie jars. No third-party
// requests, live providers, browser extensions or production credentials.
func TestV24StoreBrowser(t *testing.T) {
	engine := os.Getenv("HOPAXIS_TEST_INVENTORY_UI")
	if engine != "webkit" && engine != "chromium" {
		t.Skip("requires HOPAXIS_TEST_INVENTORY_UI=webkit or chromium")
	}
	f, p := selfMeteredFixture(t)
	setRuleMetering(t, f, p)
	cur, _ := selfCurrent(t, f)
	plan := commercePlan{Name: "自助套餐", Self: &selfProduct{Grant: testCustomerGrant()}, Days: 2, Price: 50, Public: true}
	plan = accessRead[commercePlan](t, inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "offer", Revision: &cur.Revision, Plan: plan}, 200))
	f.plan = plan.ID
	productPurchase(t, f, f.user, f.alice)
	f.offer(t, "subscription", 2)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	payload, e := json.Marshal([]string{engine, strings.TrimSuffix(f.admin.base, "/api/v2"), f.admin.cookie.Value, f.alice.cookie.Value})
	settlementCheck(t, e)
	cmd := exec.CommandContext(ctx, "python3", "-B", "-c", storeBrowserScript)
	cmd.Stdin = bytes.NewReader(payload)
	out, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatalf("browser %v: %s", e, out)
	}
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE kind='contract' AND state='completed'")
}

const storeBrowserScript = `
import json,sys
from pathlib import Path
from playwright.sync_api import sync_playwright,expect
engine,origin,admin,user=json.load(sys.stdin)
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
        page.on('pageerror',lambda e:errors.append(str(e)))
        page.on('response',lambda r:errors.append(str(r.status)+' '+r.url) if r.status>=400 else None)
        page.set_default_timeout(6500)
        page.goto(origin+path,wait_until='networkidle')
        return page
    def act(page,name,id=None):
        expect(page.locator('body.busy')).to_have_count(0)
        page.locator('[data-do='+name+']'+('[data-id='+id+']' if id else '')).click()
    def submit(page):
        expect(page.locator('body.busy')).to_have_count(0)
        page.locator('#sheet [type=submit]').click()
    def saved(page):
        submit(page)
        expect(page.locator('#sheet')).to_be_hidden()
    try:
        m=session(admin,'/admin#commerce')
        loc=m.locator
        act(m,'biz-section','plans')
        act(m,'biz-store')
        expect(loc('[data-store-list=plans] li').first).to_contain_text('Limited')
        loc('[data-store-list=plans] [data-move=down]').first.click()
        expect(loc('[data-store-list=plans] li').first).to_contain_text('自助套餐')
        saved(m)
        act(m,'biz-section','orders')
        act(m,'biz-contract')
        loc('[name=contract_price]').fill('0.33')
        loc('[name=contract_time]').select_option('extend')
        loc('[name=contract_extend]').fill('3')
        loc('[name=contract_limit]').fill('2')
        loc('[name=contract_note]').fill('调整本份续费价')
        loc('[name=contract_confirm]').check()
        saved(m)
        expect(loc('#commerce')).to_contain_text('0.33')
        act(m,'biz-section','plans')
        act(m,'biz-offer')
        loc('#sheet [name=name]').fill('比例价')
        loc('#sheet [name=price]').fill('1.00')
        loc('#sheet [name=days]').fill('30')
        loc('#sheet [name=public]').check()
        loc('#sheet [name=stock_mode]').select_option('subscription')
        act(m,'biz-add-period')
        loc('[name=period_days]').fill('90')
        loc('[name=period_kind]').select_option('ratio')
        loc('[name=period_rate]').fill('85')
        expect(loc('#biz-periods output')).to_contain_text('2.55')
        submit(m)
        expect(loc('#sheet')).to_contain_text('2.55')
        saved(m)
        m.goto(origin+'/admin#selfservice',wait_until='networkidle')
        loc('.self-offer [data-do=self-offer]').click()
        loc('[name=unit_price]').fill('0.001')
        loc('.plan-description-editor summary').click()
        loc('[name=description_format]').select_option('markdown')
        loc('[name=description_source]').fill('## 流量说明\n**按入口结算**')
        expect(loc('[data-plan-preview] strong')).to_have_text('按入口结算')
        expect(loc('[data-cover-preview] canvas')).to_have_count(1)
        saved(m)
        expect(loc('.self-offer')).to_contain_text('0.00001')
        c=session(user,'/portal',True)
        c.set_viewport_size(dict(width=375,height=820))
        expect(c.locator('.portal-subscription').first).to_contain_text('0.33')
        act(c,'tab','plans')
        expect(c.locator('.plan-listing').first).to_contain_text('自助套餐')
        expect(c.locator('#portal-plans')).to_contain_text('2.55')
        act(c,'tab','selfservice')
        expect(c.locator('.self-offer canvas')).to_have_count(1)
        expect(c.locator('.self-offer strong')).to_have_text('按入口结算')
        act(c,'self-claim')
        expect(c.locator('#sheet')).to_contain_text('0.00001')
        c.locator('[name=approve_meter]').check()
        saved(c)
        expect(c.locator('.self-offer')).to_contain_text('已开通')
        expect(c.locator('.self-offer')).to_contain_text('剩余库存 1')
        assert c.evaluate('document.documentElement.scrollWidth<=innerWidth+1')
        assert not errors, errors
    except Exception:
        print(errors)
        for ctx in browser.contexts:
            for page in ctx.pages:
                print(page.locator('body').inner_text()[-1200:])
        raise
    finally:
        browser.close()
`
