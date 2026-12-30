#!/usr/bin/env python3
"""Exercise the FXP V3 template form with a fully intercepted local console."""
import argparse
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

from test_dns_groups import DASHBOARD
from test_modules import check_layout
from test_ui import launch


def exercise(browser, width, locale, output):
    page = browser.new_page(viewport={"width": width, "height": 850}, locale=locale,
                            service_workers="block", reduced_motion="reduce")
    page.set_default_timeout(6000)
    errors, previews = [], []
    page.on("pageerror", lambda error: errors.append(str(error)))
    en = locale == "en"
    if en:
        page.add_init_script("localStorage.setItem('hopaxis-language','en')")
    nodes = [dict(id="a", name="入口甲", address="127.0.0.1"),
             dict(id="x", name="出口乙", address="127.0.0.2")]
    template = dict(id="t", name="V3", driver="fxp-v3", protocol="both",
                    paths=[dict(entry="a", hops=["x"])], allow=["127.0.0.1"])
    catalog = dict(nodes=nodes, templates=[template, {**template, "id": "w", "name": "WS", "fxp_v3_transport": "ws"}])
    state = dict(revision=1, version="unit", catalog=catalog, nodes=[
        dict(id="a", enrolled=True, online=True, drivers=["fxp-v3", "fxp-v3-http-v1", "fxp-v3-ws-v1"]),
        dict(id="x", enrolled=True, online=True, drivers=["fxp-v3", "fxp-v3-http-v1"]),
    ])

    def respond(route):
        req = route.request
        url = urlsplit(req.url)
        if url.netloc == "127.0.0.1":
            if url.path == "/":
                return route.fulfill(path=DASHBOARD / "index.html")
            if url.path.startswith("/assets/") and ".." not in url.path:
                return route.fulfill(path=DASHBOARD / url.path[1:])
            if url.path == "/api/v2/public/theme":
                return route.fulfill(json={})
            if url.path == "/api/v2/state":
                return route.fulfill(json=state)
            if url.path == "/api/v2/plans" and req.method == "POST":
                previews.append(req.post_data_json["catalog"])
                return route.fulfill(json={"id": "test", "plan": {"changes": ["Test preview"]}})
        errors.append(req.url)
        return route.abort()

    def shot(label):
        check_layout(page)
        if output:
            output.mkdir(parents=True, exist_ok=True)
            page.screenshot(path=output / f"fxp-v3-{label}-{locale}-{width}.png")

    try:
        page.route("**/*", respond)
        page.goto("https://127.0.0.1/#templates", wait_until="networkidle")
        loc = page.locator
        if errors:
            raise AssertionError(errors)
        expect(loc("[data-do=inspect-templates][data-id=w]")).to_contain_text("WebSocket")
        loc("[data-do=edit-templates][data-id=t]").click()
        mode = loc("#sheet [name=fxp_v3_transport]")
        ack = loc("#sheet [name=fxp_plaintext_ack]")
        submit = loc("#sheet button[type=submit]")
        back = loc("#sheet [data-do=back]")
        close = loc("#sheet [data-do=close]")
        protocol = loc("#sheet [name=protocol]")
        driver = loc("#sheet [name=driver]")

        def preview():
            with page.expect_response("https://127.0.0.1/api/v2/plans"):
                submit.click()
            expect(loc("#sheet .changes")).to_be_visible()
            return previews[-1]["templates"][0]

        expect(mode).to_have_value("tls")
        expect(ack).to_be_hidden()
        assert "fxp_v3_transport" not in preview()
        expect(loc("#sheet")).to_contain_text("TLS")
        back.click()
        mode.select_option("http")
        expect(ack).to_be_visible()
        expect(ack).not_to_be_checked()
        expect(loc(".fxp-plaintext")).to_contain_text("no outer TLS" if en else "握手信息在链路上可见")
        submit.click()
        expect(ack).not_to_be_checked()
        assert len(previews) == 1
        ack.check()
        loc('#fxp-v3-fields summary').click()
        loc('[name=v3_host]').fill('edge.example.org')
        loc('[name=v3_path]').fill('/service')
        loc('[name=v3_multiplex]').select_option('no')
        expect(loc('[name=v3_server_name]')).to_be_hidden()
        saved = preview()
        assert saved["fxp_v3_options"] == dict(host="edge.example.org", path="/service", multiplex=False)
        assert saved["fxp_v3_transport"] == "http" and "fxp_plaintext_ack" not in saved
        expect(loc("#sheet")).not_to_contain_text("fxp-v3-http-v1")
        back.click()
        mode.select_option("ws")
        expect(ack).not_to_be_checked()
        expect(loc(".fxp-ws-note")).to_be_visible()
        ack.check()
        shot("form")
        assert preview()["fxp_v3_transport"] == "ws"
        assert previews[-1]["templates"][0]["fxp_v3_options"]["multiplex"] is False
        expect(loc("#sheet")).to_contain_text("出口乙 · fxp-v3-ws-v1")
        expect(loc("#sheet")).not_to_contain_text("入口甲 · fxp-v3-ws-v1")
        shot("preview")
        back.click()
        protocol.select_option("udp")
        expect(mode).to_be_disabled()
        expect(mode).to_be_hidden()
        assert "fxp_v3_transport" not in preview()
        assert "fxp_v3_options" not in previews[-1]["templates"][0]
        expect(loc("#sheet")).not_to_contain_text("TLS")
        back.click()
        protocol.select_option("tcp")
        expect(mode).to_have_value("tls")
        mode.select_option("ws")
        driver.select_option("fxp-v1")
        expect(mode).to_be_hidden()
        assert "fxp_v3_transport" not in preview()
        close.click()
        loc("[data-do=edit-templates][data-id=w]").click()
        expect(mode).to_have_value("ws")
        expect(ack).not_to_be_checked()
        mode.select_option("tls")
        preview()
        assert "fxp_v3_transport" not in previews[-1]["templates"][1]
        close.click()
        loc("[data-do=use-template][data-id=w]").click()
        expect(loc(".template-info")).to_contain_text("WebSocket")
        expect(loc(".template-info")).to_contain_text("cleartext handshake" if en else "外层明文")
        loc("#sheet [name=template_id]").select_option("")
        driver.select_option("fxp-v3")
        mode.select_option("http")
        loc("#sheet [name=entry]").select_option("a")
        loc("#sheet [data-do=add-hop]").click()
        loc("#sheet [name=hop]").select_option("x")
        loc("#sheet [name=allow]").fill("127.0.0.1")
        loc("#sheet [name=target]").fill("127.0.0.1:30301")
        ack.check()
        preview()
        assert previews[-1]["templates"][-1]["fxp_v3_transport"] == "http"
        assert not errors, errors
        print(f"FXP V3 {locale} width {width}: {len(previews)} previews, PASS")
    finally:
        page.close()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--browser", choices=("chromium", "webkit"), default="chromium")
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    with sync_playwright() as p:
        browser = launch(p, args.browser)
        try:
            for width, language in [(1300, "zh-CN"), (390, "zh-CN"), (390, "en")]:
                exercise(browser, width, language, args.output)
        finally:
            browser.close()


if __name__ == "__main__":
    main()
