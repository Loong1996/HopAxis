#!/usr/bin/env python3
"""Exercise the local theme library in real browsers. All requests are intercepted."""
import argparse
import json
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright
from test_i18n import CSP, DASHBOARD, ORIGIN


def exercise(engine):
    options = {"headless": True}
    if engine.name == "chromium" and not Path(engine.executable_path).exists():
        options["channel"] = "chrome"
    browser = engine.launch(**options)
    errors = []
    context = browser.new_context(viewport={"width": 360, "height": 730}, service_workers="block")

    def serve(route):
        if route.request.url == ORIGIN + "/api/v2/public/theme" and route.request.method == "GET":
            return route.fulfill(json={})
        req = route.request
        path = urlsplit(req.url).path
        if req.url.startswith(ORIGIN + "/") and req.method == "GET":
            if path == "/":
                return route.fulfill(path=DASHBOARD / "index.html", headers={"Content-Security-Policy": CSP})
            if path.startswith("/assets/") and (DASHBOARD / path[1:]).is_file():
                return route.fulfill(path=DASHBOARD / path[1:])
            if path == "/api/v2/state":
                return route.fulfill(status=401, json={})
        errors.append(req.url)
        return route.abort()

    context.route("**/*", serve)
    page = context.new_page()
    page.on("pageerror", lambda exc: errors.append(str(exc)))
    page.on("console", lambda msg: errors.append(msg.text) if "Content Security Policy" in msg.text else None)
    page.set_default_timeout(5000)
    loc = page.locator
    dialog = loc("#language-picker")

    def open_library():
        loc(".login-theme [data-language]").click()
        loc("#theme-library summary").click()

    def fits():
        assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")
        assert dialog.evaluate("d=>d.scrollWidth <= d.clientWidth+1 && d.firstChild.scrollWidth <= d.firstChild.clientWidth+1")

    def load(payload):
        data = payload if isinstance(payload, bytes) else json.dumps(payload).encode()
        loc("#theme-file").set_input_files({"name": "theme.json", "mimeType": "application/json", "buffer": data})
        expect(loc("#theme-result")).to_be_visible()

    try:
        page.goto(ORIGIN + "/", wait_until="networkidle")
        loc("#password").fill("not-exported")
        open_library()
        loc("#theme-name").fill("Office")
        loc("#theme-add").click()
        loc("#theme-name").fill("Evening")
        dialog.locator("[name=brand]").fill("海岸")
        dialog.locator("[name=language][value=en]").check()
        dialog.locator("[name=theme][value=dark]").check()
        dialog.locator("[name=color][value=custom]").check()
        dialog.locator("[name=light]").fill("#ffffff")
        dialog.locator("[type=submit]").click()
        expect(loc("#theme-result")).to_contain_text("对比度不足")
        expect(dialog).to_be_visible()
        dialog.locator("[name=light]").fill("#005343")
        dialog.locator("[name=dark]").fill("#84ffe0")
        loc("#theme-add").click()
        expect(loc("#theme-select option")).to_have_count(3)
        fits()
        with page.expect_download() as download:
            loc("#theme-export").click()
        theme = json.loads(download.value.path().read_text())
        assert theme == {"version": 1, "name": "Evening", "language": "en", "theme": "dark",
                         "color": "custom", "brand": "海岸", "light": "#005343", "dark": "#84ffe0"}
        loc("#theme-select").select_option("Office")
        expect(dialog.locator("[name=brand]")).to_have_value("")
        for bad in [b"{", b"0" * 8193, [], {"version": 99}, {"theme": ["dark"]},
                    {"brand": "<em>hi</em>"}, {"name": "https://outside.test"},
                    {"color": "javascript:alert(1)"}, {"css": "a{}"}, {"__proto__": {}},
                    {"language": "constructor"}, {"dark": "#000000"}, {"light": "url(bad)"}]:
            if isinstance(bad, dict):
                bad = {**theme, **bad}
            load(bad)
            expect(loc("#theme-result.bad")).to_be_visible()
            expect(dialog.locator("[name=brand]")).to_have_value("")
            expect(loc("#theme-select option")).to_have_count(3)
        load(theme)
        expect(dialog.locator("[name=brand]")).to_have_value("海岸")
        expect(loc("#login h1")).to_have_text("HopAxis")
        page.keyboard.press("Escape")
        expect(loc("html")).to_have_attribute("lang", "zh-CN")
        open_library()
        loc("#theme-select").select_option("Evening")
        dialog.locator("[type=submit]").click()
        expect(loc("html")).to_have_attribute("lang", "en")
        expect(loc("#login h1")).to_have_text("海岸")
        expect(loc("#password")).to_have_value("not-exported")
        assert page.evaluate("getComputedStyle(document.documentElement).getPropertyValue('--accent').trim()") == "#84ffe0"
        page.reload(wait_until="networkidle")
        open_library()
        expect(loc("#theme-library summary")).to_have_text("Theme library")
        expect(loc("#theme-select option")).to_have_count(3)
        fits()
        loc("#theme-select").select_option("Evening")
        page.once("dialog", lambda alert: alert.accept())
        loc("#theme-remove").click()
        expect(loc("#theme-select option")).to_have_count(2)
        other = context.new_page()
        other.goto(ORIGIN + "/", wait_until="networkidle")
        expect(other.locator("#login h1")).to_have_text("海岸")
        loc("#theme-select").select_option("Office")
        dialog.locator("[type=submit]").click()
        expect(other.locator("#login h1")).to_have_text("HopAxis")
        assert not errors, errors
        print(engine.name, "PASS local themes, contrast, strict JSON, cancellation, reload and cross-tab preferences")
    finally:
        browser.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browser", choices=("chromium", "webkit", "both"), default="both")
    args = parser.parse_args()
    with sync_playwright() as pw:
        for name in (["chromium", "webkit"] if args.browser == "both" else [args.browser]):
            exercise(getattr(pw, name))
