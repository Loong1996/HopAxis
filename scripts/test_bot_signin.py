#!/usr/bin/env python3
"""Exercise the real sign-in document against synthetic bot responses on loopback."""
import time

from playwright.sync_api import expect

from isolated_next import run


def check(lab):
    page = lab.new_page(320)
    loc = page.locator
    endpoint = lab.api + "bots/signin"
    calls = []
    expired = False
    handoff = "A" * 48

    def serve(route):
        req = route.request
        if req.method == "GET":
            return route.continue_()
        assert req.method == "POST"
        body = req.post_data_json
        action = body["action"]
        calls.append(action)
        if action == "status":
            return route.fulfill(json={"telegram": "1234", "discord": True})
        if action == "start":
            assert body["channel"] in ("discord", "telegram")
            return route.fulfill(json={"browser": "local-browser", "code": "local-command",
                                       "expires": int(time.time()) + (-10 if expired else 180)})
        if action == "poll":
            assert body["code"] == "local-command" and body["browser"] == "local-browser"
            if "pin" in body:
                assert body["pin"] == "Z123"
                return route.fulfill(json={"token": handoff})
            return route.fulfill(json={"ready": True})
        assert action == "widget" and body["channel"] == "telegram"
        return route.fulfill(json={"token": "invalid"})

    def lifecycle():
        page.evaluate("""() => {
          window.dispatchEvent(new Event('pagehide'))
          window.dispatchEvent(Object.assign(new Event('pageshow'), {persisted:true}))
        }""")
        expect(loc("#discord")).to_be_visible()

    page.route(endpoint, serve)
    # No external popup and no real credential exchange.
    page.add_init_script("""window.open = () => window""")
    page.goto(endpoint + "#tgWebAppData=synthetic")
    expect(loc("#mini")).to_be_visible()
    assert page.url == endpoint
    lifecycle()
    expect(loc("#mini")).to_have_count(0)

    # Only the current authorized popup may trigger a confirmation.
    prompts = []
    page.on("dialog", lambda d: (prompts.append(d.type), d.accept()))
    loc("#widget").click()
    page.evaluate("""() => {
      const data = {event:'auth_result', result:{id:42, hash:'synthetic'}}
      const origin = 'https://oauth.telegram.org'
      for (const e of [{data, origin, source:null}, {data, origin:location.origin, source:window},
                       {data, origin, source:window}]) dispatchEvent(new MessageEvent('message', e))
    }""")
    expect(loc("#result")).to_have_text("未收到有效登录凭据。")
    assert prompts == ["confirm"] and calls.count("widget") == 1 and page.url == endpoint

    expired = True
    loc("#telegram").click()
    expect(loc("#result")).to_contain_text("已过期")
    expect(loc("textarea")).to_have_count(0)
    expired = False
    loc("#discord").evaluate("item => {item.click(); item.click()}")
    expect(loc("#pin")).to_be_focused()
    expect(loc("textarea")).to_have_value("/hx mobile local-command")
    assert calls.count("start") == 2
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth + 1")
    loc("#pin").fill("ABCD")
    lifecycle()
    expect(loc("#pin")).to_have_count(0)
    expect(loc("textarea")).to_have_count(0)

    loc("#telegram").click()
    expect(loc("#pin")).to_be_focused()
    expect(loc("#pin")).to_have_value("")
    page.route(lab.origin + "/portal", lambda r: r.fulfill(content_type="text/html", body="<p>fixture</p>"))
    loc("#pin").fill("z123")
    loc("#pin").press("Enter")
    expect(page).to_have_url(lab.origin + "/portal#one-time=" + handoff)
    assert calls.count("start") == 3
    lab.evidence("signin", {"popup": True, "expired": True, "bfcache": True, "handoff": True})


if __name__ == "__main__":
    run(check, {"HOPAXIS_MIRROR_ONLY": "1"})
