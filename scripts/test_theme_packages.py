#!/usr/bin/env python3
"""Run ZIP and signed-theme UI flows on an isolated loopback controller."""
import argparse
import base64
import contextlib
import io
import json
from pathlib import Path
import secrets
import socket
import tempfile
import time
import zipfile

from playwright.sync_api import expect, sync_playwright
from test_i18n import PORTAL, STATE
from test_ui import launch, running, spare_port

SAMPLE = Path(__file__).resolve().parents[1] / "themes/harbor/theme.json"
PNG = base64.b64decode("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")


def package(extra=False):
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w", zipfile.ZIP_DEFLATED) as z:
        z.writestr("theme.json", SAMPLE.read_bytes())
        z.writestr("logo.png", PNG)
        z.writestr("login.png", PNG)
        if extra:
            z.writestr("overlay.css", "body{}")
    return {"name": "harbor.zip", "mimeType": "application/zip", "buffer": buf.getvalue()}


def exercise(args, engine, pw):
    password = secrets.token_urlsafe(24)
    port = spare_port(socket.AF_INET)
    address = f"127.0.0.1:{port}"
    origin = "https://" + address
    with contextlib.ExitStack() as stack:
        data = stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-theme-pkg-"))
        controller = stack.enter_context(running(args.binary.resolve(), [
            "controller", "--listen", address, "--data", data
        ], HOPAXIS_ADMIN_PASSWORD=password))
        browser = launch(pw, engine)
        stack.callback(browser.close)
        errors = []

        def local(route):
            if not route.request.url.startswith(origin + "/"):
                errors.append(route.request.url)
                return route.abort()
            return route.continue_()

        def new_tab(mode="light", width=1360):
            tab = browser.new_page(ignore_https_errors=True, color_scheme=mode, service_workers="block",
                                   viewport={"width": width, "height": 820}, reduced_motion="reduce")
            tab.route("**/*", local)
            tab.on("pageerror", lambda error: errors.append(str(error)))
            tab.on("console", lambda msg: errors.append(msg.text) if "Content Security Policy" in msg.text else None)
            tab.set_default_timeout(6500)
            return tab

        def fits(tab, sheet=False):
            assert tab.evaluate("document.documentElement.scrollWidth <= innerWidth + 1")
            if sheet:
                for sel in ("#sheet", "#sheet .sheet-body", "#sheet form"):
                    assert tab.locator(sel).evaluate("e => e.scrollWidth <= e.clientWidth + 1"), sel

        def snapshot(tab, name):
            if engine == "chromium" and args.screenshots:
                args.screenshots.mkdir(parents=True, exist_ok=True)
                tab.screenshot(path=args.screenshots / f"themes-{name}.png", caret="initial")

        for _ in range(150):
            assert controller.poll() is None, "controller exited before listening"
            try:
                with socket.create_connection(("127.0.0.1", port), timeout=0.2):
                    break
            except OSError:
                time.sleep(0.05)
        page = new_tab()
        loc = page.locator

        def ready(check=True):
            expect(loc("body.busy")).to_have_count(0)
            if check and loc("#sheet-error:visible").count():
                raise AssertionError(loc("#sheet-error").text_content())

        def click(name, key=""):
            suffix = f'[data-id="{key}"]' if key else ""
            loc(f'[data-do="{name}"]' + suffix + ':visible').first.click()
            ready()

        def submit(check=True):
            loc("#sheet [type=submit]").click()
            ready(check)

        page.goto(origin + "/admin#themes", wait_until="networkidle")
        loc("#password").fill(password)
        loc("#login [type=submit]").click()
        expect(loc("#theme-market article").first).to_be_visible()
        key = "custom-wharf"
        click("theme-import-zip")
        loc('#sheet [name=zip]').set_input_files(package(extra=True))
        submit(False)
        expect(loc("#sheet-error")).to_be_visible()
        assert not loc(f'[data-theme-id="{key}"]').count()
        loc('#sheet [name=zip]').set_input_files(package())
        submit()
        expect(loc("#theme-demo canvas")).to_have_count(2)
        expect(loc("#sheet-title")).to_have_text("核对主题包")
        assert not loc(f'[data-theme-id="{key}"]').count()
        fits(page, True)
        submit()
        expect(loc(f'[data-theme-id="{key}"]')).to_be_visible()
        expect(loc("html")).to_have_attribute("data-theme-layout", "qinglan")
        click("theme-publish", key)
        expect(loc('#sheet [name=brand]')).to_have_value("港湾网络")
        expect(loc('#sheet [name=layout]')).to_have_value("compact")
        expect(loc("#theme-demo canvas")).to_have_count(2)
        fits(page, True)
        snapshot(page, "editor")
        loc('.theme-fold:has([data-destination]) summary').click()
        loc('[name=override-console]').check()
        loc('[name=console-light]').fill("#ffffff")
        submit(False)
        expect(loc("#sheet-error")).to_contain_text("对比度不足")
        loc('[name=console-light]').fill("#005343")
        loc('[name=console-dark]').fill("#84ffe0")
        loc('.theme-fold:has([data-destination]) summary').click()
        loc('[data-binding=route_sections] summary').click()
        loc('[data-binding=route_sections] [data-key=addresses] [data-move=up]').click()
        loc('[data-binding=node_fields] summary').click()
        loc('[name=node_fields-pool]').uncheck()
        fits(page, True)
        page.set_viewport_size({"width": 360, "height": 760})
        fits(page, True)
        snapshot(page, "phone-editor")
        submit()
        expect(loc("#sheet")).to_be_hidden()
        expect(loc("html")).to_have_attribute("data-theme-shape", "square")
        expect(loc(".compact-header .brand")).to_have_text("港湾网络")
        fits(page)
        page.set_viewport_size({"width": 1360, "height": 820})
        with page.expect_download() as download:
            click("theme-export-zip", key)
        with zipfile.ZipFile(download.value.path()) as z:
            assert sorted(z.namelist()) == ["login.png", "logo.png", "theme.json"]
            exported = json.loads(z.read("theme.json"))["package"]
            design = exported["design"]
            assert design["node_fields"] == ["version", "address", "last_seen"]
            assert design["route_sections"] == ["addresses", "summary", "topology", "details"]
            assert design["pages"]["console"]["light"] == "#005343"
        snapshot(page, "cards")

        for mode in ("light", "dark"):
            tab = new_tab(mode, 360 if mode == "dark" else 1360)
            for path, dest in (("/admin", "login"), ("/", "portal"), ("/portal", "portal"), ("/pay", "pay"), ("/status", "status")):
                tab.goto(origin + path, wait_until="domcontentloaded" if path == "/status" else "networkidle")
                expect(tab.locator("html")).to_have_attribute("data-theme-shape", "square")
                assert tab.evaluate("getComputedStyle(document.documentElement).getPropertyValue('--accent').trim()") == design["pages"][dest][mode]
                tab.wait_for_function("()=>document.querySelector('img[src^=\"/api/v2/public/theme/logo/\"]')?.naturalWidth>0")
                if dest in ("login", "portal"):
                    expect(tab.locator(".theme-tagline")).to_have_text(design["login"])
                    assert "/api/v2/public/theme/background/" in tab.evaluate("getComputedStyle(document.body,'::before').backgroundImage")
                fits(tab)
                if dest == "login":
                    snapshot(tab, mode + "-login")
            tab.close()
        # Keep the actual public theme, CSS and modules. Only the fixtures for
        # route, node and subscription records use synthetic data.
        tab = new_tab("dark")
        tab.route("**/api/v2/state", lambda r: r.fulfill(json=STATE))
        portal = {**PORTAL, "subscriptions": [{"plan": "p", "expires": int(time.time()) + 10000, "endpoints": ["local.test:12345"]}]}
        tab.route("**/api/v2/portal/state", lambda r: r.fulfill(json=portal))
        tab.goto(origin + "/admin#routes", wait_until="networkidle")
        expect(tab.locator(".service-heading .status")).to_be_visible()
        expect(tab.locator(".service .notice").first).to_be_visible()
        assert tab.evaluate("getComputedStyle(document.documentElement).getPropertyValue('--accent').trim()") == "#84ffe0"
        assert tab.locator(".service-summary > div").evaluate_all("rows=>rows.map(v=>v.dataset.themeField)") == design["route_fields"]
        assert tab.locator(".routes-list").bounding_box()["y"] < tab.locator(".service-summary").bounding_box()["y"]
        assert tab.locator(".service-summary").bounding_box()["y"] < tab.locator(".topology").bounding_box()["y"]
        snapshot(tab, "routes")
        tab.set_viewport_size({"width": 360, "height": 760})
        tab.locator(".service-item").click()
        expect(tab.locator(".service-summary")).to_be_visible()
        fits(tab)
        snapshot(tab, "phone-route")
        tab.goto(origin + "/admin#resources", wait_until="networkidle")
        assert tab.locator(".theme-node-fields > div").evaluate_all("rows=>rows.map(v=>v.dataset.themeField)") == design["node_fields"]
        expect(tab.locator(".item-title .status")).to_be_visible()
        fits(tab)
        snapshot(tab, "phone-nodes")
        tab.goto(origin + "/portal", wait_until="networkidle")
        expect(tab.locator("#portal-home .portal-list")).to_be_visible()
        assert tab.locator("#portal-home > [data-theme-slot]").evaluate_all("rows=>rows.map(v=>v.dataset.themeSlot)") == ["entries","entries","summary","summary","help","help","help"]
        fits(tab)
        tab.close()
        page.bring_to_front()
        click("theme-reset")
        submit()
        assert loc("html").get_attribute("data-theme-shape") is None
        assert not loc('img[src^="/api/v2/public/theme/logo/"]').count()
        click("theme-uninstall", key)
        submit()
        click("theme-create")
        loc("#sheet [name=name]").fill("测试主题")
        loc("#sheet [name=logo]").set_input_files({"name": "logo.png", "mimeType": "image/png", "buffer": PNG})
        submit()
        expect(loc("#theme-demo canvas")).to_have_count(1)
        submit()
        expect(loc('[data-theme-id^="custom-"] h2')).to_contain_text("测试主题")
        click("theme-signed")
        click("theme-offer", "custom-harbor")
        expect(loc(".theme-meta")).to_contain_text("example")
        submit()
        expect(loc('[data-theme-id="custom-harbor"]')).to_contain_text("example")
        page.evaluate("async ()=>(await import('/assets/i18n.js')).setLanguage('en')")
        page.set_viewport_size({"width": 360, "height": 760})
        expect(loc('[data-do="theme-create"]')).to_have_text("Create theme")
        click("theme-publish", "custom-harbor")
        expect(loc("#sheet-title")).to_have_text("Brand and layout")
        expect(loc('[data-binding=node_fields] summary')).to_have_text("Node fields")
        loc('[data-binding=node_fields] summary').click()
        fits(page, True)
        snapshot(page, "phone-english")
        page.keyboard.press("Escape")
        expect(loc("#sheet")).to_be_hidden()
        assert not errors, errors
        print(engine, "PASS ZIP, media, global and per-page colors, dark/light, mobile layouts, bindings, export and signed install")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="both")
    parser.add_argument("--screenshots", type=Path)
    options = parser.parse_args()
    with sync_playwright() as playwright:
        for browser_name in (["chromium", "webkit"] if options.browser == "both" else [options.browser]):
            exercise(options, browser_name, playwright)
