package control

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestBulletinBrowser(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_BULLETIN_UI") != "1" {
		t.Skip("set HOPAXIS_TEST_BULLETIN_UI=1 with Playwright WebKit installed")
	}
	s, _ := fixture(t)
	browser := testConsole(t, s)
	admin := browser.login(t)
	user, _ := bulletinUser(t, s, browser, "reader@example.test")
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-c", bulletinBrowserScript)
	input, _ := json.Marshal([]string{strings.TrimSuffix(browser.base, "/api/v2"), admin.cookie.Value, user.cookie.Value})
	cmd.Stdin = strings.NewReader(string(input))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser: %v\n%s", err, out)
	}
}

const bulletinBrowserScript = `
import sys,json
from playwright.sync_api import sync_playwright,expect
origin,admin,user=json.load(sys.stdin)
with sync_playwright() as p:
    browser=p.webkit.launch(headless=True)
    ctx=browser.new_context(ignore_https_errors=True,locale='zh-CN')
    ctx.route('**/*',lambda route:route.continue_() if route.request.url.startswith(origin+'/') else route.abort())
    ctx.add_cookies([dict(name=name,value=value,url=origin+'/',secure=True,httpOnly=True,sameSite='Strict') for name,value in (('__Host-hopaxis',admin),('__Host-hopaxis-user',user))])
    page=ctx.new_page()
    page.on('pageerror',lambda err:print(err))
    page.on('response',lambda r:print(r.status,r.url) if r.status>=400 else None)
    page.set_default_timeout(5000)
    loc=page.locator
    page.goto(origin+'/#bulletins',wait_until='networkidle')
    loc('[data-do=bulletin-create]').click()
    loc('#sheet [name=title]').fill('重要维护')
    loc('#sheet [name=body]').fill('计划维护\n伦敦 & 上海')
    loc('#sheet [name=important]').check()
    loc('#sheet [name=accounts]').check()
    loc('#sheet button[type=submit]').click()
    expect(loc('#sheet')).to_contain_text('reader@example.test')
    loc('#sheet button[type=submit]').click()
    expect(loc('#bulletin-board')).to_contain_text('已发布')
    page.set_viewport_size(dict(width=390,height=844))
    page.goto(origin+'/portal',wait_until='networkidle')
    expect(loc('#portal-bulletin')).to_contain_text('重要维护')
    loc('#portal-bulletin [data-do=tab]').click()
    expect(loc('#bulletin-inbox')).to_contain_text('伦敦 & 上海')
    loc('[data-do=bulletin-read]').click()
    expect(loc('#bulletin-inbox')).to_contain_text('0 条未读')
    expect(loc('#portal-bulletin')).to_be_empty()
    page.goto(origin+'/#bulletins',wait_until='networkidle')
    expect(loc('#bulletin-board')).to_contain_text('1 人已读')
    loc('[data-do=bulletin-withdraw]').click()
    loc('#sheet button[type=submit]').click()
    expect(loc('#bulletin-board')).to_contain_text('已撤回')
    browser.close()
`
