#!/usr/bin/env python3
"""Exercise automatic IX sources on a disposable controller, using only loopback."""
import argparse
from pathlib import Path
import secrets
import socket
import tempfile
import time

from playwright.sync_api import expect, sync_playwright
from test_modules import check_layout
from test_ui import launch, running, spare_port


def exercise(binary, engine, browser, width, shots):
    address = f"127.0.0.1:{spare_port(socket.AF_INET)}"
    origin = "https://" + address
    api = origin + "/api/v2/"
    password = secrets.token_urlsafe(24)
    with tempfile.TemporaryDirectory(prefix="ix-console-") as root, running(
        binary, ["controller", "--listen", address, "--data", root],
        HOPAXIS_ADMIN_PASSWORD=password, HOPAXIS_ALLOW_OFFICIAL_PACKAGES="0",
    ) as controller:
        page = browser.new_page(viewport={"width": width, "height": 840}, locale="zh-CN",
                                reduced_motion="reduce", service_workers="block", ignore_https_errors=True)
        page.set_default_timeout(6000)
        errors = []
        page.on("pageerror", lambda err: errors.append(str(err)))
        page.route("**/*", lambda r: r.continue_() if r.request.url.startswith(origin+"/") else r.abort())
        for _ in range(120):
            assert controller.poll() is None
            try:
                with socket.create_connection(("127.0.0.1", int(address.split(":")[1])), timeout=.2):
                    break
            except OSError:
                time.sleep(.05)
        else:
            raise AssertionError("controller did not start")

        def post(path, body):
            response = page.request.post(api+path, data=body)
            assert response.ok, response.text()
            return response.json()

        post("login", {"password": password})
        nodes = [dict(id="edge", name="阿里云轻量广州", address="localhost", pool="24000-24010"),
                 dict(id="ix", name="云途IX", address="127.0.0.1", bind="127.0.0.1", pool="25000-25004")]
        plan = post("plans", dict(revision=0, catalog=dict(nodes=nodes)))
        assert post("plans/"+plan["id"]+"/apply", {})["job"]["status"] == "succeeded"
        loc = page.locator
        sheet = loc("#sheet")
        submit = loc("#sheet [type=submit]")

        def shot(label):
            check_layout(page)
            if shots:
                shots.mkdir(parents=True, exist_ok=True)
                page.screenshot(path=shots/f"{engine}-{width}-{label}.png")

        page.goto(origin+"/admin#templates", wait_until="networkidle")
        loc("[data-do=new-templates]").first.click()
        loc("#sheet [name=name]").fill("测试线路")
        loc("[name=driver]").select_option("native")
        if not loc("#sheet [name=entry]:visible").count():
            loc("[data-do=add-path]").first.click()
        loc("#sheet [name=entry]:visible").first.select_option("edge")
        loc("#sheet [data-do=add-hop]:visible").first.click()
        loc("#sheet [name=hop]:visible").first.select_option("ix")
        loc("#sheet [name=allow]").fill("192.0.2.23")
        submit.click()
        expect(loc("#sheet-title")).to_have_text("变更预览")
        expect(sheet).to_contain_text("域名的全部同族 IP")
        shot("preview")
        submit.click()
        expect(loc("#sheet[open],body.busy")).to_have_count(0)
        state = page.request.get(api+"state").json()
        assert len(state["catalog"]["templates"]) == 1
        assert not state["catalog"]["nodes"][0].get("egress_ip")
        assert not state["plan"]["listeners"]
        loc("[data-do=inspect-templates]").first.click()
        loc("[data-ix-details] summary").click()
        expect(loc("[data-ix-body]")).to_contain_text("127.0.0.1")
        expect(loc("[data-ix-body]")).to_contain_text("IPv4")
        expect(loc("[data-ix-body]")).to_contain_text("阿里云轻量广州")
        shot("details")
        loc("[data-ix-read]").click()
        expect(loc("[data-ix-read]")).to_be_enabled()
        loc("#sheet [data-do=close]").click()
        page.goto(origin+"/admin#resources")
        loc("[data-do=inspect-nodes][data-id=edge]").click()
        loc("[data-ix-details] summary").click()
        expect(loc("[data-ix-body]")).to_contain_text("127.0.0.1")
        loc("#sheet [data-do=edit-nodes]").click()
        loc("#sheet summary:has-text('端口映射与统计网卡')").click()
        field = loc("#sheet [name=egress_ip]")
        expect(field).to_have_value("")
        expect(field).to_have_attribute("placeholder", "留空自动识别")
        field.fill("192.0.2.69")
        submit.click()
        expect(loc("#sheet-title")).to_have_text("变更预览")
        submit.click()
        expect(loc("#sheet[open],body.busy")).to_have_count(0)
        loc("[data-do=inspect-nodes][data-id=edge]").click()
        expect(sheet).to_contain_text("192.0.2.69")
        expect(loc("[data-ix-details]")).to_have_count(0)
        assert not page.request.get(api+"ix-sources?node=edge").json()["items"]
        assert not errors, errors
        page.close()
        print("PASS", engine, width, "domain-only template, DNS details, explicit override")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True)
    parser.add_argument("--shots", type=Path)
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="both")
    args = parser.parse_args()
    with sync_playwright() as p:
        for engine in ("chromium", "webkit") if args.browser == "both" else (args.browser,):
            browser = launch(p, engine)
            try:
                for width in (1280, 360):
                    exercise(args.binary, engine, browser, width, args.shots)
            finally:
                browser.close()
