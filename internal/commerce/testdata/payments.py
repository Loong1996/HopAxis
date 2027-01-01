"""Exercise real checkouts without leaving the temporary TLS origin."""
import json
import os
from pathlib import Path
import re
import select
import sys
from playwright.sync_api import sync_playwright, expect

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "scripts"))
from test_ui import menu_item

engine, origin, admin_cookie, user_cookie, plan, root = json.load(sys.stdin)
root = Path(root)
submit = os.fdopen(3, "w")
completed = os.fdopen(4)
errors = []


def session(driver, admin):
    ctx = driver.new_context(ignore_https_errors=True, service_workers="block", locale="zh-CN",
                             viewport={"width": 1300 if admin else 360, "height": 890},
                             color_scheme="light" if admin else "dark", reduced_motion="reduce")
    ctx.add_cookies([dict(name="__Host-hopaxis" if admin else "__Host-hopaxis-user",
                          value=admin_cookie if admin else user_cookie, url=origin+"/",
                          secure=True, httpOnly=True, sameSite="Strict")])
    ctx.route("**/*", lambda route: route.continue_() if route.request.url.startswith(origin+"/") else route.abort())
    page = ctx.new_page()
    page.on("pageerror", lambda err: errors.append(str(err)))
    page.set_default_timeout(7000)
    page.goto(origin+("/admin#payments" if admin else "/portal"), wait_until="networkidle")
    return page


def action(page, name):
    expect(page.locator("body.busy")).to_have_count(0)
    page.locator(f'[data-do="{name}"]').first.click()


def apply(page):
    expect(page.locator("body.busy")).to_have_count(0)
    page.locator("#sheet [type=submit]").click()


def screenshot(page, name):
    assert page.evaluate("document.documentElement.scrollWidth<=innerWidth+1"), name
    page.screenshot(path=str(root/f"{engine}-{name}.png"), full_page=True)


with sync_playwright() as pw:
    driver = getattr(pw, engine)
    opts = {} if engine != "chromium" or Path(driver.executable_path).exists() else {"channel": "chrome"}
    browser = driver.launch(headless=True, **opts)
    try:
        admin = session(browser, True)
        action(admin, "payment-edit")
        admin.locator("#sheet .pay-tariff summary").click()
        admin.locator("#sheet [name=alipay_fee]").check()
        admin.locator("#sheet [name=alipay_percent]").fill("2.5")
        admin.locator("#sheet [name=alipay_fixed]").fill("0.07")
        screenshot(admin, "c07-channel")
        apply(admin)
        expect(admin.locator("#sheet")).to_be_hidden()
        user = session(browser, False)
        menu_item(user, "plans", "#portal-nav").click()
        user.locator(f'[data-do=buy][data-id="{plan}"]').click()
        action(user, "pay-plan")
        expect(user.locator("#sheet")).to_contain_text("套餐在线直付")
        apply(user)
        expect(user.locator("#sheet .pay-pricing")).to_contain_text("CNY 1.10")
        screenshot(user, "c06-confirm")
        apply(user)
        expect(user.locator(".pay-row")).to_have_count(1)
        item = user.locator(".pay-row").first
        expect(item).to_contain_text("等待付款")
        order = item.get_attribute("id").removeprefix("order-")
        assert re.fullmatch(r"HA[0-9a-f]{28}", order)
        # Never click the real cashier link. The host generates a signed
        # synthetic notification twice and acknowledges simulated assignments.
        print(order, file=submit, flush=True)
        assert select.select([completed], [], [], 10)[0] and completed.readline().strip() == "ack"
        user.locator("#pay-refresh").click()
        expect(item).to_contain_text("权益已发放")
        screenshot(user, "c06-active")
        user.locator("#pay-form [name=value]").fill("12.34")
        user.locator("#pay-form [type=submit]").click()
        expect(user.locator("#pay-review")).to_contain_text("12.72")
        user.locator("#pay-form [type=submit]").click()
        expect(user.locator(".pay-row")).to_have_count(2)
        print("C06/C07 direct subscription and separate balance quote confirmed", flush=True)
        admin.reload(wait_until="networkidle")
        row = admin.locator("#payment-admin .pay-row").filter(has=admin.locator("[data-archive]")).first
        row.locator("[data-archive]").check()
        action(admin, "payment-archive-many")
        expect(admin.locator("#sheet")).to_contain_text("归档影响")
        screenshot(admin, "c09-preview")
        apply(admin)
        expect(admin.locator("#payment-admin")).to_contain_text("已归档的订单")
        admin.locator("#payment-admin details summary").last.click()
        action(admin, "payment-restore")
        apply(admin)
        expect(admin.locator("#payment-admin")).not_to_contain_text("已归档的订单")
        print("C09 archive preview and restore confirmed", flush=True)
        assert not errors, errors
    finally:
        browser.close()
