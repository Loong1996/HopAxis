#!/usr/bin/env python3
"""Exercise real dashboard modules in a local browser, with in-memory API replies."""
import argparse
from pathlib import Path
from urllib.parse import urlsplit

from test_ui import menu_item
from playwright.sync_api import expect, sync_playwright

DASHBOARD = Path(__file__).resolve().parents[1] / "internal/dashboard"
ORIGIN = "https://127.0.0.1:19810"
CSP = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; form-action 'none'"
STATE = {
    "revision": 2,
    "version": "v2",
    "catalog": {
        "nodes": [{"id": "n", "name": "登录", "address": "edge.test", "bind": "0.0.0.0",
                   "location": {"latitude": 1, "longitude": 2}}],
        "templates": [{"id": "t", "name": "保存", "driver": "native", "protocol": "tcp", "paths": [{"entry": "n"}]}],
        "services": [{"id": "s", "name": "设置", "template_id": "t", "target": "backend.test:443"}],
    },
    "nodes": [{"id": "n", "online": True, "enrolled": True, "error": "保存"}],
    "plan": {"routes": [{"entry": "n", "service_id": "s", "port": 10000, "endpoint": "edge.test:10000"}]},
}
PORTAL = {
    "accounts": [{"id": "a", "email": "demo@example.test", "cents": 200}],
    "settings": {"tickets": True}, "subscriptions": [], "grants": [], "orders": [],
    "plans": [{"id": "p", "enabled": True, "valid": True,
               "body": {"name": "购买", "price": 125, "days": 7, "public": True}}],
    "tickets": [{"id": "q", "subject": "登录", "state": "open"}],
}


def profile_read(route):
    """Only the signed-in fixture account may be read. Never accept a write."""
    req = route.request
    if req.method == "GET" and req.url == ORIGIN + "/api/v2/portal/profile?account=a":
        route.fulfill(json={"account": "a", "name": "保存", "note": "登录", "preset": 1,
                            "version": 1, "used": 0, "limit": 2})
        return True
    return False


def exercise(engine, browser_name):
    launch = {"headless": True}
    if browser_name == "chromium" and not Path(engine.executable_path).exists():
        launch["channel"] = "chrome"
    browser = engine.launch(**launch)
    errors = []
    session = {"logged_in": False}
    context = browser.new_context(color_scheme="light", locale="en-US", reduced_motion="reduce",
                                  viewport={"width": 1360, "height": 850}, service_workers="block")

    def serve(route):
        if profile_read(route):
            return
        if route.request.url == ORIGIN + "/api/v2/public/theme" and route.request.method == "GET":
            return route.fulfill(json={})
        url = route.request.url
        path = urlsplit(url).path
        if not url.startswith(ORIGIN + "/"):
            errors.append(url)
            return route.abort()
        if path.startswith("/api/v2/"):
            if url == ORIGIN + "/api/v2/login" and route.request.method == "POST":
                assert route.request.post_data_json == {"username": "admin", "password": "登录"}
                session["logged_in"] = True
                return route.fulfill(json={})
            # A visible node may start its live reading before the test
            # opens its details. Only this signed-in fixture may be read.
            if (session["logged_in"] and url == ORIGIN + "/api/v2/management-traffic/live"
                    and route.request.method == "POST" and route.request.frame.url == ORIGIN + "/#resources"
                    and route.request.post_data_json == {"nodes": ["n"]}):
                return route.fulfill(json={"nodes": []})
            if route.request.method != "GET":
                errors.append(route.request.method + " " + url)
                return route.abort()
            if path == "/api/v2/state" and not session["logged_in"]:
                return route.fulfill(status=401, json={})
            replies = {
                "/api/v2/state": STATE,
                "/api/v2/dns": {"profiles": {"test": "Test"}, "rules": []},
                "/api/v2/plugins": {"items": [{"id": "example", "name": "安装", "description": "登录",
                                              "version": "1", "source": "hopaxis"}]},
                "/api/v2/plugins/remote": {"enabled": False, "packages": {}},
                "/api/v2/portal/options": {"registration": True},
                "/api/v2/portal/federation/status": {"providers": [], "bound": []},
                "/api/v2/portal/state": PORTAL,
                "/api/v2/portal/ticket": [{"actor": "user", "body": "保存"}],
                "/api/v2/pay": {"orders": [], "channels": [{"kind": "wechat", "live": False}],
                                "min_cents": 100, "max_cents": 10000},
            }
            if path in replies:
                return route.fulfill(json=replies[path])
            errors.append(url)
            return route.abort()
        if path == "/fixture.js":
            return route.fulfill(content_type="text/javascript", body="""
              import {installI18n} from '/assets/i18n.js'
              import {ui} from '/assets/state.js'
              installI18n({ui})
              installI18n({ui})
              document.querySelector('#test-action').onclick = e => e.currentTarget.dataset.clicked = 'yes'
            """)
        if path == "/fixture":
            body = """<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
              <title>HopAxis 控制台</title>
              <link rel="stylesheet" href="/assets/style.css">
              <link rel="stylesheet" href="/assets/i18n.css">
              <script type="module" src="/fixture.js"></script></head><body>
              <button data-language type="button">语言</button>
              <button data-i18n id="test-action"><b aria-hidden="true">+</b>购买</button>
              <p data-i18n>没有词条</p><span data-i18n translate="no">登录</span>
              <textarea>登录</textarea><code>保存</code><div contenteditable data-i18n>登录</div>
              <select><option value="one">登录</option></select>
              <h2>登录</h2><div class="brand">HopAxis</div></body></html>"""
        elif path in ("/", "/portal", "/pay"):
            file = "index.html" if path == "/" else path[1:] + ".html"
            body = (DASHBOARD / file).read_text(encoding="utf-8")
        elif path.startswith("/assets/") and (DASHBOARD / path[1:]).is_file():
            return route.fulfill(path=DASHBOARD / path[1:])
        else:
            return route.fulfill(status=404)
        return route.fulfill(content_type="text/html", headers={"Content-Security-Policy": CSP}, body=body)

    context.route("**/*", serve)
    page = context.new_page()
    page.on("pageerror", lambda exc: errors.append(str(exc)))
    page.on("console", lambda msg: errors.append(msg.text) if "Content Security Policy" in msg.text else None)
    page.set_default_timeout(4000)
    loc = page.locator

    def go(path):
        page.goto(ORIGIN + path, wait_until="networkidle")

    def change(code):
        page.evaluate("async code => (await import('/assets/i18n.js')).setLanguage(code)", code)
        expect(loc("html")).to_have_attribute("lang", code)

    def fits():
        assert page.evaluate("document.documentElement.scrollWidth <= innerWidth + 1")
        assert page.evaluate("Array.from(document.querySelectorAll('dialog[open]')).every(d => d.scrollWidth <= d.clientWidth+1)")

    try:
        go("/")
        expect(loc("#login p")).to_have_text("登录转发控制台")
        loc("#password").fill("登录")
        trigger = loc(".login-theme [data-language]")
        trigger.click()
        dialog = loc("#language-picker")
        expect(dialog).to_have_accessible_name("语言与外观")
        dialog.get_by_role("radio", name="English").check()
        page.keyboard.press("Escape")
        expect(trigger).to_be_focused()
        expect(loc("html")).to_have_attribute("lang", "zh-CN")
        trigger.click()
        dialog.get_by_role("radio", name="English").check()
        dialog.get_by_role("radio", name="深色").check()
        dialog.get_by_role("radio", name="青色").check()
        dialog.locator("[name=brand]").fill("My<em>Lab")
        dialog.get_by_role("button", name="保存").click()
        expect(loc("#login h1")).to_have_text("My<em>Lab")
        expect(page).to_have_title("Sign in My<em>Lab")
        expect(loc("#login h1 em")).to_have_count(0)
        expect(loc("html")).to_have_attribute("data-dark", "true")
        expect(loc("html")).to_have_attribute("data-brand-color", "teal")
        expect(loc("#password")).to_have_value("登录")
        expect(loc("#password")).to_have_attribute("placeholder", "Enter your admin password")
        page.get_by_role("button", name="Show password").click()
        expect(loc("#password")).to_have_attribute("type", "text")
        page.get_by_role("button", name="Hide password").click()
        page.get_by_role("button", name="Sign in", exact=True).click()
        expect(loc("main h1")).to_have_text("Forwarding routes")
        expect(page).to_have_title("Forwarding routes · My<em>Lab")
        expect(loc(".service-heading h2")).to_have_text("设置")
        expect(loc(".subhead button")).to_have_text("保存")
        expect(loc(".station.entry strong")).to_have_text("登录")
        expect(loc("#search")).to_have_accessible_name("Find a route")
        loc("#search").fill("设置")
        change("zh-CN")
        expect(loc("#search")).to_have_value("设置")
        expect(loc("#search")).to_be_focused()
        change("en")
        loc(".service-actions [data-do=edit-services]").click()
        expect(loc("#sheet-title")).to_have_text("Edit route")
        expect(loc("#sheet [name=template_id] option:checked")).to_have_text("保存")
        draft = loc("#sheet [name=name]")
        draft.fill("购买")
        change("zh-CN")
        change("en")
        expect(draft).to_have_value("购买")
        page.keyboard.press("Escape")
        menu_item(page, "resources").click()
        with page.expect_request(ORIGIN + "/api/v2/management-traffic/live"):
            loc(".inventory-body").click()
            loc("#sheet [data-live-node=n]").scroll_into_view_if_needed()
        expect(loc("#sheet-title")).to_have_text("登录")
        expect(loc("#sheet .notice.bad")).to_have_text("保存")
        page.keyboard.press("Escape")
        menu_item(page, "map").click()
        expect(loc(".fleet-map [data-do=inspect-nodes]")).to_have_text("登录")
        menu_item(page, "dns").click()
        expect(loc("#dns-list")).to_contain_text("No records yet")
        loc("[data-do=new-dns]").click()
        picker=loc("#dns-priority select")
        expect(picker).to_have_accessible_name("Select node")
        expect(picker.locator("option").last).to_have_text("登录 · edge.test")
        picker.select_option(index=1)
        expect(loc("#dns-priority .dns-choice > span")).to_have_text("登录 · edge.test")
        page.keyboard.press("Escape")
        menu_item(page, "plugins").click()
        expect(loc(".plugin-package h2")).to_have_text("安装")
        expect(loc(".plugin-package p")).to_have_text("登录")
        expect(loc(".plugin-package [data-do=plugin-manage]")).to_have_text("Install")
        menu_item(page, "settings").click()
        expect(loc(".settings")).to_contain_text("Backup and recovery")
        expect(loc(".settings [data-id=dark]")).to_have_attribute("aria-pressed", "true")
        page.set_viewport_size({"width": 360, "height": 780})
        loc(".settings [data-language]").click()
        expect(dialog).to_have_accessible_name("Language and appearance")
        fits()
        page.keyboard.press("Escape")
        loc(".settings [data-id=light]").click()
        expect(loc("html")).to_have_attribute("data-dark", "false")
        loc(".settings [data-id=dark]").click()
        fits()
        go("/portal")
        expect(loc(".portal-identity strong bdi")).to_have_text("保存")
        expect(loc("[data-profile-note]")).to_have_text("登录")
        expect(page).to_have_title("My<em>Lab User center")
        expect(loc(".biz-section")).to_contain_text("My subscriptions")
        loc(".tabs [data-do=tab][data-id=plans]").click()
        expect(loc(".biz-row strong")).to_have_text("购买")
        loc("[data-do=buy]").click()
        expect(loc("#sheet-title")).to_have_text("Confirm purchase")
        expect(loc("#sheet h3")).to_have_text("购买")
        page.keyboard.press("Escape")
        menu_item(page, "tickets", "#portal-nav").click()
        loc("[data-do=biz-ticket]").click()
        expect(loc("#sheet-title")).to_have_text("登录")
        expect(loc(".biz-thread p")).to_have_text("保存")
        fits()
        go("/pay")
        expect(page).to_have_title("Top up · My<em>Lab")
        # Older responses may list channels without binding an account.
        expect(loc("#pay-form [type=submit]")).to_be_disabled()
        expect(loc("#pay-form select")).to_have_value("wechat")
        expect(loc("#pay-form option")).to_have_text("WeChat Pay · Test")
        expect(loc("#mode-hint")).to_contain_text("Test payment")
        expect(loc("html")).to_have_attribute("data-dark", "true")
        loc("#pay-form [name=value]").fill("2.50")
        change("zh-CN")
        expect(loc("#pay-form [name=value]")).to_have_value("2.50")
        expect(loc("#pay-form option")).to_have_text("微信支付 · 测试")
        fits()
        go("/fixture")
        loc("[data-language]").click()
        fits()
        dialog.get_by_role("radio", name="English").check()
        dialog.get_by_role("radio", name="跟随系统").check()
        dialog.locator("[name=brand]").fill("")
        dialog.get_by_role("button", name="保存").click()
        expect(loc("html")).to_have_attribute("data-dark", "false")
        page.emulate_media(color_scheme="dark")
        expect(loc("html")).to_have_attribute("data-dark", "true")
        expect(loc(".brand")).to_have_text("HopAxis")
        expect(loc("#test-action")).to_have_text("+Buy")
        loc("#test-action b").click()
        expect(loc("#test-action")).to_have_attribute("data-clicked", "yes")
        for selector in ["body > [translate=no]", "textarea", "[contenteditable]", "option", "body > h2"]:
            expect(loc(selector)).to_have_text("登录")
        expect(loc("p")).to_have_text("没有词条")
        expect(loc("code")).to_have_text("保存")
        other = context.new_page()
        other.goto(ORIGIN + "/fixture", wait_until="networkidle")
        expect(other.locator("html")).to_have_attribute("lang", "en")
        change("zh-CN")
        expect(other.locator("#test-action")).to_have_text("+购买")
        other.close()
        page.add_init_script("""Object.defineProperty(window,'localStorage',
           {get(){throw new Error('Storage disabled')}})""")
        go("/fixture")
        expect(loc("html")).to_have_attribute("lang", "zh-CN")
        change("en")
        expect(loc("#test-action")).to_have_text("+Buy")
        assert not errors, errors
        print(f"{browser_name}: login, settings, routes, portal, payments and protected content passed")
    finally:
        browser.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="chromium")
    choice = parser.parse_args().browser
    with sync_playwright() as playwright:
        for name in (["chromium", "webkit"] if choice == "both" else [choice]):
            exercise(getattr(playwright, name), name)
