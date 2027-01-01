"""Exercise the embedded dashboard and authenticated APIs on a temporary loopback TLS server."""
import json
import os
from pathlib import Path
import sys
from playwright.sync_api import expect, sync_playwright

engine, origin, cookie_name, cookie, account = json.load(sys.stdin)
errors, external, live = [], [], []


def route(req):
    if not req.request.url.startswith(origin + "/"):
        external.append(req.request.url)
        return req.abort()
    if req.request.url.endswith("/management-traffic/live"):
        live.append(req.request.post_data_json)
    req.continue_()


def screenshot(page, name):
    if os.environ.get("HOPAXIS_HOST_SHOTS"):
        path = Path(os.environ["HOPAXIS_HOST_SHOTS"])
        path.mkdir(parents=True, exist_ok=True)
        page.screenshot(path=path / (engine + "-" + name + ".png"))
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth+1"), name


def run(page):
    page.set_default_timeout(7500)
    page.on("pageerror", lambda e: errors.append(str(e)))
    page.goto(origin + "/admin#resources", wait_until="networkidle")
    loc = page.locator
    sheet = loc("#sheet")
    save = sheet.locator("[type=submit]")

    def act(key):
        loc(f'[data-host-action="{key}"]').click()

    def field(key):
        return sheet.locator(f'[name="{key}"]')

    def node_action(key):
        loc(f'[data-do="{key}-nodes"][data-id="a"]').click()

    def close():
        sheet.locator('[data-do=close]').click()

    node_action("edit")
    loc("#primary-settings summary").click()
    loc("[data-public-exit]").click()
    loc("[data-copy-exit='4']").click()
    expect(field("address")).to_have_value("8.8.4.4")
    loc("[data-host-notify]").click()
    field("channel-webhook").select_option("down")
    save.click()
    expect(loc("[data-host-notify]")).to_contain_text("已保存")
    expect(field("address")).to_have_value("8.8.4.4")
    loc("[data-public-exit]").click()
    field("ipv4").uncheck()
    save.click()
    expect(loc("[data-public-exit]")).to_contain_text("已保存")
    close()
    act("groups")
    field("new_group").fill("北区")
    act("create")
    for identity in ["a", "ix"]:
        field("available").select_option(identity)
        act("add")
    act("up")
    field("rename").fill("北区机房")
    field("new_group").fill("夜班")
    act("create")
    act("earlier")
    save.click()
    expect(sheet).to_be_hidden()
    picker = loc("[data-host-filter]")
    picker.select_option("group/北区机房")
    expect(loc("[data-do=inspect-nodes]").first).to_have_attribute("data-id", "ix")
    node_action("inspect")
    act("country")
    field("country").select_option("HK")
    save.click()
    expect(loc("#host-list")).to_contain_text("手动修正")
    act("matrix")
    field("host").select_option("a")
    field("channel-smtp").select_option("down")
    field("enabled").uncheck()
    save.click()
    expect(sheet).to_be_hidden()
    node_action("inspect")
    act("notify")
    expect(field("enabled")).not_to_be_checked()
    expect(field("channel-smtp")).to_have_value("down")
    expect(field("channel-webhook")).to_have_value("down")
    close()
    act("layout")
    field("layout").select_option("cards")
    field("density").select_option("compact")
    sheet.locator('[aria-label="对外地址列宽"]').fill("220")
    field("memory").uncheck()
    sheet.locator('[data-key=country] [data-host-action=up]').click()
    save.click()
    expect(loc('[data-density=compact]')).to_be_visible()
    page.reload(wait_until="networkidle")
    expect(loc('[data-density=compact]')).to_be_visible()
    expect(loc('[data-host-column=memory]')).to_have_count(0)
    expect(loc('[data-host-column=country]').first).to_contain_text("HK")
    screenshot(page, "cards")
    act("layout")
    field("layout").select_option("list")
    save.click()
    expect(loc(".host-head")).to_be_visible()
    assert loc('[data-host-column=address]').first.evaluate('e=>e.offsetWidth') == 220
    screenshot(page, "list")
    page.set_viewport_size({"width": 360, "height": 860})
    screenshot(page, "mobile")
    loc("#host-list [data-id=host-overview]").click()
    expect(loc(".host-trend")).to_be_visible()
    expect(loc("#host-summary")).to_contain_text("CNY 1.23")
    expect(loc("#host-summary")).to_contain_text("CN / ZJ")
    expect(loc("#host-summary")).to_contain_text("管理上线")
    screenshot(page, "trend-mobile")
    loc("#host-summary [data-user]").click()
    expect(loc("#host-overview [name=account]")).to_have_value(account)
    loc("#host-overview [name=account]").fill("inventory@example.test")
    loc("#host-overview [name=period]").select_option("0")
    loc("#host-overview [type=submit]").click()
    expect(loc("#host-overview [role=status]").first).to_contain_text(account)
    loc('[data-range="0"]').click()
    expect(loc(".host-bars button")).to_have_count(1)
    expect(loc(".host-trend")).to_contain_text("30 MiB")
    screenshot(page, "overview-mobile")
    page.set_viewport_size({"width": 1320, "height": 920})
    loc("#host-overview [data-user='']").click()
    expect(loc(".host-trend")).to_be_visible()
    loc('[data-range="6"]').click()
    expect(loc(".host-bars button")).to_have_count(7)
    screenshot(page, "overview")
    with page.expect_response(lambda r: r.url.endswith("/hosts/overview") and r.status == 200, timeout=22000):
        loc("#host-overview [name=period]").select_option("15")
    expect(loc("#host-overview [name=period]")).to_have_value("15")
    page.goto(origin + "/admin#observe")
    expect(loc(".observe-panel").first).to_contain_text("最近 72 小时")
    expect(loc("#observe-chart svg title")).to_have_count(4)
    assert live and all(set(entry["nodes"]) == {"a"} for entry in live), live
    assert not errors and not external, (errors, external)
    print(engine, "host inventory, auth, layout, notifications, live reads, history and linked overview passed")


with sync_playwright() as pw:
    driver = getattr(pw, engine)
    opts = {"channel": "chrome"} if engine == "chromium" and not Path(driver.executable_path).exists() else {}
    browser = driver.launch(headless=True, **opts)
    try:
        ctx = browser.new_context(ignore_https_errors=True, service_workers="block", locale="zh-CN",
                                  viewport={"width": 1320, "height": 920})
        ctx.add_cookies([dict(name=cookie_name, value=cookie, url=origin + "/", secure=True,
                              httpOnly=True, sameSite="Strict")])
        ctx.route("**/*", route)
        page = ctx.new_page()
        try:
            run(page)
        except Exception:
            print("page errors", errors)
            screenshot(page, "failure")
            raise
    finally:
        browser.close()
