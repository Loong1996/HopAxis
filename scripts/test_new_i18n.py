#!/usr/bin/env python3
"""Exercise current UI modules with local assets and in-memory API replies only."""
import argparse
import re
from copy import deepcopy
from pathlib import Path
from urllib.parse import urlsplit

from test_ui import menu_item
from playwright.sync_api import expect, sync_playwright
from test_i18n import CSP, DASHBOARD, ORIGIN, PORTAL, STATE, profile_read

ACCOUNT = {"id": "a", "email": "demo@example.test", "cents": 200}
ROUTES = deepcopy(STATE)
ROUTES["catalog"]["services"][0]["targets"] = {
    "strategy": "failover", "addresses": ["backend.test:443", "backup.test:443"]}
PERMISSIONS = ["routes.read", "observe.read", "usage.read", "jobs.read", "audit.read"]
PLAN = {"id": "p", "plan": "p", "enabled": True, "name": "保存", "price": 100, "days": 30,
        "quota": 2**30, "expires": 2000000000, "available": True, "pack_allowed": True,
        "rule": {"auto": True, "pack_bytes": 2**30, "pack_price": 50}}
REPLIES = {
    "state": ROUTES,
    "staff": {"accounts": [{"username": "observer", "role": "observer", "permissions": PERMISSIONS}],
              "roles": {"observer": PERMISSIONS, "auditor": ["audit.read"], "operator": []},
              "permissions": PERMISSIONS},
    "staff/services": {"limit": 10, "services": [{"id": "s", "name": "保存"}]},
    "dispatch-quota": [{"node": "n", "name": "保存", "direction": "both", "enabled": True,
                        "cycle": "monthly", "reset_day": 1, "used": 1024, "quota_bytes": 2**30,
                        "threshold": 90, "reported": True, "start": "2026-12-01", "reset": "2027-01-01"}],
    "commerce/renewals": [PLAN],
    "plugins": {"items": [{"name": "安装", "description": "保存", "source": "hopaxis", "version": "1"}]},
    "plugins/remote": {"enabled": True, "source": "保存", "host": "catalog.test", "packages": {}},
    "metered": {"items": []},
    "portal/state": {**PORTAL, "accounts": [ACCOUNT]},
    "portal/options": {},
    "portal/federation/status": {"providers": [], "bound": []},
    "portal/telegram": {"account": "a", "enabled": True},
    "portal/discord": {"account": "a", "enabled": True, "application_id": "123"},
    "portal/renewals": {"account": "a", "subscriptions": [PLAN]},
    "portal/metered": {"account": "a", "items": [{"name": "保存", "rate": {"price": 100, "multiplier_milli": 1000},
                        "state": "active", "entries": 1, "start": "2026-12-01", "orders": []}]},
    "portal/notices": {"account": "a", "settings": {"enabled": False, "balance_cents": 0, "days": 3, "percent": 90},
                       "unread": 1, "items": [{"id": "m", "title": "登录", "detail": "保存", "at": 1700000000}]},
}


def exercise(engine):
    options = {}
    if engine.name == "chromium" and not Path(engine.executable_path).exists():
        options["channel"] = "chrome"
    browser = engine.launch(**options)
    errors = []
    signed_in = None

    def serve(route):
        if profile_read(route):
            return
        if route.request.url == ORIGIN + "/api/v2/public/theme" and route.request.method == "GET":
            return route.fulfill(json={})
        nonlocal signed_in
        req = route.request
        path = urlsplit(req.url).path
        if req.url == ORIGIN + "/api/v2/login" and req.method == "POST":
            if "otp" not in req.post_data_json:
                return route.fulfill(status=428, json={"error": "OTP"})
            username = req.post_data_json["username"]
            if username in ("admin", "observer") and req.post_data_json == {
                    "username": username, "password": "保存", "otp": "123456"}:
                signed_in = username
                return route.fulfill(json={})
            return route.fulfill(status=401, json={})
        if req.method == "GET" and req.url.startswith(ORIGIN + "/"):
            if path in ("/", "/portal"):
                file = "index.html" if path == "/" else "portal.html"
                return route.fulfill(path=DASHBOARD / file, headers={"Content-Security-Policy": CSP})
            if path.startswith("/assets/") and (DASHBOARD / path[1:]).is_file():
                return route.fulfill(path=DASHBOARD / path[1:])
            key = path.removeprefix("/api/v2/")
            if key == "state" and not signed_in:
                return route.fulfill(status=401, json={})
            if key == "state" and signed_in == "observer":
                return route.fulfill(json={**STATE, "staff": REPLIES["staff"]["accounts"][0]})
            if key in REPLIES:
                return route.fulfill(json=REPLIES[key])
        errors.append(req.method + " " + req.url)
        return route.abort()

    try:
        page = browser.new_page(service_workers="block", reduced_motion="reduce",
                                viewport={"width": 1360, "height": 850})
        page.on("pageerror", lambda exc: errors.append(str(exc)))
        page.route("**/*", serve)
        page.set_default_timeout(4000)
        page.add_init_script("localStorage.setItem('hopaxis-language','en')")
        loc = page.locator

        def change(lang):
            page.evaluate("async lang => (await import('/assets/i18n.js')).setLanguage(lang)", lang)

        def nav(key):
            menu_item(page, key).click()

        def tab(key):
            menu_item(page, key, "#portal-nav").click()

        def close():
            page.keyboard.press("Escape")
            expect(loc("#sheet")).not_to_be_visible()

        def login(username):
            nonlocal signed_in
            signed_in = None
            page.goto(ORIGIN + "/")
            expect(loc('label[for=admin-name]')).to_have_text("Admin username")
            loc("#admin-name").fill(username)
            loc("#password").fill("保存")
            loc("#login [type=submit]").click()
            expect(loc("#admin-otp")).to_be_visible()
            expect(loc("label[for=admin-otp]")).to_have_text("One-time code or recovery code")
            change("zh-CN")
            expect(loc("#password")).to_have_value("保存")
            change("en")
            loc("#admin-otp").fill("123456")
            loc("#login [type=submit]").click()

        login("admin")
        expect(loc(".sidebar")).to_contain_text("Admins and permissions")
        expect(loc(".sidebar")).not_to_contain_text(re.compile("[一-鿿]"))
        expect(loc(".station.target strong")).to_have_text(["Primary destination", "Backup 1"])
        expect(loc(".service > dl.details dd").first).to_have_text("Failover")
        loc(".service-actions [data-do=edit-services]").click()
        expect(loc("[name=target_strategy] option[value=ip_hash]")).to_have_text("Source IP hash")
        expect(loc("[name=driver] option[value=external]")).to_have_text("Local transport service")
        expect(loc("[name=policy_exit] option[value=n]")).to_have_text("登录")
        close()
        nav("staff")
        expect(loc(".staff-identity")).to_contain_text("Operations observer")
        expect(loc(".staff-identity p")).to_contain_text("Routes, resources and entries")
        loc("[data-do=staff-new]").click()
        loc("[name=username]").fill("保存")
        loc("[name=role]").select_option("auditor")
        expect(loc('[name="audit.read"]')).to_be_checked()
        change("zh-CN")
        expect(loc("[name=role] option:checked")).to_have_text("审计员")
        change("en")
        expect(loc("[name=role] option:checked")).to_have_text("Auditor")
        expect(loc("[name=username]")).to_have_value("保存")
        loc("[name=role]").select_option("operator")
        expect(loc("[name=role] option:checked")).to_have_text("Route operator")
        loc(".staff-option [name=service]").check()
        loc(".staff-option [name=restart]").check()
        change("zh-CN")
        change("en")
        expect(loc(".staff-option > .check")).to_contain_text("保存")
        expect(loc(".staff-option [name=restart]")).to_be_checked()
        expect(loc(".staff-option .inline")).to_contain_text("Restart")
        close()
        nav("dispatch-quota")
        expect(loc("#dispatch-quota h2")).to_contain_text("Enabled 1 / 1")
        loc("[data-do=dispatch-edit]").click()
        expect(loc("#sheet-title")).to_have_text("Dispatch quota · 保存")
        expect(loc("[name=direction] option:checked")).to_have_text("Sum of both directions")
        close()
        nav("plugins")
        expect(loc("[data-do=plugin-remote]")).to_have_text("Refresh remote catalog")
        expect(loc(".plugin-package h2")).to_have_text("安装")
        nav("metered")
        expect(loc("#metered-admin")).to_contain_text("No usage-based billing authorizations yet.")
        nav("renewals")
        loc("[data-do=renewal-settings]").click()
        expect(loc("#sheet-title")).to_have_text("保存")
        expect(loc("#sheet button[type=submit]")).to_have_text("Save plan options")
        close()
        login("observer")
        expect(loc(".sidebar")).to_contain_text("My account")
        loc(".sidebar .preference [data-id=staff]").click()
        expect(loc("#staff-panel")).to_contain_text("Operations observer")
        expect(loc("#staff-panel [data-do=staff-new]")).to_have_count(0)
        expect(loc(".station.target strong")).to_have_count(0)
        page.set_viewport_size({"width": 360, "height": 780})
        page.goto(ORIGIN + "/portal")
        expect(loc("#portal-nav")).not_to_contain_text(re.compile("[一-鿿]"))
        tab("renewals")
        expect(loc("[data-do=renewal-pack]")).to_have_text("Add 1 GiB · ¥0.50")
        loc("[data-do=renewal-pack]").click()
        expect(loc("#sheet-title")).to_have_text("Buy a one-time data pack")
        expect(loc("#sheet dd").nth(1)).to_have_text("保存")
        expect(loc("#sheet .notice")).to_contain_text("Charge ¥0.50")
        close()
        tab("metered")
        expect(loc("#metered-portal h3")).to_have_text("Metered routes")
        expect(loc("#metered-portal strong")).to_have_text("保存")
        for key in ("telegram", "discord"):
            tab(key)
            expect(loc('[data-do$="-issue"]')).to_have_text("Generate link code")
        expect(loc("#discord-portal code").first).to_have_text("123")
        tab("notices")
        expect(loc("#customer-inbox h3")).to_have_text("Inbox · 1 unread")
        loc("[data-do=customer-notice-filter]").click()
        expect(loc("#customer-inbox .biz-row p")).to_contain_text("保存")
        expect(loc("#customer-inbox strong")).to_contain_text("登录")
        change("zh-CN")
        expect(loc("#customer-inbox h3")).to_have_text("收件箱 · 1 条未读")
        change("en")
        expect(loc("[data-do=customer-notice-read]")).to_have_text("Mark as read")
        assert page.evaluate("document.documentElement.scrollWidth <= innerWidth + 1")
        assert not errors, errors
        print(f"{engine.name}: admin, route policies, quotas, plugins, renewals, billing and inbox passed")
    finally:
        browser.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="both")
    choice = parser.parse_args().browser
    with sync_playwright() as playwright:
        for name in (["chromium", "webkit"] if choice == "both" else [choice]):
            exercise(getattr(playwright, name))
