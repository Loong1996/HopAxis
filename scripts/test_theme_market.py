#!/usr/bin/env python3
"""Exercise the installed theme market against an ephemeral loopback controller."""
import argparse
import secrets
import socket
import tempfile
import time
from pathlib import Path

from playwright.sync_api import expect, sync_playwright
from test_ui import launch, running, spare_port


def exercise(binary, engine, pw):
    password = secrets.token_urlsafe(18)
    port = spare_port(socket.AF_INET)
    address = f"127.0.0.1:{port}"
    url = "https://" + address
    with tempfile.TemporaryDirectory(prefix="hopaxis-theme-") as root, running(
        binary, ["controller", "--data", root, "--listen", address], HOPAXIS_ADMIN_PASSWORD=password
    ) as controller:
        browser = launch(pw, engine)
        errors = []

        def tab():
            p = browser.new_page(ignore_https_errors=True, color_scheme="light", viewport={"width": 1360, "height": 820})
            p.set_default_timeout(6000)
            p.route("**/*", lambda r: r.continue_() if r.request.url.startswith(url + "/") else r.abort())
            p.on("pageerror", lambda exc: errors.append(str(exc)))
            p.on("console", lambda msg: errors.append(msg.text) if "Content Security Policy" in msg.text else None)
            return p

        page = tab()
        loc = page.locator

        def click(action, key=""):
            suffix = f'[data-id="{key}"]' if key else ""
            loc(f'[data-do="{action}"]' + suffix + ":visible").first.click()
            page.wait_for_selector("body:not(.busy)", state="attached")

        def submit():
            loc("#sheet [type=submit]").click()
            page.wait_for_selector("body:not(.busy)", state="attached")
            expect(loc("#sheet")).not_to_be_visible()

        def fits():
            assert page.evaluate("document.documentElement.scrollWidth <= innerWidth + 1")

        try:
            for _ in range(150):
                assert controller.poll() is None, "controller exited before listening"
                try:
                    with socket.create_connection(("127.0.0.1", port), timeout=0.2):
                        break
                except OSError:
                    time.sleep(0.05)
            page.goto(url + "/admin#themes")
            loc("#password").fill(password)
            loc("#login [type=submit]").click()
            expect(loc("#theme-market article").first).to_be_visible()
            click("theme-preview", "tide")
            loc("#theme-demo").get_by_text("HopAxis").first.wait_for()
            page.keyboard.press("Escape")
            expect(loc("html")).to_have_attribute("data-theme-layout", "qinglan")
            click("theme-install", "tide")
            click("theme-publish", "tide")
            loc("#sheet [name=brand]").fill("海岸")
            loc("#sheet [name=layout]").select_option("top")
            expect(loc("#theme-demo")).to_have_attribute("data-layout", "top")
            submit()
            expect(loc(".side-panel .brand")).to_have_text("海岸")
            expect(loc("html")).to_have_attribute("data-theme-layout", "top")
            fits()
            assert loc(".side-panel").bounding_box()["height"] < 200
            assert not loc('[data-do=theme-uninstall][data-id=tide]').count()
            other = tab()
            for path in ["/admin", "/", "/portal", "/pay", "/status"]:
                other.goto(url + path)
                expect(other.locator("html")).to_have_attribute("data-theme-layout", "top")
                expect(other.locator(".brand, .login h1, [data-brand]").first).to_have_text("海岸")
                assert other.evaluate("getComputedStyle(document.documentElement).getPropertyValue('--accent').trim()") == "#005c59"
            other.close()
            page.bring_to_front()
            click("theme-library")
            loc("#theme-name").fill("海风")
            loc("#theme-add").click()
            page.keyboard.press("Escape")
            click("theme-custom")
            submit()
            click("theme-upgrade")
            submit()
            expect(loc('[data-theme-id^="custom-"] h2')).to_have_text("海风 v2")
            click("theme-uninstall")
            submit()
            click("theme-publish", "tide")
            loc("#sheet [name=layout]").select_option("compact")
            submit()
            expect(loc("html")).to_have_attribute("data-theme-layout", "compact")
            fits()
            page.set_viewport_size({"width": 360, "height": 760})
            fits()
            click("theme-reset")
            submit()
            expect(loc(".compact-header .brand")).to_have_text("HopAxis")
            click("theme-uninstall", "tide")
            submit()
            expect(loc("[data-do=theme-install][data-id=tide]")).to_be_visible()
            assert not errors, errors
            print(engine, "PASS theme lifecycle, global branding on four pages, top/compact/mobile, local upgrade")
        finally:
            browser.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--browser", choices=["chromium", "webkit"], default="chromium")
    args = parser.parse_args()
    with sync_playwright() as playwright:
        exercise(args.binary.resolve(), args.browser, playwright)
