#!/usr/bin/env python3
"""Test the anonymous status page locally, including language and privacy boundaries."""
import argparse
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright
from test_i18n import CSP, DASHBOARD, ORIGIN

STATUS = "/api/v2/public/status"
EMPTY = {"up": 0, "total": 0}
# Public aliases deliberately collide with UI dictionary entries.
PUBLIC = {
    "at": "2026-08-10T17:07:00Z",
    "items": [
        {"kind": "node", "alias": "登录", "state": "up", "days": [EMPTY]*6 + [{"up": 1, "total": 1}]},
        {"kind": "service", "alias": "语言", "state": "degraded", "days": [EMPTY]*6 + [{"up": 2, "total": 3}]},
        {"kind": "node", "alias": "保存", "state": "waiting", "days": [EMPTY]*7},
    ],
}


def exercise(engine, name):
    options = {"headless": True}
    if name == "chromium" and not Path(engine.executable_path).exists():
        options["channel"] = "chrome"
    browser = engine.launch(**options)
    context = browser.new_context(locale="en-US", color_scheme="light", reduced_motion="reduce",
                                  viewport={"width": 1360, "height": 860}, service_workers="block")
    context.add_cookies([{"name": "session", "value": "sample", "url": ORIGIN + "/api/v2/"}])
    errors = []
    responses = [200, 404, 503, 200, 200]

    def serve(route):
        if route.request.url == ORIGIN + "/api/v2/public/theme" and route.request.method == "GET":
            return route.fulfill(json={})
        request = route.request
        path = urlsplit(request.url).path
        if request.url.startswith(ORIGIN + "/") and request.method == "GET":
            if path == "/status":
                return route.fulfill(path=DASHBOARD / "status.html", headers={"Content-Security-Policy": CSP})
            if path.startswith("/assets/") and (DASHBOARD / path[1:]).is_file():
                return route.fulfill(path=DASHBOARD / path[1:])
            if path == STATUS and responses:
                if {"authorization", "cookie"} & request.all_headers().keys():
                    errors.append("public status sent credentials")
                code = responses.pop(0)
                return route.fulfill(status=code, json=PUBLIC if code == 200 else {})
        errors.append(request.url)
        return route.abort()

    context.route("**/*", serve)
    page = context.new_page()
    page.on("pageerror", lambda exc: errors.append(str(exc)))
    page.on("console", lambda msg: errors.append(msg.text) if "Content Security Policy" in msg.text else None)
    page.set_default_timeout(5000)
    loc = page.locator
    picker = loc("#language-picker")
    button = loc("[data-language]")
    root = loc("html")
    aliases = loc(".sb-uptime strong[translate=no]")
    tile = loc(".sb-uptime")
    refresh = loc("#sb-refresh")

    def fits():
        assert page.evaluate("document.documentElement.scrollWidth <= innerWidth + 1")
        assert page.evaluate("Array.from(document.querySelectorAll('dialog[open]')).every(d=>d.scrollWidth <= d.clientWidth+1)")

    try:
        page.goto(ORIGIN + "/status")
        expect(root).to_have_attribute("lang", "zh-CN")
        expect(aliases).to_have_text(["登录", "语言", "保存"])
        expect(loc("h1")).to_have_text("服务状态")
        button.click()
        picker.get_by_role("radio", name="English").check()
        page.keyboard.press("Escape")
        expect(button).to_be_focused()
        expect(root).to_have_attribute("lang", "zh-CN")
        button.click()
        picker.get_by_role("radio", name="English").check()
        picker.get_by_role("radio", name="深色").check()
        picker.get_by_role("radio", name="青色").check()
        picker.locator("[name=brand]").fill("My<em>Lab")
        picker.get_by_role("button", name="保存").click()
        expect(root).to_have_attribute("lang", "en")
        expect(root).to_have_attribute("data-dark", "true")
        expect(root).to_have_attribute("data-brand-color", "teal")
        expect(loc("[data-brand]")).to_have_text("My<em>Lab")
        expect(loc("[data-brand] em")).to_have_count(0)
        expect(page).to_have_title("Service status · My<em>Lab")
        expect(loc("h1")).to_have_text("Service status")
        expect(button).to_have_text("Language")
        expect(aliases).to_have_text(["登录", "语言", "保存"])
        expect(tile.locator(".status")).to_have_text(["Online", "Degraded", "Pending"])
        expect(tile.locator("small")).to_have_text([
            "Node · 100.00% uptime · 1 sample", "Route · 66.67% uptime · 3 samples", "Node · No samples"
        ])
        expect(loc(".sb-legend")).to_contain_text("Last 7 UTC days")
        last = tile.first.locator(".sb-days span").last
        for label in ["aria-label", "title"]:
            expect(last).to_have_attribute(label, "08-10 · 1 / 1 online")
        expect(refresh).to_have_text("Refresh status")
        expect(loc("#sb-connection")).to_have_text("Updates every minute")
        assert len(responses) == 4
        fits()
        page.set_viewport_size({"width": 360, "height": 780})
        fits()
        refresh.click()
        expect(loc("#public-items")).to_have_text("Status page unavailable")
        refresh.click()
        expect(loc("#public-items")).to_have_text("Status unavailable. Try again later.")
        expect(loc("#sb-connection")).to_have_text("Sync failed")
        refresh.click()
        expect(aliases).to_have_text(["登录", "语言", "保存"])
        expect(tile.first.locator(".status")).to_have_text("Online")
        page.reload()
        expect(aliases).to_have_text(["登录", "语言", "保存"])
        expect(root).to_have_attribute("lang", "en")
        expect(root).to_have_attribute("data-dark", "true")
        button.click()
        fits()
        picker.get_by_role("radio", name="简体中文").check()
        picker.get_by_role("button", name="Save").click()
        expect(loc("h1")).to_have_text("服务状态")
        expect(tile.first.locator(".status")).to_have_text("在线")
        expect(last).to_have_attribute("title", "08-10 · 1 / 1 次在线")
        expect(aliases).to_have_text(["登录", "语言", "保存"])
        assert not responses and not errors, (responses, errors)
        print(f"{name}: public status, language, resource aliases and anonymous access passed")
    finally:
        browser.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="both")
    choice = parser.parse_args().browser
    with sync_playwright() as playwright:
        for browser_name in (["chromium", "webkit"] if choice == "both" else [choice]):
            exercise(getattr(playwright, browser_name), browser_name)
