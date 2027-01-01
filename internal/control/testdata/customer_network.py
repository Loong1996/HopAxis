"""Use only the local test controller and its temporary customer account."""
import json
import sys
from pathlib import Path
from urllib.parse import urlparse
from playwright.sync_api import expect, sync_playwright

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "scripts"))
from test_ui import menu_item

engine, origin, cookie, admin_cookie = json.load(sys.stdin)
assert urlparse(origin).hostname in ("127.0.0.1", "::1")
with sync_playwright() as pw:
    options = {"channel": "chrome"} if engine == "chromium" else {}
    browser = getattr(pw, engine).launch(headless=True, **options)
    admin = browser.new_context(locale="zh-CN", ignore_https_errors=True, service_workers="block")
    admin.route("**/*", lambda r: r.continue_() if r.request.url.startswith(origin + "/") else r.abort())
    admin.add_cookies([dict(name="__Host-hopaxis", value=admin_cookie, url=origin + "/",
                            secure=True, httpOnly=True, sameSite="Strict")])
    console = admin.new_page()
    console.set_default_timeout(6500)
    console.goto(origin + "/admin#health-probes", wait_until="domcontentloaded")
    console.locator("[data-do=station-grants]").click()
    alias = console.locator("[name=station_domain_0]")
    expect(alias).to_have_value("probe.customer.test")
    alias.fill("verified.customer.test")
    console.locator("[name=station_confirm]").check()
    console.locator("#sheet [type=submit]").click()
    expect(console.locator("#sheet")).to_be_hidden()
    admin.close()
    ctx = browser.new_context(viewport={"width": 390, "height": 844}, locale="zh-CN",
                              ignore_https_errors=True, service_workers="block")
    ctx.route("**/*", lambda r: r.continue_() if r.request.url.startswith(origin + "/") else r.abort())
    ctx.add_cookies([dict(name="__Host-hopaxis-user", value=cookie, url=origin + "/",
                          secure=True, httpOnly=True, sameSite="Strict")])
    page = ctx.new_page()
    page.set_default_timeout(6500)
    errors = []
    page.on("pageerror", lambda e: errors.append(str(e)))
    page.goto(origin + "/portal", wait_until="networkidle")

    def click(action):
        expect(page.locator("body.busy")).to_have_count(0)
        page.locator('[data-do="' + action + '"]').first.click()

    menu_item(page, "network-tests", "#portal-nav").click()
    expect(page.locator("#network-peer")).to_contain_text("127.0.0.1")
    click("net-sample")
    expect(page.locator("#network-peer")).to_contain_text("极差")
    for action, check in (("net-inspect-station", "检测权限"), ("net-inspect-rule", "规则权限")):
        click(action)
        report = page.locator("#customer-network-report").input_value()
        assert check in report and "运行状态" in report and "45.244." not in report, report
        expect(page.locator("#network-inspection [data-do=copy]")).to_be_visible()
        click("close")
    page.locator('[data-do=station-pick][data-id="verified.customer.test"]').click()
    expect(page.locator("[name=station_address]")).to_have_value("verified.customer.test")
    page.locator("#net-stations summary").first.click()
    expect(page.locator("#net-stations details code").first).to_contain_text("-P 1 -t 2")
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth + 1")
    click("station-iperf")
    expect(page.locator("[data-do=station-stop]")).to_be_visible()
    page.reload(wait_until="networkidle")
    if not page.locator("#network-tests").count():
        menu_item(page, "network-tests", "#portal-nav").click()
    click("station-stop")
    expect(page.locator("[data-station-result]").first).to_contain_text("任务已取消")
    assert not errors, errors
    print(engine, "mobile client samples, host and rule inspection, approved name, iperf recovery and stop")
    browser.close()
