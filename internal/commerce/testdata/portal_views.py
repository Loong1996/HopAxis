"""Portal navigation, read retries and delayed responses on an isolated HTTPS controller.

Run python3 -B internal/commerce/testdata/portal_views.py <hopaxis binary>.
"""
import contextlib
import secrets
import socket
import sys
import tempfile
import time
from collections import Counter
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "scripts"))
from test_ui import menu_item, launch, running, spare_port


def exercise(playwright, engine, binary):
    with contextlib.ExitStack() as stack:
        home = stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-portal-"))
        port = spare_port(socket.AF_INET)
        url = f"https://127.0.0.1:{port}"
        password = secrets.token_urlsafe(22)
        controller = stack.enter_context(running(binary, ["controller", "--data", home, "--listen", url[8:]],
                                                HOPAXIS_ADMIN_PASSWORD=password))
        browser = launch(playwright, engine)
        stack.callback(browser.close)
        page = browser.new_page(ignore_https_errors=True, base_url=url, locale="zh-CN", reduced_motion="reduce",
                                viewport={"width": 320, "height": 720})
        page.set_default_timeout(7000)
        errors, calls = [], Counter()
        page.on("pageerror", lambda e: errors.append(str(e)))

        def local(route):
            if not route.request.url.startswith(url + "/"):
                errors.append("external request blocked")
                return route.abort()
            return route.continue_()

        page.context.route("**/*", local)
        page.on("request", lambda r: calls.update([urlsplit(r.url).path]))
        for _ in range(120):
            assert controller.poll() is None
            try:
                with socket.create_connection(("127.0.0.1", port), timeout=.2):
                    break
            except OSError:
                time.sleep(.05)

        def api(path, payload=None):
            client = page.context.request
            address = "/api/v2/" + path
            response = client.get(address) if payload is None else client.post(address, data=payload)
            assert response.ok, (path, response.status)
            return response.json()

        def tab(name):
            item = menu_item(page, name, "#portal-nav")
            item.click()
            expect(item).to_have_attribute("aria-pressed", "true")

        def fit():
            assert page.evaluate("""() => document.documentElement.scrollWidth <= innerWidth &&
                [...document.querySelectorAll('#portal-nav button,#portal-nav .tabs,.sheet-body')].every(el =>
                el.scrollWidth <= el.clientWidth + 1 && el.getBoundingClientRect().right <= innerWidth)"""), engine

        def cleared():
            expect(page.locator("#portal-login")).to_be_visible()
            expect(page.locator("#sheet")).to_be_empty()
            expect(page.locator("#toast.visible")).to_have_count(0)
            for email in (alice["email"], bob["email"]):
                expect(page.locator("body")).not_to_contain_text(email)

        # Delay delivery of a real controller response without changing its body.
        def delay(path, trigger, status=200):
            waiting = []
            target = url + "/api/v2/portal/" + path
            page.route(target, lambda route: waiting.append((route, route.fetch())), times=1)
            trigger()
            deadline = time.monotonic() + 5
            while not waiting:
                assert time.monotonic() < deadline, path
                page.wait_for_timeout(10)
            route, response = waiting.pop()
            assert response.status == status, (path, response.status)

            def release():
                with page.expect_response(target):
                    route.fulfill(response=response)
                response.dispose()
            return release

        alice = {"email": "a" * 56 + "@example.test", "password": password}
        bob = {"email": "other@example.test", "password": password}
        api("login", {"password": password})
        api("commerce/accounts", alice)
        api("commerce/accounts", bob)
        api("commerce/action", {"action": "settings", "settings": {"tickets": True}})
        api("portal/login", alice)
        page.route("**/api/v2/portal/options", lambda route: route.abort(), times=1)
        page.goto("/portal", wait_until="networkidle")
        page.click('[data-do="retry"]')
        expect(page.locator(".biz-account")).to_contain_text(alice["email"])
        expect(page.locator("#portal-nav [role=group]")).to_have_count(3)
        tabs = page.locator("#portal-nav [data-do=tab]").evaluate_all("items => items.map(el => el.dataset.id)")
        expected = {"subs","plans","renewals","selfservice","billing","metered","account-limits","rewards","notices","tickets","telegram","discord"}
        assert expected <= set(tabs) and len(tabs) == len(set(tabs)), tabs
        for name in ("telegram", "discord", "renewals", "metered", "selfservice", "notices"):
            assert not calls["/api/v2/portal/" + name], name

        for name, ready in (
            ("plans", ".biz-empty"), ("renewals", "#portal-renewals .biz-empty"),
            ("selfservice", "#selfservice-portal h3"), ("billing", ".biz-empty"),
            ("metered", "#metered-portal h3"), ("rewards", ".details"),
            ("tickets", "[data-do=biz-new-ticket]"), ("discord", "[data-do=discord-refresh]"),
            ("telegram", "[data-do=tg-refresh]"), ("notices", "[data-do=customer-notice-options]"),
        ):
            tab(name)
            expect(page.locator(ready).first).to_be_visible()
            fit()
        page.click("[data-do=customer-notice-options]")
        page.check('#sheet [name=enabled]')
        fit()
        page.click("#sheet [type=submit]")
        expect(page.locator(".portal-count")).to_have_text("1")
        fit()
        page.click("[data-language]")
        page.check('#language-picker [value=en]')
        page.click("#language-picker [type=submit]")
        expect(page.locator("html")).to_have_attribute("lang", "en")
        for width in (320, 351, 360, 375, 414, 768, 1280):
            page.set_viewport_size({"width": width, "height": 800})
            fit()
        page.click("[data-do=customer-notice-all]")
        expect(page.locator(".portal-count")).to_have_count(0)

        # Focus and visibility often arrive together. Keep the active module alive.
        tab("telegram")
        button = page.wait_for_selector("[data-do=tg-refresh]")
        before = calls["/api/v2/portal/state"]
        mounted = calls["/api/v2/portal/telegram"]
        with page.expect_response("**/api/v2/portal/state"):
            page.evaluate("""() => {
                window.dispatchEvent(new Event('focus'))
                document.dispatchEvent(new Event('visibilitychange'))
            }""")
        assert button.evaluate("button=>button.isConnected")
        assert calls["/api/v2/portal/state"] == before + 1
        assert calls["/api/v2/portal/telegram"] == mounted

        release = delay("discord", lambda: tab("discord"))
        tab("discord")
        tab("tickets")
        release()
        assert calls["/api/v2/portal/discord"] == 2
        expect(page.locator("#discord-portal")).to_have_count(0)

        # Both submits share one write. If the following read fails, retry only that read.
        page.click("[data-do=biz-new-ticket]")
        page.fill("#sheet [name=subject]", "Only one request")
        page.fill("#sheet [name=text]", "Temporary controller")
        release = delay("action", lambda: page.eval_on_selector(
            "#sheet form", "form=>{form.requestSubmit();form.requestSubmit()}"))
        expect(page.locator("#sheet [type=submit]")).to_have_attribute("aria-busy", "true")
        page.route("**/api/v2/portal/state", lambda route: route.abort(), times=1)
        release()
        page.click("[data-do=retry]")
        expect(page.locator("#portal-content")).to_contain_text("Only one request")
        assert calls["/api/v2/portal/action"] == 1
        assert len(api("portal/state")["tickets"]) == 1

        # Ignore a late state response once another tab has replaced the cookie.
        # Simulate a response already buffered by a transport that does not
        # support cancellation. Exercise the stale-session guard as well as
        # the normal AbortController path used in the browser.
        page.evaluate("""() => {
            const fetch = window.fetch
            window.fetch = (url, opts) => {
                if (String(url).endsWith('/portal/state')) {
                    window.fetch = fetch
                    return fetch(url, {...opts, signal: undefined})
                }
                return fetch(url, opts)
            }
        }""")
        release = delay("state", lambda: page.click("[data-do=refresh]"))
        api("portal/login", bob)
        page.evaluate("new BroadcastChannel('hopaxis-portal').postMessage(null)")
        cleared()
        release()
        expect(page.locator("body")).not_to_have_class("busy")
        cleared()

        # A failed write from a dismissed sheet must not replace the session warning.
        page.reload(wait_until="networkidle")
        page.click("[data-do=redeem]")
        page.fill("#sheet [name=coupon]", "!")
        release = delay("codes/preview", lambda: page.click("#sheet [type=submit]"), status=422)
        api("portal/login", alice)
        page.evaluate("new BroadcastChannel('hopaxis-portal').postMessage(null)")
        cleared()
        warning = page.inner_text("#login-error")
        release()
        expect(page.locator("body")).not_to_have_class("busy")
        expect(page.locator("#login-error")).to_have_text(warning)
        cleared()
        assert not errors, errors
        print("PASS", engine, "portal navigation, unread count, single submit, retry and session invalidation")


if __name__ == "__main__":
    with sync_playwright() as pw:
        for browser_name in ("chromium", "webkit"):
            exercise(pw, browser_name, Path(sys.argv[1]).resolve())
