#!/usr/bin/env python3
"""Run the read-only handoff wizard against simulated loopback data."""
import argparse
import shlex
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

from test_modules import check_layout
from test_ui import launch

DASHBOARD = Path(__file__).resolve().parents[1] / "internal" / "dashboard"


def exercise(browser, width, driver, standalone):
    page = browser.new_page(viewport={"width": width, "height": 850}, locale="zh-CN")
    page.set_default_timeout(5000)
    errors = []
    page.on("pageerror", lambda e: errors.append(str(e)))
    pin = "cafe" * 16
    info = dict(driver=driver, custom_tls=driver == "mysql", otp=True, revision=18,
                version="v2.1.0", fingerprint=pin, schema="example", busy=False)

    def respond(route):
        req = route.request
        url = urlsplit(req.url)
        path = url.path
        if req.method != "GET" or url.netloc != "127.0.0.1":
            errors.append((req.method, req.url))
            return route.abort()
        if path == "/":
            return route.fulfill(path=DASHBOARD / "index.html")
        if standalone and path == "/assets/modules.js":
            return route.fulfill(
                content_type="text/javascript",
                body="import handoff from './handoff.js'; export const modules=[handoff];"
                     "export const moduleById=new Map([[handoff.id,handoff]]);",
            )
        if path.startswith("/assets/") and ".." not in path:
            return route.fulfill(path=DASHBOARD / path[1:])
        if path == "/api/v2/public/theme":
            return route.fulfill(json={})
        if path == "/api/v2/state":
            return route.fulfill(json={"catalog": {}, "version": "v2.1.0", "revision": 18})
        if path == "/api/v2/handoff":
            return route.fulfill(json=info)
        errors.append(path)
        return route.abort()

    try:
        page.route("**/*", respond)
        page.goto("https://127.0.0.1/#handoff", wait_until="networkidle")
        loc = page.locator
        expect(loc("#handoff-pin")).to_have_value(pin)
        check_layout(page)
        loc("[data-do=handoff-start]").click()
        loc("#sheet input[name=target]").fill("10.20.0.20:9810")
        loc("#sheet input[name=ready]").check()
        loc("#sheet summary").click()
        loc("#sheet input[name=listen]").fill("10.20.0.10:9810")
        path = "/private/it's $(echo ignored)/new"
        loc("#sheet input[name=dir]").fill(path)
        check_layout(page)
        submit = loc("#sheet button[type=submit]")
        info["revision"] += 1
        submit.click()
        expect(loc("#sheet-error")).to_contain_text("源信息已变化")
        info["revision"] -= 1
        submit.click()
        expect(loc("#handoff-receive")).to_be_visible()
        check_layout(page)
        receive = loc("#handoff-receive").input_value()
        args = shlex.split(receive.splitlines()[-1])
        assert args[:3] == ["hopaxis", "handoff", "receive"]
        assert args[args.index("--data") + 1] == path
        assert args[args.index("--fingerprint") + 1] == pin
        assert args[args.index("--revision") + 1] == "18"
        assert "--retire-source" in args and "--otp-file" in args
        assert ("--tls-key" in args) == info["custom_tls"]
        assert ("export HOPAXIS_DB_DRIVER=" + driver in receive) == (driver != "sqlite")
        assert "hopaxis controller" in loc("#handoff-start").input_value()
        assert "--target '10.20.0.20:9810'" in loc("#handoff-relay").input_value()
        assert not errors, errors
        print("PASS", driver, width, "read-only wizard, revision guard, commands and layout")
    finally:
        page.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--standalone", action="store_true", help="test the handoff module alone")
    args = parser.parse_args()
    with sync_playwright() as pw:
        browser = launch(pw, "chromium")
        try:
            for width, driver in ((390, "mysql"), (1280, "postgres"), (390, "sqlite")):
                exercise(browser, width, driver, args.standalone)
        finally:
            browser.close()
