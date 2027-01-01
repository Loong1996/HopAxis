#!/usr/bin/env python3
"""Exercise rule writes on an empty loopback controller. No channel is configured."""
import contextlib
import secrets
import socket
import sys
import tempfile
import time
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect, sync_playwright

from test_ui import launch, running, spare_port


def exercise(engine, pw, binary, width):
    with contextlib.ExitStack() as stack:
        root = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-rules-")))
        password = secrets.token_urlsafe(20)
        port = spare_port(socket.AF_INET)
        address = f"127.0.0.1:{port}"
        origin = "https://" + address
        server = stack.enter_context(running(binary, [
            "controller", "--listen", address, "--data", root,
        ], HOPAXIS_ADMIN_PASSWORD=password))
        browser = launch(pw, engine)
        stack.callback(browser.close)
        page = browser.new_page(ignore_https_errors=True, locale="zh-CN",
                                viewport={"width": width, "height": 840})
        page.set_default_timeout(6000)
        errors = []
        page.on("pageerror", lambda exc: errors.append(str(exc)))
        at = "2026-01-02T12:00:00Z"
        # Independent history fixture for pagination, DOM escaping and deletion.
        entries = [dict(id=i, name="<em>带宽</em>", metric="rx", node="host-a", value=55,
                        threshold=50, fired_at=at, since=at, rule_id="r1",
                        **({"reason": "recovered", "ended_at": at} if i != 13 else {}))
                   for i in range(13, 0, -1)]

        def local(route):
            req = route.request
            url = urlsplit(req.url)
            if not req.url.startswith(origin + "/") or url.path == "/api/v2/notifications/test":
                errors.append("unexpected destination or test delivery")
                return route.abort()
            if url.path == "/api/v2/notifications/history":
                params = parse_qs(url.query)
                start = (int(params["page"][0]) - 1) * int(params["size"][0])
                state = params.get("status", [""])[0]
                rows = [x for x in entries if not state or (state == "open") == ("reason" not in x)]
                return route.fulfill(json={"page": int(params["page"][0]), "items": rows[start:start+12],
                                           "total": len(rows), "open": 1})
            if url.path == "/api/v2/notifications/history/delete":
                entries[:] = [x for x in entries if x["id"] != req.post_data_json["id"]]
                return route.fulfill(json={"ok": True})
            return route.continue_()

        page.context.route("**/*", local)
        for _ in range(120):
            assert server.poll() is None
            try:
                with socket.create_connection(("127.0.0.1", port), timeout=.2):
                    break
            except OSError:
                time.sleep(.05)
        page.goto(origin + "/admin#notifications", wait_until="networkidle")
        loc = page.locator
        loc("#password").fill(password)
        loc("#login [type=submit]").click()
        box = loc("#notification-center")
        expect(box).to_contain_text("通知已关闭")
        # Only a catalog entry is needed. No token is created and no Node is started.
        page.evaluate("""async () => {
            const {request} = await import('/assets/state.js')
            const plan=await request('/plans',{revision:0,catalog:{
              nodes:[{id:'host-a',name:'本机测试',address:'127.0.0.1'}]}})
            await request('/plans/'+plan.id+'/apply',{})
        }""")
        page.reload(wait_until="networkidle")

        def action(name, ident=None):
            extra = f'[data-id="{ident}"]' if ident is not None else ''
            loc(f'[data-do="{name}"]' + extra).click()

        def field(name):
            return loc(f'#sheet [name="{name}"]')

        def fit():
            assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")
            assert page.evaluate("""!document.querySelector('#sheet[open]') ||
                document.querySelector('.sheet-body').scrollWidth <=
                document.querySelector('.sheet-body').clientWidth + 2""")

        submit = loc("#sheet [type=submit]")
        action("notice-panel", "rules")
        expect(box).to_contain_text("暂无告警规则")
        action("nr-new")
        field("name").fill("带宽 <b>预警</b>")
        error = loc("#sheet-error")
        expect(loc("#nr-range")).to_contain_text("100%")
        for invalid in ("0", "-1", "100.01", ""):
            field("threshold").fill(invalid)
            submit.click()
            expect(error).to_contain_text("CPU 使用率")
            expect(error).to_contain_text("100%")
            expect(field("threshold")).to_have_attribute("aria-invalid", "true")
        # Switching metric must clear stale validation, including a hidden,
        # disabled threshold left over from a numeric metric.
        field("metric").select_option("offline")
        expect(field("threshold")).to_be_hidden()
        expect(field("threshold")).to_be_disabled()
        expect(error).to_be_hidden()
        field("metric").select_option("rx")
        expect(loc("#nr-range")).to_contain_text("10000000 Mbit/s")
        field("threshold").fill("10000000.1")
        submit.click()
        expect(error).to_contain_text("下行带宽")
        expect(error).to_contain_text("10000000 Mbit/s")
        fit()
        page.evaluate("async () => (await import('/assets/i18n.js')).setLanguage('en')")
        expect(field("metric").locator("option:checked")).to_have_text("Inbound bandwidth")
        field("threshold").fill("0")
        submit.click()
        expect(error).to_contain_text("Inbound bandwidth")
        expect(error).to_contain_text("Threshold must be above 0")
        field("threshold").fill("50")
        expect(error).to_be_hidden()
        field("duration").fill("4.5")
        submit.click()
        expect(error).to_contain_text("Duration (s)")
        expect(error).to_contain_text("whole number")
        fit()
        field("duration").fill("45")
        page.evaluate("async () => (await import('/assets/i18n.js')).setLanguage('zh-CN')")
        expect(field("metric").locator("option:checked")).to_have_text("下行带宽")
        field("recovery").fill("86401")
        submit.click()
        expect(error).to_contain_text("恢复窗口")
        expect(error).to_contain_text("86400")
        field("recovery").fill("90")
        field("scope").select_option("include")
        submit.click()
        expect(loc("#sheet-error")).to_contain_text("至少选择")
        field("nodes").check()
        fit()
        submit.click()
        expect(box).to_contain_text("带宽 <b>预警</b>")
        expect(box.locator("b")).to_have_count(0)
        expect(box).to_contain_text("50 Mbit/s")
        expect(box).to_contain_text("本机测试")
        fit()
        action("nr-edit")
        expect(field("nodes")).to_be_checked()
        expect(field("duration")).to_have_value("45")
        expect(field("recovery")).to_have_value("90")
        field("notify_recovery").uncheck()
        submit.click()
        expect(box).to_contain_text("解除时不推送")
        action("nr-silence")
        submit.click()
        expect(box).to_contain_text("沉默至")
        action("nr-resume")
        submit.click()
        expect(box).to_contain_text("已启用")
        action("nr-toggle")
        submit.click()
        expect(box).to_contain_text("已停用")
        action("nr-history")
        expect(box).to_contain_text("第 1 / 2 页")
        expect(box.locator("em")).to_have_count(0)
        expect(box.locator("[data-do=nr-delete-event]")).to_have_count(11)
        action("nr-filter", "open")
        expect(box.locator("article")).to_have_count(1)
        expect(box.locator("[data-do=nr-delete-event]")).to_have_count(0)
        action("nr-filter", "")
        action("nr-history-page", "2")
        expect(box).to_contain_text("第 2 / 2 页")
        fit()
        action("nr-delete-event")
        submit.click()
        expect(box).to_contain_text("共 12 条")
        assert len(entries) == 12
        action("notice-panel", "rules")
        action("nr-delete")
        expect(loc("#sheet")).to_contain_text("保留告警历史")
        submit.click()
        expect(box).to_contain_text("暂无告警规则")
        action("notice-panel", "delivery")
        expect(box).to_contain_text("通知已关闭")
        assert not errors, errors
        print(engine, width, "PASS bilingual field errors, rule CRUD, silence, history, pagination, escaping and layout")


if __name__ == "__main__":
    with sync_playwright() as playwright:
        for name, size in (("chromium", 1280), ("webkit", 390)):
            exercise(name, playwright, str(Path(sys.argv[1]).resolve()), size)
