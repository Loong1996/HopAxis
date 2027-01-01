"""Exercise notification confirmation and channel selection without any delivery."""
import contextlib
import secrets
import socket
import sys
import tempfile
import time
from pathlib import Path

from playwright.sync_api import expect, sync_playwright

from test_ui import launch, running, spare_port


def exercise(engine, playwright, binary):
    with contextlib.ExitStack() as stack:
        root = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-notices-")))
        address = f"127.0.0.1:{spare_port(socket.AF_INET)}"
        origin = "https://" + address
        password = secrets.token_urlsafe(20)
        server = stack.enter_context(running(binary, [
            "controller", "--listen", address, "--data", root,
        ], HOPAXIS_ADMIN_PASSWORD=password))
        browser = launch(playwright, engine)
        stack.callback(browser.close)
        page = browser.new_page(ignore_https_errors=True, locale="zh-CN",
                                viewport={"width": 390 if engine == "webkit" else 1280, "height": 840})
        page.set_default_timeout(5000)
        errors, sends = [], []
        page.on("pageerror", lambda exc: errors.append(str(exc)))

        def local(route):
            req = route.request
            if req.url == origin + "/api/v2/notifications/test":
                sends.append(req.post_data_json)
                route.fulfill(json={"ok": True})
            elif req.url.startswith(origin + "/"):
                route.continue_()
            else:
                errors.append("blocked external URL")
                route.abort()

        page.context.route("**/*", local)
        for _ in range(120):
            assert server.poll() is None
            try:
                with socket.create_connection(("127.0.0.1", int(address.split(":")[1])), timeout=.2):
                    break
            except OSError:
                time.sleep(.05)
        page.goto(origin + "/admin#notifications")
        loc = page.locator
        loc("#password").fill(password)
        loc("#login [type=submit]").click()
        expect(loc("main h1")).to_have_text("通知与日报")
        loc("[data-do=notice-edit]").click()
        field = lambda name: loc("#sheet [name=" + name + "]")
        submit = loc("#sheet [type=submit]")
        field("kind").select_option("smtp")
        expect(loc("#smtp-settings")).to_be_visible()
        field("kind").select_option("telegram")
        field("enabled").check()
        field("recipient").fill("42")
        field("secret").fill("123:example_token_abcdef")
        field("kind").select_option("webhook")
        expect(loc("#notify-recipient")).to_be_hidden()
        field("enabled").check()
        field("secret").fill("https://127.0.0.1:1/not-sent")
        field("kind").select_option("telegram")
        expect(field("recipient")).to_have_value("42")
        submit.click()
        expect(loc("#sheet")).to_contain_text("Telegram、HTTPS Webhook")
        # No alert or daily digest can be generated from this empty controller.
        expect(loc("#notification-center")).to_contain_text("通知已关闭")
        loc("#sheet [data-do=back]").click()
        expect(field("enabled")).to_be_checked()
        submit.click()
        submit.click()
        expect(loc("#notification-center")).to_contain_text("已启用 2 个渠道")
        expect(loc("main [data-do=notice-test]")).to_have_count(2)
        loc("[data-do=notice-channel][data-id=webhook]").click()
        expect(field("secret")).to_have_value("")
        loc("#sheet [data-do=close]").click()
        loc("[data-do=notice-test][data-id=telegram]").click()
        expect(loc("#sheet")).to_contain_text("Telegram")
        loc("#sheet [data-do=back]").click()
        assert sends == []
        loc("[data-do=notice-test][data-id=webhook]").click()
        expect(loc("#sheet")).to_contain_text("HTTPS Webhook")
        submit.click()
        expect(loc("#sheet")).not_to_be_visible()
        assert sends == [{"kind": "webhook", "version": 2}]
        assert page.evaluate("document.documentElement.scrollWidth<=innerWidth")
        assert not errors, errors
        print(engine, "PASS independent channels, save and test confirmations, no credential echo")


if __name__ == "__main__":
    with sync_playwright() as pw:
        for name in ("chromium", "webkit"):
            exercise(name, pw, str(Path(sys.argv[1]).resolve()))

