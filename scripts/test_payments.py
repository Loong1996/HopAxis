#!/usr/bin/env python3
"""Offline checkout regression tests. All requests are handled in memory."""
import argparse
from pathlib import Path
import time
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

DASHBOARD = Path(__file__).resolve().parents[1] / "internal/dashboard"
ORIGIN = "https://panel.invalid"
ORDER = "HA" + "a" * 28


def exercise(engine, name):
    options = {"headless": True}
    if name == "chromium" and not Path(engine.executable_path).exists():
        options["channel"] = "chrome"
    browser = engine.launch(**options)
    context = browser.new_context(service_workers="block", viewport={"width": 390, "height": 844})
    errors = []
    posts = []
    session = {"account": "alice"}

    def serve(route):
        if route.request.url == ORIGIN + "/api/v2/public/theme" and route.request.method == "GET":
            return route.fulfill(json={})
        r = route.request
        path = urlsplit(r.url).path
        if not r.url.startswith(ORIGIN + "/"):
            errors.append(r.url)
            return route.abort()
        if path == "/pay":
            return route.fulfill(path=DASHBOARD / "pay.html")
        if path == "/peer":
            return route.fulfill(content_type="text/html", body="<!doctype html><title>Portal</title>")
        if path.startswith("/assets/") and (DASHBOARD / path[1:]).is_file():
            return route.fulfill(path=DASHBOARD / path[1:])
        if path.endswith("/qr"):
            return route.fulfill(path=DASHBOARD / "assets/logo.svg")
        if path == "/api/v2/pay" and r.method == "GET":
            if session.pop("fail_read", False):
                return route.abort()
            if session["account"] == "proxy":
                return route.fulfill(status=401, content_type="text/html", body="Sign in")
            if not session["account"]:
                return route.fulfill(status=401, json={"error": "expired"})
            now = int(time.time())
            common = dict(live=True, status="pending", created=now, cents=505)
            orders = [
                dict(common, id=ORDER, provider="paypal", url="https://checkout.invalid/paypal"),
                dict(common, id="HA" + "b"*28, provider="wechat", qr=True),
                dict(common, id="HA" + "c"*28, provider="usdt_tron", network="tron",
                     url="https://checkout.invalid/usdt", usdt="1.50007", expires=now+300),
            ]
            if session["account"] != "alice":
                orders = [dict(common, id="HA" + "d"*28, provider="paypal", url="https://checkout.invalid/bob")]
            if session.get("expired"):
                for order in orders:
                    order["expires"] = now - 1
            account = "" if session["account"] == "unbound" else session["account"]
            return route.fulfill(json=dict(account=account, orders=orders,
                                           channels=[dict(kind="paypal", live=True)], min_cents=100, max_cents=10000))
        if r.method == "POST" and path == "/api/v2/pay":
            posts.append(r.post_data_json)
            if posts[-1].get("account") != session["account"]:
                return route.fulfill(status=401, json={"error": "account changed"})
            return route.fulfill(json={"id": ORDER})
        if r.method == "POST" and path == f"/api/v2/pay/orders/{ORDER}/confirm":
            posts.append(path)
            return route.fulfill(status=404, json={"error": "unknown order"})
        errors.append(r.url)
        return route.abort()

    context.route("**/*", serve)
    peer = context.new_page()
    peer.goto(ORIGIN + "/peer")
    peer.evaluate("window.sessions = new BroadcastChannel('hopaxis-portal')")
    page = context.new_page()
    page.set_default_timeout(4500)
    page.on("pageerror", lambda exc: errors.append(str(exc)))
    page.on("dialog", lambda dialog: dialog.accept())
    loc = page.locator

    def open_alice():
        session["account"] = "alice"
        page.goto(ORIGIN + "/pay?order=" + ORDER)
        expect(loc(".pay-row")).to_have_count(3)
        expect(loc(".pay-row a")).to_have_count(2)
        expect(loc(".pay-row img")).to_have_count(1)
        expect(loc("[data-confirm]")).to_have_count(1)
        expect(loc("#pay-body")).to_contain_text("1.50007 USDT")

    def cleared():
        expect(loc("#pay-message")).to_have_text("请返回用户中心登录后再充值。")
        expect(loc("#pay-body > *")).to_have_count(0)
        assert ORDER not in loc("body").inner_text()

    try:
        open_alice()
        session["account"] = None
        loc("#pay-refresh").click()
        cleared()

        open_alice()
        session["account"] = "proxy"
        loc("#pay-refresh").click()
        expect(loc(".pay-row")).to_have_count(0)
        expect(loc("#pay-form")).to_have_count(0)
        session["account"] = "bob"
        loc("#pay-refresh").click()
        cleared()

        # No browser signal arrived yet. The POST must carry the original
        # account even though the shared session has already changed.
        open_alice()
        loc("#pay-form [name=value]").fill("5.05")
        session["account"] = "bob"
        loc("#pay-form button").click()
        cleared()
        assert posts[-1]["account"] == "alice" and posts[-1]["cents"] == 505

        open_alice()
        loc("[data-confirm]").click()
        cleared()
        assert posts[-1] == f"/api/v2/pay/orders/{ORDER}/confirm"

        # Deliver a response from Alice after another tab switches to Bob.
        open_alice()
        page.evaluate("""() => {
            const send = window.fetch
            window.fetch = async (...args) => {
              window.fetch = send
              const response = await send(...args)
              await new Promise(resolve => window.release = resolve)
              return response
            }
        }""")
        loc("#pay-refresh").click()
        page.wait_for_function("typeof window.release === 'function'")
        session["account"] = "bob"
        peer.evaluate("sessions.postMessage(null)")
        cleared()
        page.evaluate("""async () => {
            window.release()
            await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
        }""")
        cleared()

        # The focus fallback works even if the portal cannot broadcast.
        open_alice()
        loc("#pay-form [name=value]").fill("6.55")
        page.evaluate("window.dispatchEvent(new Event('focus'))")
        expect(loc("#pay-form [name=value]")).to_have_value("6.55")
        session["account"] = "bob"
        page.evaluate("window.dispatchEvent(new Event('focus'))")
        cleared()

        open_alice()
        page.evaluate("window.dispatchEvent(new Event('pagehide'))")
        expect(loc("#pay-body > *")).to_have_count(0)
        session["account"] = "bob"
        page.evaluate("window.dispatchEvent(Object.assign(new Event('pageshow'), {persisted:true}))")
        cleared()
        assert len(posts) == 2 and not errors, (posts, errors)
        session["account"] = "unbound"
        page.goto(ORIGIN + "/pay?order=" + ORDER)
        expect(loc("#pay-form [type=submit]")).to_be_disabled()
        expect(loc(".pay-row, #pay-lookup")).to_have_count(0)
        loc("#pay-form [name=value]").fill("4.44")
        session["account"] = "alice"
        session["expired"] = True
        loc("#pay-refresh").click()
        expect(loc(".pay-row")).to_have_count(3)
        expect(loc("#pay-form [name=value]")).to_have_value("")
        expect(loc(".pay-row a, .pay-row img, [data-confirm], [data-quote-until]")).to_have_count(0)
        assert "1.50007" not in loc("body").inner_text()

        # A submitted payment followed by a failed read must not be posted
        # again on retry. Also exercise duplicate submit events in one turn.
        session["expired"] = False
        session["fail_read"] = True
        loc("#pay-form [name=value]").fill("7.89")
        loc("#pay-form").evaluate("form=>{form.requestSubmit();form.requestSubmit()}")
        expect(loc("#pay-form, .pay-row")).to_have_count(0)
        loc("#pay-refresh").click()
        expect(loc(".pay-row")).to_have_count(3)
        expect(loc("#pay-form [name=value]")).to_have_value("")
        assert len(posts) == 3 and posts[-1]["cents"] == 789 and posts[-1]["account"] == "alice"
        assert not errors, errors
        print(f"{name}: account isolation, expiry, PayPal ownership, duplicate submits and read-only retry passed")
    finally:
        browser.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="both")
    choice = parser.parse_args().browser
    with sync_playwright() as playwright:
        for browser_name in (["chromium", "webkit"] if choice == "both" else [choice]):
            exercise(getattr(playwright, browser_name), browser_name)
