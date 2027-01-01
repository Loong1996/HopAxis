"""Local tickets, staff-only notes, file transfer and feedback. Pass a HopAxis binary."""
import base64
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


def exercise(pw, engine, binary):
    with contextlib.ExitStack() as stack:
        folder = stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-ticket-"))
        port = spare_port(socket.AF_INET)
        url = f"https://127.0.0.1:{port}"
        password = secrets.token_urlsafe(22)
        stack.enter_context(running(binary, ["controller", "--data", folder, "--listen", url[8:]],
                                    HOPAXIS_ADMIN_PASSWORD=password))
        browser = launch(pw, engine)
        stack.callback(browser.close)
        errors = []

        def page(width):
            p = browser.new_page(base_url=url, ignore_https_errors=True, reduced_motion="reduce",
                                 viewport={"width": width, "height": 820})
            p.route("**/*", lambda r: r.continue_() if r.request.url.startswith(url + "/") else r.abort())
            p.on("pageerror", lambda e: errors.append(str(e)))
            p.set_default_timeout(5500)
            return p

        admin, user = page(1280), page(350)
        for _ in range(120):
            try:
                with socket.create_connection(("127.0.0.1", port), timeout=.2):
                    break
            except OSError:
                time.sleep(.04)

        def post(p, path, obj):
            r = p.request.post("/api/v2/" + path, data=obj)
            assert r.ok, (path, r.status)

        def click(p, name, value=None):
            if name == "tab":
                return menu_item(p, value, "#portal-nav").click()
            selector = f'[data-do="{name}"]'
            if value is not None:
                selector += f'[data-id="{value}"]'
            p.locator(selector).first.click()

        def submit(p):
            p.click("#sheet [type=submit]")
            expect(p.locator("#sheet")).to_be_hidden()

        def desk(p):
            p.reload(wait_until="networkidle")
            click(p, "biz-section" if p is admin else "tab", "tickets")
            expect(p.locator(".ticket-results")).to_be_visible()

        post(admin, "login", {"password": password})
        account = {"email": "buyer@example.test", "password": password}
        post(admin, "commerce/accounts", account)
        post(admin, "commerce/action", {"action": "settings", "settings": {"tickets": True}})
        post(user, "portal/login", account)
        admin.goto("/admin#commerce", wait_until="networkidle")
        click(admin, "biz-section", "tickets")
        click(admin, "ticket-policy")
        submit(admin)
        expect(admin.locator("[data-do=ticket-policy]")).to_have_text("关闭附件")
        click(admin, "ticket-limits")
        admin.check("#sheet [name=notes]")
        admin.fill("#sheet [name=count]", "12")
        admin.fill("#sheet [name=ticket_mib]", "20")
        admin.fill("#sheet [name=account_mib]", "28")
        submit(admin)
        click(admin, "ticket-library")
        click(admin, "ticket-add-snippet")
        custom = "处理完成 <b>仅文本</b>"
        admin.locator("#sheet [name=snippet]").last.fill(custom)
        admin.locator("#sheet [name=snippet]").first.fill("")
        submit(admin)
        user.goto("/portal", wait_until="networkidle")
        click(user, "tab", "tickets")
        click(user, "biz-new-ticket")
        user.fill("#sheet [name=subject]", "Test <b>literal</b>")
        user.fill("#sheet [name=text]", "Connection issue")
        user.select_option("#sheet [name=category]", "service")
        user.select_option("#sheet [name=priority]", "high")
        expect(user.locator("#sheet")).to_contain_text("12 个、共 20 MiB")
        content = b"Only a local test"
        image = base64.b64decode("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
        user.set_input_files("#sheet [name=file]", [
            {"name": "sample.txt", "mimeType": "text/plain", "buffer": content},
            {"name": "sample.png", "mimeType": "image/png", "buffer": image},
        ])
        submit(user)
        expect(user.locator(".ticket-results")).to_contain_text("Test <b>literal</b>")
        desk(admin)
        admin.fill("#ticket-desk [name=q]", "missing-001")
        click(admin, "ticket-search")
        expect(admin.locator(".ticket-results")).to_contain_text("暂无匹配")
        admin.fill("#ticket-desk [name=q]", "BUYER@EXAMPLE")
        admin.select_option("#ticket-desk [name=state]", "unread")
        click(admin, "biz-ticket")
        with admin.expect_download() as saved:
            click(admin, "ticket-download")
        assert saved.value.path().read_bytes() == content
        expect(admin.locator("#sheet [data-do=ticket-download]")).to_have_count(2)
        expect(admin.locator(".biz-thread img, .biz-thread embed, .biz-thread iframe")).to_have_count(0)
        with admin.expect_download() as saved:
            admin.locator("#sheet [data-do=ticket-download]").last.click()
        assert saved.value.suggested_filename == "sample.png"
        assert saved.value.path().read_bytes() == image
        click(admin, "ticket-assign")
        admin.select_option("#sheet [name=assignee]", "admin")
        submit(admin)
        expect(admin.locator(".ticket-results")).to_contain_text(" · admin")
        click(admin, "biz-ticket")
        click(admin, "ticket-start")
        submit(admin)
        expect(admin.locator(".ticket-results")).to_contain_text("处理中")
        click(admin, "biz-ticket")
        admin.fill("#sheet [name=text]", "管理员公开草稿")
        click(admin, "ticket-note")
        admin.fill("#sheet [name=note]", "internal-only")
        webp = base64.b64decode("UklGRiIAAABXRUJQVlA4TBUAAAAvAYAAAAdQ7jYpBBAABU3/Y0RE/wMA")
        private_file = {"name": "private.webp", "mimeType": "image/webp", "buffer": webp}
        admin.set_input_files("#sheet [name=file]", private_file)
        click(admin, "ticket-clear-note")
        assert not admin.eval_on_selector("#sheet [name=file]", "el=>el.files.length")
        admin.set_input_files("#sheet [name=file]", private_file)

        def lose_response(route):
            # Commit the real request, then drop just the reply on the loopback connection.
            response = route.fetch()
            assert response.ok, response.status
            response.dispose()
            route.abort()

        admin.route(url + "/api/v2/commerce/tickets", lose_response, times=1)
        admin.click("#sheet [type=submit]")
        expect(admin.locator("#sheet-error")).to_be_visible()
        submit(admin)
        click(admin, "biz-ticket")
        expect(admin.locator("#sheet [name=text]")).to_have_value("管理员公开草稿")
        expect(admin.locator(".ticket-note")).to_have_count(1)
        expect(admin.locator(".ticket-note")).to_contain_text("internal-only")
        with admin.expect_download() as saved:
            admin.locator(".ticket-note [data-do=ticket-download]").click()
        assert saved.value.suggested_filename == "private.webp"
        assert saved.value.path().read_bytes() == webp
        admin.click("#sheet summary")
        expect(admin.locator("#sheet [data-do=ticket-snippet]")).to_have_count(3)
        admin.fill("#sheet [name=text]", "已有草稿")
        admin.fill("#sheet [name=snippetSearch]", "仅文本")
        expect(admin.locator("#sheet [data-do=ticket-snippet]")).to_have_count(1)
        admin.press("#sheet [name=snippetSearch]", "Enter")
        admin.locator("#sheet [data-do=ticket-snippet]").last.click()
        expect(admin.locator("#sheet [name=text]")).to_have_value("已有草稿\n" + custom)
        click(admin, "back")
        click(admin, "ticket-quick")
        expect(admin.locator("#sheet [name=text]")).to_have_value("已有草稿\n" + custom)
        admin.fill("#sheet [name=text]", custom)
        admin.set_input_files("#sheet [name=file]", {"name": "notes.log", "mimeType": "text/plain", "buffer": content})
        submit(admin)
        desk(user)
        click(user, "biz-ticket")
        expect(user.locator("#sheet")).not_to_contain_text("internal-only")
        expect(user.locator("#sheet")).not_to_contain_text("private.webp")
        expect(user.locator(".biz-thread p")).to_have_count(2)
        expect(user.locator(".biz-thread p").last).to_have_text(custom)
        expect(user.locator("#sheet [data-do=ticket-download]")).to_have_count(3)
        assert user.evaluate("document.documentElement.scrollWidth <= innerWidth")
        click(user, "ticket-close")
        submit(user)
        click(user, "biz-ticket")
        user.select_option("#sheet [name=rating]", "5")
        user.fill("#sheet [name=comment]", "问题已解决 <b>感谢</b>")
        submit(user)
        desk(admin)
        expect(admin.locator(".ticket-results")).to_contain_text("5 / 5")
        click(admin, "biz-ticket")
        expect(admin.locator("#sheet")).to_contain_text("问题已解决 <b>感谢</b>")
        click(admin, "ticket-reopen")
        submit(admin)
        desk(user)
        click(user, "biz-new-ticket")
        user.fill("#sheet [name=subject]", "第二张")
        user.fill("#sheet [name=text]", "批量关闭测试")
        submit(user)
        desk(admin)
        expect(admin.locator("#ticket-desk [name=selected]")).to_have_count(2)
        for checkbox in admin.locator("#ticket-desk [name=selected]").all():
            checkbox.check()
        click(admin, "ticket-bulk-resolve")
        submit(admin)
        expect(admin.locator(".ticket-results .status").filter(has_text="已解决")).to_have_count(2)
        for checkbox in admin.locator("#ticket-desk [name=selected]").all():
            checkbox.check()
        click(admin, "ticket-bulk")
        submit(admin)
        expect(admin.locator(".ticket-results .status").filter(has_text="已关闭")).to_have_count(2)
        owner = user.request.get("/api/v2/portal/state").json()["accounts"][0]["id"]
        for i in range(4):
            post(user, "portal/action", {"action": "create", "account": owner, "subject": f"旧接口工单{i}", "text": "分页"})
        desk(user)
        user.select_option("#ticket-desk [name=limit]", "5")
        expect(user.locator(".ticket-results .biz-row")).to_have_count(5)
        click(user, "ticket-page", "2")
        expect(user.locator(".ticket-results .biz-row")).to_have_count(1)
        click(user, "ticket-page", "1")
        expect(user.locator(".ticket-results .biz-row")).to_have_count(5)
        assert user.evaluate("document.documentElement.scrollWidth <= innerWidth")

        def fit():
            assert user.evaluate("""() => document.documentElement.scrollWidth <= innerWidth &&
              [...document.querySelectorAll('.sheet-head,.sheet-body,.sheet-foot,.ticket-results,.biz-thread,.ticket-filters')]
                .every(el => el.scrollWidth <= el.clientWidth+1 && el.getBoundingClientRect().right <= innerWidth+1)""")

        def list_tickets():
            r = user.request.get("/api/v2/portal/tickets?account=" + owner)
            assert r.ok
            return r.json()["items"]

        user.set_viewport_size({"width": 320, "height": 560})
        api = url + "/api/v2/portal/tickets"
        editor = user.locator("#sheet [name=text]")
        results = user.locator(".ticket-results")
        user.route(api + "?*", lambda r: r.abort(), times=1)
        click(user, "ticket-page", "2")
        expect(results.locator("[role=alert]")).to_be_visible()
        click(user, "ticket-retry")
        expect(results).to_contain_text("第 2 页")
        click(user, "biz-new-ticket")
        subject = "X" * 96
        body = "unpublished <b>literal</b>\n" + "a" * 600
        user.fill("#sheet [name=subject]", subject)
        editor.fill(body)
        user.select_option("#sheet [name=category]", "billing")
        user.select_option("#sheet [name=priority]", "high")
        sample = {"name": "x" * 88 + ".log", "mimeType": "text/plain", "buffer": content}
        user.set_input_files("#sheet [name=file]", sample)
        click(user, "back")
        click(user, "tab", "subs")
        click(user, "tab", "tickets")
        expect(results).to_contain_text("第 2 页")
        expect(user.locator("[data-draft='']")).to_contain_text("未发送")
        user.route(url + "/api/v2/portal/state", lambda r: r.abort(), times=1)
        click(user, "refresh")
        click(user, "retry")
        expect(results).to_contain_text("第 2 页")
        expect(user.locator("[data-draft='']")).to_contain_text("未发送")
        click(user, "biz-new-ticket")
        expect(editor).to_have_value(body)
        expect(user.locator("#sheet [name=subject]")).to_have_value(subject)
        expect(user.locator("#sheet [name=category]")).to_have_value("billing")
        expect(user.locator("#sheet [name=priority]")).to_have_value("high")
        expect(user.locator("#sheet [data-files]")).to_contain_text("重新选择")
        assert user.evaluate("""() => ![sessionStorage,localStorage].some(s=>JSON.stringify(s).includes('unpublished'))""")
        user.click("#sheet [type=submit]")
        expect(user.locator("#sheet-error")).to_contain_text("重新选择")
        user.set_input_files("#sheet [name=file]", [sample, dict(sample, name="copy.log")])
        fit()
        user.click("#sheet [type=submit]")
        expect(user.locator("#sheet-error")).to_contain_text("重复")
        assert len(list_tickets()) == 6
        click(user, "ticket-remove-file", "1")
        user.route(api, lose_response, times=1)
        user.click("#sheet [type=submit]")
        expect(user.locator("[data-retry]")).to_contain_text("结果未知")
        expect(editor).to_have_value(body)
        submit(user)
        items = list_tickets()
        assert len(items) == 7
        created, = [t["id"] for t in items if t["subject"] == subject]
        expect(results).to_contain_text("第 2 页")
        expect(results.locator(f"[data-do=biz-ticket][data-id='{created}']")).to_be_focused()
        expect(user.locator("[data-draft='']")).to_be_empty()
        user.route(api, lambda r: r.abort(), times=1)
        click(user, "biz-ticket", created)
        click(user, "ticket-retry")
        expect(user.locator(".biz-thread p")).to_have_text(body)
        expect(user.locator("#sheet [data-do=ticket-download]")).to_have_count(1)
        expect(user.locator("#sheet-title")).to_be_focused()
        fit()
        click(user, "ticket-write")
        expect(editor).to_be_focused()
        editor.fill("unsent reply")
        click(user, "back")
        click(user, "ticket-quick", created)
        expect(editor).to_have_value("unsent reply")
        user.route(api, lose_response, times=1)
        user.click("#sheet [type=submit]")
        expect(user.locator("[data-retry]")).to_contain_text("结果未知")
        click(user, "back")
        click(user, "ticket-quick", created)
        submit(user)
        click(user, "biz-ticket", created)
        expect(user.locator(".biz-thread p")).to_have_count(2)
        expect(editor).to_have_value("")
        click(user, "ticket-last")
        expect(user.locator(".biz-thread article").last).to_be_focused()
        click(user, "ticket-first")
        expect(user.locator(".biz-thread article").first).to_be_focused()
        fit()
        click(user, "back")
        click(user, "ticket-reset")
        expect(results).to_contain_text("第 1 页")
        click(user, "biz-new-ticket")
        expect(editor).to_have_value("")
        click(user, "back")
        click(user, "biz-new-ticket")
        user.fill("#sheet [name=subject]", "basic retry")
        editor.fill("No blind replay")
        user.route(url + "/api/v2/portal/action", lose_response, times=1)
        user.click("#sheet [type=submit]")
        expect(user.locator("[data-retry]")).to_contain_text("核对列表")
        click(user, "ticket-check")
        expect(results).to_contain_text("basic retry")
        assert len(list_tickets()) == 8
        click(user, "biz-new-ticket")
        click(user, "ticket-discard")
        submit(user)
        expect(user.locator("[data-draft='']")).to_be_empty()

        # A late write failure must not surface in the next login's DOM.
        other = {"email": "new-owner@example.test", "password": password}
        post(admin, "commerce/accounts", other)
        click(user, "biz-new-ticket")
        user.fill("#sheet [name=subject]", "private draft")
        user.select_option("#sheet [name=category]", "account")
        editor.fill("private account data")
        pending = []
        user.route(api, lambda route: pending.append(route), times=1)
        with user.expect_request(api):
            user.click("#sheet [type=submit]")
        post(user, "portal/login", other)
        user.evaluate("new BroadcastChannel('hopaxis-portal').postMessage(null)")
        expect(user.locator("#portal-login")).to_be_visible()
        pending.pop().fulfill(status=401, json={"error": "stale failure"})
        expect(user.locator("body")).not_to_have_class("busy")
        expect(user.locator("#sheet")).to_be_empty()
        expect(user.locator("body")).not_to_contain_text("stale failure")
        user.fill("#portal-login [name=email]", other["email"])
        user.fill("#portal-login [name=password]", password)
        user.click("#portal-login [type=submit]")
        click(user, "tab", "tickets")
        expect(results).to_contain_text("暂无匹配")
        expect(user.locator("#ticket-desk [name=q]")).to_have_value("")
        click(user, "biz-new-ticket")
        expect(editor).to_have_value("")
        expect(user.locator("#sheet [name=subject]")).to_have_value("")
        click(user, "back")
        current = user.request.get("/api/v2/portal/state").json()["accounts"][0]["id"]
        user.route(api + "?*", lambda r: r.fulfill(json={"account": current, "items": items}), times=1)
        click(user, "ticket-search")
        expect(user.locator("#portal-login")).to_be_visible()
        expect(user.locator("body")).not_to_contain_text(subject)
        desk(admin)
        admin.select_option("#ticket-desk [name=state]", "closed")
        expect(admin.locator(".ticket-results .biz-row")).to_have_count(2)
        admin.fill("#ticket-desk [name=before]", "2000-01-01")
        click(admin, "ticket-search")
        expect(admin.locator(".ticket-results")).to_contain_text("暂无匹配")
        admin.fill("#ticket-desk [name=before]", "")
        click(admin, "ticket-search")
        expect(admin.locator(".ticket-results .biz-row")).to_have_count(2)
        for checkbox in admin.locator("#ticket-desk [name=selected]").all():
            checkbox.check()
        click(admin, "ticket-bulk-delete")
        expect(admin.locator("#sheet")).to_contain_text("第二张")
        admin.fill("#sheet [name=confirm]", "测试")
        admin.click("#sheet [type=submit]")
        expect(admin.locator("#sheet-error")).to_contain_text("永久删除")
        admin.fill("#sheet [name=confirm]", "永久删除")
        submit(admin)
        expect(admin.locator(".ticket-results")).to_contain_text("暂无匹配")
        assert admin.request.get("/api/v2/commerce/tickets").json()["site_bytes"] == len(content)
        click(admin, "ticket-reset")
        click(admin, "biz-ticket", created)
        click(admin, "ticket-close")
        submit(admin)
        click(admin, "biz-ticket", created)
        click(admin, "ticket-delete")
        admin.fill("#sheet [name=confirm]", "永久删除")
        submit(admin)
        expect(admin.locator(f"[data-do=biz-ticket][data-id='{created}']")).to_have_count(0)
        assert admin.request.get("/api/v2/commerce/tickets").json()["site_bytes"] == 0
        assert not errors, errors
        print("PASS", engine, "tickets, drafts, quota settings, private WebP, retries, pagination, snippets, mobile reading, account switch, ratings, bulk resolve/close and approved deletion")


if __name__ == "__main__":
    with sync_playwright() as pw:
        for name in ("chromium", "webkit"):
            exercise(pw, name, Path(sys.argv[1]).resolve())
