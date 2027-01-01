#!/usr/bin/env python3
"""Exercise the plugin store against a disposable loopback controller."""
import argparse
import hashlib
from pathlib import Path
import secrets
import socket
import tempfile
import time

from playwright.sync_api import expect, sync_playwright
from test_ui import launch, running, spare_port


SAMPLES = Path(__file__).resolve().parents[1] / "plugins"


def exercise(page, origin, password):
    loc = page.locator
    sheet = loc("#sheet")
    errors = []
    page.set_default_timeout(7000)
    page.on("pageerror", lambda exc: errors.append(str(exc)))

    def local_only(route):
        req = route.request
        if req.url.startswith(origin + "/") and (req.method == "GET" or (
            req.method == "POST" and req.url.removeprefix(origin) in {
                "/api/v2/login", "/api/v2/plugins/sources", "/api/v2/plugins/manage",
                "/api/v2/plugins/runtime", "/api/v2/plugins/settings", "/api/v2/plugins/resources",
            }
        )):
            route.continue_()
        else:
            errors.append((req.method, req.url))
            route.abort()

    def click(action, scope=page):
        scope.locator(f'[data-do="{action}"]').click()

    def submit(stay=False):
        loc('#sheet button[type="submit"]').click()
        if not stay:
            expect(sheet).not_to_be_visible()

    def fill(field, value):
        loc(f'#sheet [name="{field}"]').fill(value)

    def upload(name):
        path = SAMPLES / (name + ".json")
        click("plugin-import")
        fill("source", "example")
        loc("#sheet [name=file]").set_input_files(path)
        fill("sha256", hashlib.sha256(path.read_bytes()).hexdigest())
        submit()

    def layout():
        overflow = page.evaluate("""Array.from(document.querySelectorAll(
            'html,main,#plugin-center,dialog[open],dialog[open] .sheet-body'))
            .filter(x=>x.scrollWidth>x.clientWidth+1)
            .map(x=>x.tagName+' '+x.className+' '+x.scrollWidth+'/'+x.clientWidth)""")
        assert not overflow, overflow

    def change(op, plugin="handover", purge=False):
        loc(f'[data-id="{plugin}/{op}"]').click()
        layout()
        if purge:
            loc("#sheet [name=purge]").check()
        submit()

    page.route("**/*", local_only)
    page.goto(origin + "/admin#plugins")
    loc("#password").fill(password)
    loc('#login [type="submit"]').click()
    expect(loc("#plugin-list")).to_contain_text("BBR")
    upload("handover")
    loc('[data-id="handover/install"]').click()
    loc(".plugin-guide summary").click()
    expect(sheet).to_contain_text("交班前核对")
    submit()
    click("plugin-settings")
    fill("setting-team", "测试夜组")
    loc("[name=setting-shift]").select_option("晚班")
    fill("setting-minutes", "42")
    loc("[name=setting-reviewed]").check()
    submit()
    click("plugin-page", loc(".plugin-extensions"))
    for expected in ("测试夜组", "晚班", "42", "开启"):
        expect(sheet).to_contain_text(expected)

    page.set_viewport_size({"width": 320, "height": 680})
    layout()
    loc('#sheet [data-id="handover/log"]').click()
    expect(sheet).to_contain_text("交班前核对")
    layout()
    click("plugin-records", sheet)
    click("plugin-edit-record", loc("#sheet .plugin-collection > .between"))
    fill("key", "overnight")
    fill("value", "交班 A")
    submit(stay=True)
    expect(sheet).to_contain_text("交班 A")
    layout()
    click("plugin-edit-record", loc("#sheet .record").filter(has_text="overnight"))
    fill("value", "交班 B")
    submit(stay=True)
    expect(sheet).to_contain_text("交班 B")
    click("plugin-delete-record", loc("#sheet .record").filter(has_text="交班前核对"))
    submit(stay=True)
    expect(sheet).not_to_contain_text("交班前核对")
    click("close", sheet)
    layout()
    loc("[data-do=plugin-tab][data-id=jobs]").click()
    click("plugin-page", loc(".plugin-extensions"))
    expect(sheet).to_contain_text("交班 B")
    click("close", sheet)
    loc("[data-do=plugin-tab][data-id=store]").click()
    upload("handover-v2")
    expect(loc("#plugin-list")).to_contain_text("请先安装并启用")
    upload("node-info")
    change("install", "node-info")
    change("upgrade")
    page.reload()
    click("plugin-settings")
    expect(loc("[name=setting-team]")).to_have_value("测试夜组")
    expect(loc("[name=setting-contact]")).to_have_value("值班主管")
    layout()
    click("close", sheet)
    change("uninstall")
    expect(loc("#plugin-list")).to_contain_text("已保留")
    change("install")
    click("plugin-records")
    expect(sheet).to_contain_text("交班 B")
    click("close", sheet)
    change("uninstall", purge=True)
    expect(loc("#plugin-list")).not_to_contain_text("已保留")
    layout()
    change("remove")
    expect(loc("#plugin-list")).not_to_contain_text("交接簿")
    loc("[data-do=plugin-tab][data-id=events]").click()
    expect(loc("#plugin-center")).to_contain_text("更新记录")
    expect(loc("#plugin-center")).not_to_contain_text("交班 B")
    assert not errors, errors


def run(binary, engine):
    port = spare_port(socket.AF_INET)
    password = secrets.token_urlsafe(24)
    address = f"127.0.0.1:{port}"
    with tempfile.TemporaryDirectory(prefix="hopaxis-plugins-") as root, running(
        binary, ["controller", "--data", root, "--listen", address],
        HOPAXIS_ADMIN_PASSWORD=password,
    ) as ctl, sync_playwright() as pw:
        browser = launch(pw, engine)
        try:
            page = browser.new_page(ignore_https_errors=True, locale="zh-CN", service_workers="block",
                                    viewport={"width": 1280, "height": 850})
            for _ in range(120):
                assert ctl.poll() is None, "controller exited before listening"
                try:
                    with socket.create_connection(("127.0.0.1", port), timeout=.2):
                        break
                except OSError:
                    time.sleep(.05)
            else:
                raise AssertionError("controller not listening")
            exercise(page, "https://" + address, password)
            print(f"PASS {engine} plugin runtime on desktop and 320px")
        finally:
            browser.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--browser", choices=["chromium", "webkit"], default="webkit")
    args = parser.parse_args()
    run(args.binary.resolve(strict=True), args.browser)
