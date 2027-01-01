"""本机模拟接口，走实际套餐发布和门户购买界面。"""
import argparse
from copy import deepcopy
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright
from test_i18n import CSP, DASHBOARD, ORIGIN, PORTAL, STATE, profile_read
from test_ui import menu_item


def exercise(engine):
    state = deepcopy(STATE)
    state["catalog"]["templates"][0]["allow"] = ["10.0.0.1"]
    state["catalog"]["destinations"] = [{"id": "d", "name": "测试", "target": "example.test:443"}]
    commerce = {**deepcopy(PORTAL), "accounts": [{"id": "a", "email": "a@example.test", "cents": 5000}],
                "ledger": [], "plans": []}
    replies = {"commerce/state": commerce, "state": state, "plugins/sidebar": [], "portal/options": {},
               "portal/federation/status": {"providers": [], "bound": []}, "portal/state": commerce}
    posts, errors, quotes = [], [], []

    def serve(route):
        if route.request.url == ORIGIN + "/api/v2/public/theme" and route.request.method == "GET":
            return route.fulfill(json={})
        if profile_read(route):
            return
        req = route.request
        if (req.method == "POST" and req.url == ORIGIN + "/api/v2/commerce/directory"
                and req.post_data_json == {"size": 20}):
            return route.fulfill(json={"items": commerce["accounts"], "enabled": 1, "total": 1})
        if not req.url.startswith(ORIGIN + "/"):
            return route.abort()
        path = urlsplit(req.url).path
        if path in ("/", "/portal"):
            file = "index.html" if path == "/" else "portal.html"
            return route.fulfill(path=DASHBOARD / file, headers={"Content-Security-Policy": CSP})
        if path.startswith("/assets/") and (DASHBOARD / path[1:]).is_file():
            return route.fulfill(path=DASHBOARD / path[1:])
        key = path.removeprefix("/api/v2/")
        if req.method == "POST" and key == "portal/codes/discount":
            quotes.append(req.post_data_json)
            return route.fulfill(json={"subtotal": 303, "discount": 30, "due": 273})
        if req.method == "POST" and key in ("commerce/action", "portal/action"):
            posts.append(req.post_data_json)
            if key == "commerce/action":
                commerce["plans"].append({"id": "p", "enabled": True, "valid": True, "body": posts[-1]["plan"]})
            return route.fulfill(json={"id": "o", "state": "pending"})
        if key in replies:
            return route.fulfill(json=replies[key])
        errors.append(req.url)
        return route.abort()

    options = {}
    if engine.name == "chromium" and not Path(engine.executable_path).exists():
        options["channel"] = "chrome"
    browser = engine.launch(**options)
    try:
        page = browser.new_page(service_workers="block", reduced_motion="reduce")
        page.route("**/*", serve)
        page.on("pageerror", lambda exc: errors.append(str(exc)))
        page.set_default_timeout(5000)
        page.goto(ORIGIN + "/#commerce")
        page.click('[data-do=biz-section][data-id=plans]')
        page.click('[data-do=biz-offer]')
        sheet = page.locator('#sheet')
        submit = sheet.locator('[type=submit]')
        sheet.locator('[name=name]').fill("按天选购")
        sheet.locator('[name=price]').fill("19")
        sheet.locator('[name=public]').check()
        sheet.locator('[name=max_quantity]').fill("5")
        sheet.locator('[data-do=biz-add-period]').click()
        days = sheet.locator('[name=period_days]')
        days.fill("30")
        sheet.locator('[name=period_price]').fill("1.01")
        submit.click()
        expect(sheet.locator("#sheet-error")).to_contain_text("不能重复")
        days.fill("1")
        submit.click()
        expect(sheet).to_contain_text("¥1.01 / 1 天")
        submit.click()
        expect(page.locator("#commerce")).to_contain_text("按天选购")
        assert posts[0]["plan"]["periods"] == [{"days": 1, "price": 101}]
        assert posts[0]["plan"]["max_quantity"] == 5
        page.set_viewport_size({"width": 375, "height": 800})
        page.goto(ORIGIN + "/portal")
        menu_item(page, "plans", "#portal-nav").click()
        page.click('[data-do=buy]')
        sheet.locator('[name=period_days]').select_option("1")
        sheet.locator('[name=quantity]').fill("6")
        expect(sheet.locator('#buy-subtotal')).to_contain_text("允许的购买期数")
        submit.click()
        assert len(posts) == 1
        sheet.locator('[name=quantity]').fill("3")
        expect(sheet.locator('#buy-subtotal')).to_contain_text("共 3 天 · 抵扣前合计 ¥3.03")
        assert sheet.evaluate("el => el.scrollWidth <= el.clientWidth+1")
        sheet.locator('[name=coupon]').fill(" test ")
        submit.click()
        expect(sheet).to_contain_text("¥2.73")
        assert len(posts) == 1
        assert quotes == [{"plan": "p", "account": "a", "subscription_version": "0",
                           "period_days": 1, "quantity": 3, "unit_price": 101, "coupon": "test"}]
        submit.click()
        expect(sheet).not_to_be_visible()
        assert len(posts) == 2
        assert posts[1].pop("key")
        assert posts[1] == {"action": "purchase", "account": "a", "id": "p", "subscription_version": "0",
                            "period_days": 1, "quantity": 3, "unit_price": 101, "coupon": "test"}
        commerce["plans"] = PORTAL["plans"]
        page.reload()
        menu_item(page, "plans", "#portal-nav").click()
        page.click('[data-do=buy]')
        expect(sheet.locator('[name=period_days],[name=quantity]')).to_have_count(0)
        submit.click()
        expect(sheet).not_to_be_visible()
        assert len(posts) == 3 and not {"period_days", "quantity", "unit_price"}.intersection(posts[2])
        assert not errors, errors
        print(engine.name, "套餐发布、重复周期校验、移动端按天购买与价格确认通过")
    finally:
        browser.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--browser", choices=("chromium", "webkit", "both"), default="webkit")
    args = parser.parse_args()
    with sync_playwright() as playwright:
        for engine in (playwright.webkit, playwright.chromium):
            if args.browser in ("both", engine.name):
                exercise(engine)
