#!/usr/bin/env python3
"""Test the optional workspace, publication, rollback and account sync on loopback."""
import argparse
import io
import contextlib
import json
from pathlib import Path
import secrets
import socket
import tempfile
import time
import zipfile

from playwright.sync_api import expect, sync_playwright

from test_i18n import STATE, PORTAL
from test_ui import launch, running, spare_port
from test_theme_packages import PNG


def exercise(args, engine, pw):
    password = secrets.token_urlsafe(22)
    credentials = {"email": "reader@example.test", "password": secrets.token_urlsafe(22)}
    port = spare_port(socket.AF_INET)
    address = f"127.0.0.1:{port}"
    origin = "https://" + address
    errors = []
    with contextlib.ExitStack() as stack:
        data = stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-xboard-"))
        proc = stack.enter_context(running(args.binary.resolve(), [
            "controller", "--listen", address, "--data", data
        ], HOPAXIS_ADMIN_PASSWORD=password))
        browser = launch(pw, engine)
        stack.callback(browser.close)

        def local(route):
            if route.request.url.startswith(origin + "/"):
                return route.continue_()
            errors.append(route.request.url)
            return route.abort()

        def tab():
            p = browser.new_page(ignore_https_errors=True, service_workers="block",
                                 viewport={"width": 1440, "height": 900}, color_scheme="light")
            p.route("**/*", local)
            p.set_default_timeout(8000)
            p.on("pageerror", lambda e: errors.append(str(e)))
            p.on("console", lambda m: errors.append(m.text) if "Content Security Policy" in m.text else None)
            return p

        def api(page, path, body=None):
            response = page.request.fetch(origin + "/api/v2/" + path, data=body, max_redirects=0,
                                          method="GET" if body is None else "POST")
            assert response.ok, (path, response.status)
            return response.json()

        for _ in range(200):
            assert proc.poll() is None
            try:
                with socket.create_connection(("127.0.0.1", port), timeout=.15):
                    break
            except OSError:
                time.sleep(.05)
        owner = tab()
        owner.goto(origin + "/admin#themes", wait_until="networkidle")
        loc = owner.locator
        loc("#password").fill(password)
        loc("#login [type=submit]").click()
        expect(loc('[data-theme-id=xboard]')).to_be_visible()
        expect(loc("html")).to_have_attribute("data-theme-layout", "qinglan")
        expect(loc("link[data-theme-sheet=qinglan]")).to_have_count(1)

        def submit():
            loc("#sheet [type=submit]").click()
            expect(loc("#sheet")).to_be_hidden()
            expect(loc("body.busy")).to_have_count(0)

        def fits(page, name):
            overflow = page.evaluate("""() => [...document.querySelectorAll(
              'html,#portal-nav button,.sheet-body,.sheet-foot,.biz-auth,#portal-content,.pay-columns,.sb-public,.compact-header'
            )].filter(el=>el.clientWidth && el.scrollWidth>el.clientWidth+1)
            .map(el=>[el.id||el.className,el.clientWidth,el.scrollWidth])""")
            assert not overflow, (name, page.viewport_size, overflow)

        def capture(page, name):
            fits(page, name)
            # WebKit's screenshot utility injects a style tag that the console's
            # CSP rejects. Keep the same layout and CSP checks in both engines.
            if args.screenshots and engine == "chromium":
                args.screenshots.mkdir(parents=True, exist_ok=True)
                page.screenshot(path=args.screenshots / (engine + "-" + name + ".png"), caret="initial")

        loc("[data-do=theme-link]").click()
        expect(loc("#sheet")).to_contain_text("请在功能开关中添加主题直链。")
        expect(loc('#sheet [data-do=settings-edit][data-id=theme-links]')).to_be_visible()
        owner.keyboard.press("Escape")
        # Inspect and install a real package with an independently normalized
        # private screenshot and an uploaded site background.
        manifest = {"format": "hopaxis.theme.v1", "package": {
            "id": "custom-sky", "name": "测试图", "version": 1, "light": "#3453c9", "dark": "#acbdff",
            "design": {"wallpaper": "site", "template": {"login": "split", "status": "stack"}}}}
        buf = io.BytesIO()
        with zipfile.ZipFile(buf, "w") as z:
            z.writestr("theme.json", json.dumps(manifest))
            z.writestr("theme.css", ":root { --ha-radius: 13px; --ha-rail: 230px; }")
            z.writestr("login.png", PNG)
            z.writestr("preview.png", PNG)
        loc("[data-do=theme-import-zip]").click()
        loc("[name=zip]").set_input_files({"name": "sky.zip", "mimeType": "application/zip", "buffer": buf.getvalue()})
        loc("#sheet [type=submit]").click()
        expect(loc("[data-role=preview] canvas")).to_be_visible()
        submit()
        loc("[data-do=theme-publish][data-id=custom-sky]").click()
        expect(loc("[name=wallpaper]")).to_have_value("site")
        expect(loc("[name=style-radius]")).to_have_value("13")
        submit()
        owner.wait_for_function("getComputedStyle(document.body,'::before').backgroundImage.includes('/public/theme/background/')")
        assert owner.evaluate("getComputedStyle(document.documentElement).getPropertyValue('--radius').trim()") == '13px'
        assert "preview" not in api(owner,"public/theme")
        loc("[data-do=theme-install][data-id=xboard]").click()
        loc("[data-do=theme-publish][data-id=xboard]").click()
        expect(loc("[name=layout]")).to_have_value("xboard")
        loc(".theme-fold:has([name=effects]) summary").click()
        loc("[name=wallpaper]").select_option("orbit")
        loc("[name=effects]").select_option("both")
        loc(".theme-fold:has([name=style-radius]) summary").click()
        loc("[name=style-radius]").fill("10")
        loc("[name=style-gap]").fill("16")
        capture(owner, "editor")
        submit()
        expect(loc("html")).to_have_attribute("data-theme-layout", "xboard")
        expect(loc("html")).to_have_attribute("data-theme-wallpaper", "orbit")
        owner.wait_for_function("getComputedStyle(document.documentElement).getPropertyValue('--xb-rail')!==''")
        loc(".theme-current h2").click()
        expect(loc(".theme-ripple")).to_have_count(1, timeout=500)
        if owner.evaluate("matchMedia('(prefers-reduced-transparency: no-preference)').matches"):
            assert owner.evaluate("getComputedStyle(document.body,'::before').animationName") == "themeDrift"
        owner.emulate_media(reduced_motion="reduce")
        assert owner.evaluate("getComputedStyle(document.body,'::before').animationName") == "none"
        expect(loc(".theme-ripple")).to_have_count(0)
        loc(".theme-current h2").click()
        expect(loc(".theme-ripple")).to_have_count(0)
        owner.emulate_media(reduced_motion="no-preference")
        assert 'xboard-network.svg' in owner.evaluate("getComputedStyle(document.body,'::before').backgroundImage")
        with owner.expect_download() as file:
            loc("[data-do=theme-export-zip][data-id=xboard]").click()
        with zipfile.ZipFile(file.value.path()) as z:
            assert b"--ha-gap: 16px;" in z.read("theme.css")
            assert json.loads(z.read("theme.json"))["package"]["design"]["template"]["login"] == "split"

        def preferences(page, admin=False):
            page.locator("[data-language]:visible").first.click()
            expect(page.locator("#theme-account")).to_be_visible()
            page.locator("[name=reduceMotion]").check()
            if admin:
                page.locator("[name=nodeCards]").check()
            else:
                expect(page.locator("[name=nodeCards]")).to_be_hidden()
            page.locator("#language-picker [type=submit]").click()
            expect(page.locator("html")).to_have_attribute("data-theme-motion", "off")
            expect(page.locator("#language-picker")).to_be_hidden()

        api(owner, "commerce/accounts", credentials)
        owner.goto(origin + "/admin#settings", wait_until="networkidle")
        preferences(owner, True)
        client = tab()
        api(client, "portal/login", credentials)
        client.goto(origin + "/portal", wait_until="networkidle")
        preferences(client)
        customer = api(client, "portal/state")["accounts"][0]
        client.close()

        def console_fixture(route):
            res = route.fetch()
            assert res.ok
            route.fulfill(response=res, json={**STATE, "catalog": {**STATE["catalog"],
                          "nodes": [{**STATE["catalog"]["nodes"][0], "name": "上海边缘"},
                                    {"id": "b", "name": "新加坡中继", "address": "gateway.test"}],
                          "templates": [{**STATE["catalog"]["templates"][0], "name": "标准转发"}],
                          "services": [{**STATE["catalog"]["services"][0], "name": "华东入口"}]},
                          "nodes": [{"id": "n", "enrolled": True, "online": True}]})

        for width, height, device in [(1440, 900, "desk"), (390, 844, "phone")]:
            page = tab()
            page.set_viewport_size({"width": width, "height": height})
            page.route("**/api/v2/state", lambda r: r.fulfill(status=401, json={}))
            for mode in ["light", "dark"]:
                page.emulate_media(color_scheme=mode)
                for path, screen in [("/admin", "login"), ("/portal", "user-login")]:
                    page.goto(origin + path, wait_until="networkidle")
                    expect(page.locator("html")).to_have_attribute("data-theme-layout", "xboard")
                    capture(page, f"{device}-{mode}-{screen}")
            page.unroute("**/api/v2/state")
            api(page, "login", {"username": "admin", "password": password})
            api(page, "portal/login", credentials)
            page.route("**/api/v2/state", console_fixture)
            page.route("**/api/v2/portal/state", lambda r: r.fulfill(response=r.fetch(), json={
                **PORTAL, "accounts": [{**customer, "cents": 11600}],
                "plans": [{"id": "p", "enabled": True, "valid": True,
                           "body": {"name": "标准月付", "price": 125, "days": 30, "public": True}}],
                "subscriptions": [{"plan": "p", "expires": int(time.time()) + 18*86400,
                                   "endpoints": ["edge.test:23456"]}]}))
            page.route("**/api/v2/pay", lambda r: r.fulfill(response=r.fetch(), json={
                "account": customer["id"], "orders": [], "channels": [{"kind": "wechat", "live": False}],
                "min_cents": 100, "max_cents": 10000}))
            page.route("**/api/v2/public/status", lambda r: r.fulfill(json={
                "at": "2026-12-30T08:30:00Z", "items": [
                    {"alias": name, "kind": "service", "state": "up",
                     "days": [{"up": 1440-(i == j), "total": 1440} for i in range(7)]}
                    for j, name in enumerate(["华东入口", "新加坡中继", "香港节点", "日本节点"])]}))
            for mode in ["light", "dark"]:
                page.emulate_media(color_scheme=mode)
                for path, screen in [("/admin#routes", "console"), ("/admin#resources", "nodes"), ("/portal", "portal"),
                                     ("/pay", "pay"), ("/status", "status")]:
                    # A hash change does not start a new load. Wait for the visible node's
                    # first deferred sample before unloading this document for the portal.
                    if screen == "nodes":
                        with page.expect_event("requestfinished", predicate=lambda req:
                                               req.url == origin + "/api/v2/management-traffic/live") as live:
                            page.goto(origin + path)
                        assert live.value.post_data_json == {"nodes": ["n"]}
                        assert live.value.response().ok
                    else:
                        page.goto(origin + path, wait_until="networkidle")
                    expect(page.locator("html")).to_have_attribute("data-theme-layout", "xboard")
                    expect(page.locator("html")).to_have_attribute("data-dark", str(mode == "dark").lower())
                    if path != "/status":
                        expect(page.locator("html")).to_have_attribute("data-theme-motion", "off")
                    if screen == "nodes":
                        expect(page.locator("html")).to_have_attribute("data-theme-nodes", "cards")
                        expect(page.locator("[data-do=inspect-nodes]").first).to_be_visible()
                    if screen == "portal":
                        expect(page.locator(".portal-overview")).to_be_visible()
                        if device == "phone":
                            menu = page.locator("#theme-menu")
                            expect(menu).to_have_attribute("aria-expanded", "false")
                            expect(page.locator("[data-do=portal-menu]")).to_be_hidden()
                            menu.click()
                            expect(menu).to_have_attribute("aria-expanded", "true")
                            fits(page, "mobile-nav")
                            page.locator("#portal-nav [data-id=plans]").click()
                            expect(page.locator("#portal-content")).to_have_attribute("data-section", "plans")
                            expect(menu).to_have_attribute("aria-expanded", "false")
                            menu.click()
                            page.locator("#portal-nav [data-id=subs]").click()
                            expect(page.locator("#portal-content")).to_have_attribute("data-section", "subs")
                            expect(page.locator("#portal-nav")).to_be_hidden()
                            page.evaluate("scrollTo(0,0)")
                    if screen == "pay":
                        expect(page.locator("#pay-form")).to_be_visible()
                    if screen == "status":
                        expect(page.locator(".sb-uptime")).to_have_count(4)
                    capture(page, f"{device}-{mode}-{screen}")
                    if screen == "console" and device == "desk":
                        page.locator("[data-do=route-view][data-id=list]").click()
                        grip = page.locator("[data-resize=name]")
                        if mode == "light":
                            with page.expect_response("**/api/v2/appearance") as saved:
                                grip.press("ArrowRight")
                            assert saved.value.ok
                            page.locator("[data-columns]").click()
                            page.locator('[data-field=port] [data-move="-1"]').click()
                            page.locator("[data-field=template] input").uncheck()
                            page.locator("[data-field=owner] input").check()
                            with page.expect_response("**/api/v2/appearance") as layout_saved:
                                page.locator("#sheet [type=submit]").click()
                            assert layout_saved.value.ok
                        expect(grip).to_have_attribute("aria-valuenow", "171")
                        assert page.locator(".route-table th").evaluate_all("ths=>ths.map(th=>th.dataset.column)") == [
                            "name", "port", "target", "rate", "usage", "owner", "actions"]
                page.evaluate("async()=> (await import('/assets/i18n.js')).setLanguage('en')")
                expect(page.locator("html")).to_have_attribute("lang", "en")
                fits(page, device+"-en")
            page.close()

        owner.goto(origin + "/admin#themes", wait_until="networkidle")
        owner.evaluate("async()=> (await import('/assets/i18n.js')).setLanguage('en')")
        expect(loc("[data-do=theme-link]")).to_have_text("Import from link")
        loc("[data-do=theme-publish][data-id=xboard]").click()
        expect(loc(".theme-fold:has([name=effects]) summary")).to_have_text("Wallpaper and effects")
        expect(loc("[name=template-login] option:checked")).to_have_text("Split form")
        owner.keyboard.press("Escape")
        loc("[data-do=theme-import-zip]").click()
        loc("[name=zip]").set_input_files({"name": "bad.zip", "mimeType": "application/zip", "buffer": b"invalid"})
        loc("#sheet [type=submit]").click()
        expect(loc("#sheet-error")).to_contain_text("ZIP accepts")
        owner.keyboard.press("Escape")
        loc("[data-do=theme-install][data-id=lucent]").click()
        loc("[data-do=theme-publish][data-id=lucent]").click()
        submit()
        expect(loc("html")).to_have_attribute("data-theme-layout", "classic")
        expect(loc("html")).to_have_attribute("data-theme-wallpaper", "dawn")
        expect(loc("html")).to_have_attribute("data-theme-motion", "off")
        assert owner.evaluate("getComputedStyle(document.body,'::before').animationName") == "none"
        assert not loc("link[data-theme-sheet=xboard]").count()
        loc("[data-do=theme-reset]").click()
        submit()
        expect(loc("html")).to_have_attribute("data-theme-layout", "qinglan")
        expect(loc("link[data-theme-sheet=qinglan]")).to_have_count(1)
        assert not loc("html").get_attribute("data-theme-effects")
        assert not errors, errors
        print(engine, "PASS publication, artwork, effects, account sync, CSS export, responsive screens and rollback")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="both")
    parser.add_argument("--screenshots", type=Path)
    options = parser.parse_args()
    with sync_playwright() as playwright:
        for browser in (["chromium", "webkit"] if options.browser == "both" else [options.browser]):
            exercise(options, browser, playwright)
