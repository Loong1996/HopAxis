"""本地双标签回归。运行 python3 -B internal/commerce/testdata/confirmation.py <hopaxis 可执行文件>。

POST /api/v2/portal/action 的 purchase、withdraw、redeem 必须提交 account，
值取自打开弹窗时 /portal/state 的 accounts[0].id。缺少账户返回 400，换号返回 401。
切换账户或会话过期后关闭旧弹窗，重新登录后再操作。

POST /api/v2/commerce/action 的 offer 和启用 listing 必须提交打开编辑器时
/state 中的 revision。缺少版本返回 400，版本冲突返回 409。请刷新后重新核对
模板、允许来源和落地，再确认发布。下架无需提交版本。
"""

import contextlib
import secrets
import socket
import sys
import tempfile
import time
from pathlib import Path

from playwright.sync_api import expect, sync_playwright

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "scripts"))
from test_ui import menu_item, launch, running, spare_port


def exercise(playwright, engine, binary):
    with contextlib.ExitStack() as stack:
        home = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-confirm-")))
        port = spare_port(socket.AF_INET)
        url = f"https://127.0.0.1:{port}"
        password = secrets.token_urlsafe(22)
        stack.enter_context(running(binary, ["controller", "--data", home, "--listen", url[8:]],
                                    HOPAXIS_ADMIN_PASSWORD=password))
        browser = launch(playwright, engine)
        stack.callback(browser.close)
        context = browser.new_context(ignore_https_errors=True, locale="zh-CN", reduced_motion="reduce")
        context.set_default_timeout(8000)
        errors = []
        context.on("weberror", lambda e: errors.append(str(e.error)))
        for _ in range(100):
            try:
                with socket.create_connection(("127.0.0.1", port), timeout=.2):
                    break
            except OSError:
                time.sleep(.05)

        def api(path, payload=None):
            endpoint = url + "/api/v2/" + path
            response = (context.request.get(endpoint) if payload is None
                        else context.request.post(endpoint, data=payload))
            assert response.status == 200, (path, response.status)
            return response.json()

        api("login", {"password": password})
        alice = {"email": "alice@example.test", "password": password}
        bob = {"email": "bob@example.test", "password": password}
        account = api("commerce/accounts", alice)["id"]
        api("commerce/accounts", bob)
        api("commerce/action", {"action": "settings", "settings": {"withdrawal": True}})
        coupon = api("commerce/action", {"action": "issue", "code": {
            "kind": "credit", "amount": 100, "remaining": 1, "expires": int(time.time()) + 600,
        }})["code"]

        def publish_catalog(revision, target):
            catalog = {
                "nodes": [{"id": "edge", "address": "127.0.0.1", "pool": "25001"}],
                "destinations": [{"id": "dest", "name": "落地", "target": target}],
                "templates": [{"id": "tpl", "name": "模板", "driver": "native", "protocol": "tcp",
                               "allow": ["127.0.0.1"], "paths": [{"entry": "edge"}]}],
            }
            plan = api("plans", {"revision": revision, "catalog": catalog})
            api("plans/" + plan["id"] + "/apply", {})
            return api("state")["revision"]

        revision = publish_catalog(0, "127.0.0.1:25002")
        page = context.new_page()
        page.goto(url + "/admin#commerce", wait_until="networkidle")
        submit = page.locator('#sheet [type="submit"]')
        for expected in (409, 200):
            page.click('[data-do="biz-section"][data-id="plans"]')
            page.click('[data-do="biz-offer"]')
            page.fill('#sheet [name="name"]', "本地套餐")
            page.fill('#sheet [name="price"]', "1.00")
            page.check('#sheet [name="public"]')
            submit.click()
            expect(page.locator("#sheet-title")).to_have_text("确认发布")
            if expected == 409:
                newer = publish_catalog(revision, "127.0.0.1:25003")
            with page.expect_response(url + "/api/v2/commerce/action") as reply:
                submit.click()
            assert reply.value.request.post_data_json["revision"] == revision
            assert reply.value.status == expected
            if expected == 409:
                expect(page.locator("#sheet-error")).to_contain_text("目录已更新")
                assert not api("commerce/state")["plans"]
                revision = newer
                page.reload(wait_until="networkidle")
            else:
                expect(page.locator("#commerce")).to_contain_text("本地套餐")

        def cleared():
            expect(page.locator("#portal-login")).to_be_visible()
            expect(page.locator("#sheet")).to_be_empty()
            expect(page.locator("#sheet")).not_to_be_visible()
            expect(page.locator(".biz-account")).to_have_count(0)
            expect(page.locator("body")).not_to_contain_text(alice["email"])

        # 两个真实标签页共用 Cookie，第二页登录后第一页面必须立即作废。
        other = context.new_page()
        other.goto(url + "/portal", wait_until="networkidle")
        other.fill('[name="email"]', bob["email"])
        other.fill('[name="password"]', password)
        api("portal/login", alice)
        page.goto(url + "/portal", wait_until="networkidle")
        page.click('[data-do="redeem"]')
        expect(page.locator("#sheet")).to_contain_text(alice["email"])
        other.click('#portal-login [type="submit"]')
        expect(other.locator(".biz-account")).to_contain_text(bob["email"])
        cleared()
        other.close()

        # 直接换 Cookie 模拟跨页通知尚未送达，验证提交请求本身也能防止串账。
        before = api("commerce/state")
        for action in ("purchase", "withdraw", "redeem"):
            api("portal/login", alice)
            page.reload(wait_until="networkidle")
            if action == "purchase":
                page.locator('[data-do="tab"][data-id="plans"]').first.click()
                page.click('[data-do="buy"]')
            elif action == "withdraw":
                menu_item(page, "rewards", "#portal-nav").click()
                page.click('[data-do="withdraw"]')
                page.fill('#sheet [name="amount"]', "1.00")
            else:
                page.click('[data-do="redeem"]')
                page.fill('#sheet [name="coupon"]', coupon)
                # Complete the read-only review first, then change the cookie
                # to verify that submission rechecks the original account.
                submit.click()
                expect(page.locator("#sheet-title")).to_have_text("确认兑换")
            expect(page.locator("#sheet")).to_contain_text(alice["email"])
            api("portal/login", bob)
            with page.expect_response(url + "/api/v2/portal/action") as reply:
                submit.click()
            payload = reply.value.request.post_data_json
            assert payload["action"] == action and payload["account"] == account
            if action == "purchase":
                assert payload["subscription_version"] == "0"
            assert reply.value.status == 401
            cleared()
        assert api("commerce/state") == before
        page.reload(wait_until="networkidle")
        page.click('[data-do="redeem"]')
        api("portal/logout", {})
        page.evaluate("window.dispatchEvent(new Event('focus'))")
        cleared()
        assert not errors, errors
        print("PASS", engine, "过期目录、跨标签换号、三笔交易拒绝、会话失效清理")


if __name__ == "__main__":
    with sync_playwright() as p:
        for name in ("chromium", "webkit"):
            exercise(p, name, Path(sys.argv[1]).resolve())
