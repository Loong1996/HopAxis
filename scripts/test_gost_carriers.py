#!/usr/bin/env python3
"""Render the real GOST editor with fully intercepted, local-only requests."""
import argparse
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright
from test_dns_groups import DASHBOARD
from test_modules import check_layout
from test_ui import launch


def exercise(browser, width, locale, output):
    page = browser.new_page(viewport={"width": width, "height": 840}, locale=locale,
                            service_workers="block", reduced_motion="reduce")
    page.set_default_timeout(5000)
    if locale == "en":
        page.add_init_script("localStorage.setItem('hopaxis-language','en')")
    errors, drafts = [], []
    page.on("pageerror", lambda e: errors.append(str(e)))
    nodes = [
        dict(id="a", name="Entry A", address="127.0.0.1", egress_ip="10.77.0.1"),
        dict(id="x", name="Exit X", address="10.77.0.2"),
        dict(id="y", name="Exit Y", address="10.77.0.3"),
    ]
    default = dict(id="t", name="TLS", driver="gost", protocol="both",
                   paths=[dict(entry="a", hops=["x"])], allow=["127.0.0.1"])
    private = dict(default, id="wg", name="WG", carrier="mux-tcp", wireguard="site")
    future = dict(default, id="future", name="Future", carrier="unknown")
    catalog = dict(nodes=nodes, templates=[default, private, future])
    capable = ["gost-relay", "gost-carrier-v1", "wireguard-v1", "gost-wg-tcp-v1"]
    status = [dict(id=n["id"], online=True, enrolled=True,
                   drivers=capable[:-1] if n["id"] == "x" else capable) for n in nodes]
    state = dict(catalog=catalog, nodes=status, version="test", revision=1)

    def reply(route):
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
                drafts.append(req.post_data_json["catalog"])
                return route.fulfill(json={"id": "preview", "plan": {"changes": ["test"]}})
        errors.append(req.url)
        route.abort()

    def check(name):
        check_layout(page)
        if output:
            output.mkdir(exist_ok=True, parents=True)
            page.screenshot(path=output / f"gost-{name}-{locale}-{width}.png")

    try:
        page.route("**/*", reply)
        page.goto("https://127.0.0.1/#templates", wait_until="networkidle")
        loc = page.locator
        expect(loc("[data-do=edit-templates][data-id=t]")).to_be_visible()
        loc("[data-do=edit-templates][data-id=t]").click()
        mode = loc("#sheet [name=carrier]")
        profile = loc("#sheet [name=wireguard]")
        submit = loc("#sheet button[type=submit]")
        back = loc("#sheet [data-do=back]")
        close = loc("#sheet [data-do=close]")

        def preview():
            with page.expect_response("https://127.0.0.1/api/v2/plans"):
                submit.click()
            expect(loc("#sheet .changes")).to_be_visible()
            return drafts[-1]["templates"][0]

        expect(mode).to_have_value("")
        expect(loc("#sheet .gost-private")).to_be_hidden()
        assert "carrier" not in preview()
        back.click()
        mode.select_option("tcp")
        expect(loc("#sheet .gost-private")).to_be_visible()
        expect(loc("#sheet .gost-private")).to_contain_text("gost_tcp")
        expect(profile).to_be_visible()
        assert profile.evaluate("el => el.required")
        submit.click()
        assert len(drafts) == 1
        profile.fill("site")
        mode.scroll_into_view_if_needed()
        if locale == "en":
            expect(mode.locator("option:checked")).to_contain_text("WireGuard only")
            expect(loc("#sheet .gost-private")).to_contain_text("without extra TLS")
        check("editor")
        item = preview()
        assert item["carrier"] == "tcp" and item["wireguard"] == "site"
        expect(loc("#sheet .group-review")).to_contain_text("WireGuard site")
        expect(loc("#sheet .group-review .notice")).to_contain_text("gost-wg-tcp-v1")
        expect(loc("#sheet .group-review .notice")).to_contain_text("Exit X")
        expect(loc("#sheet .group-review .notice")).not_to_contain_text("Entry A")
        check("preview")
        back.click()
        mode.select_option("mux-tcp")
        assert preview()["carrier"] == "mux-tcp"
        back.click()
        expect(loc("#sheet [data-do=add-hop]")).to_be_disabled()
        mode.select_option("wss")
        loc("#sheet [data-do=add-hop]").click()
        loc("#sheet [name=hop]").last.select_option("y")
        mode.select_option("mux-tcp")
        submit.click()
        expect(loc("#sheet-error")).to_contain_text("WireGuard")
        assert len(drafts) == 3
        loc("#sheet [data-do=remove-hop]").last.click()
        mode.select_option("mux-wss")
        assert not profile.evaluate("el => el.required")
        profile.fill("")
        assert preview()["carrier"] == "mux-wss"
        close.click()
        loc("[data-do=edit-templates][data-id=wg]").click()
        expect(mode).to_have_value("mux-tcp")
        expect(profile).to_have_value("site")
        close.click()
        loc("[data-do=edit-templates][data-id=future]").click()
        expect(mode).to_have_value("unknown")
        submit.click()
        expect(loc("#sheet-error")).to_contain_text("GOST")
        assert len(drafts) == 4
        close.click()
        loc("[data-do=use-template][data-id=wg]").click()
        expect(loc(".template-info")).to_contain_text("mux-tcp")
        expect(loc(".template-info")).to_contain_text("WireGuard site")
        assert not errors, errors
        print(f"GOST carriers {locale}, {width}px, {len(drafts)} previews passed")
    finally:
        page.close()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--browser", choices=("webkit", "chromium"), default="webkit")
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    with sync_playwright() as p:
        browser = launch(p, args.browser)
        try:
            for width, locale in [(1280, "zh-CN"), (390, "zh-CN"), (390, "en")]:
                exercise(browser, width, locale, args.output)
        finally:
            browser.close()


if __name__ == "__main__":
    main()
