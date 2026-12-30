"""在临时 HTTPS 控制器验证用户门户。用法见 docs/portal.md。"""
import argparse
import contextlib
from pathlib import Path
import secrets
import socket
import sys
import tempfile
import time

from playwright.sync_api import expect, sync_playwright

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "scripts"))
from test_commerce_extended import HOST, api, echo, install_node, wait_for
from test_ui import menu_item, launch, running, spare_port


def exercise(pw, engine, binary, screenshots):
    with contextlib.ExitStack() as stack:
        home = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="portal-home-")))
        port = spare_port(socket.AF_INET)
        url = f"https://{HOST}:{port}"
        password = secrets.token_urlsafe(22)
        proc = stack.enter_context(running(binary, [
            "controller", "--data", home / "ctl", "--listen", f"{HOST}:{port}",
        ], HOPAXIS_ADMIN_PASSWORD=password))

        def ready():
            assert proc.poll() is None
            with socket.socket() as sock:
                return sock.connect_ex((HOST, port)) == 0

        wait_for("HTTPS 控制器未就绪", ready)
        browser = launch(pw, engine)
        stack.callback(browser.close)
        errors = []

        def local(route):
            if not route.request.url.startswith(url + "/"):
                errors.append("外部请求")
                return route.abort()
            return route.continue_()

        def new_page():
            ctx = browser.new_context(base_url=url, ignore_https_errors=True, service_workers="block",
                                      locale="zh-CN", reduced_motion="reduce", viewport={"width": 375, "height": 812})
            ctx.route("**/*", local)
            ctx.set_default_timeout(8000)
            ctx.on("weberror", lambda event: errors.append(str(event.error)))
            return ctx.new_page()

        admin, page = new_page(), new_page()
        api(admin, "login", {"password": password})
        target = install_node(stack, admin, home, binary, url)
        alice = {"email": "a" * 52 + "@example.test", "password": password}
        bob = {"email": "other@example.test", "password": password}
        owner = api(admin, "commerce/accounts", alice)["id"]
        other = api(admin, "commerce/accounts", bob)["id"]

        def action(name, **params):
            return api(admin, "commerce/action", {"action": name, **params})

        def credit(amount, note):
            action("adjust", account=owner, amount=amount, text=note, key=secrets.token_hex(12))

        credit(3000, "首笔测试")
        for i in range(50):
            credit(1, f"流水{i:02d}")
        plan = action("offer", revision=api(admin, "state")["revision"], plan={
            "name": "华南 <b>示例</b>", "price": 800, "days": 2, "template": "entry", "destination": "local",
        })["id"]
        action("grant", account=owner, id=plan, enabled=True)
        # No operating-system clipboard reads or writes, including on failure.
        page.add_init_script("""Object.defineProperty(navigator,'clipboard',{value:{writeText:async text=>{
          if(window.denyCopy) throw new Error('blocked')
          window.copied=text
        }}})""")
        page.goto("/portal", wait_until="networkidle")
        loc = page.locator
        click = page.click

        def tab(name):
            menu_item(page, name, "#portal-nav").click()

        def fit():
            assert page.evaluate("""() => document.documentElement.scrollWidth<=innerWidth &&
              [...document.querySelectorAll('#portal-nav .tabs,#portal-nav button,.portal-filters,.biz-entries,.sheet-body')]
              .filter(el=>el.clientWidth).every(el=>el.scrollWidth<=el.clientWidth+1)"""), (engine, page.viewport_size)

        def shot(name):
            if screenshots and engine == "chromium":
                screenshots.mkdir(exist_ok=True, parents=True)
                page.wait_for_selector("#toast.visible", state="detached")
                page.screenshot(path=screenshots / f"{name}.png", full_page=True, caret="initial")

        for name, value in alice.items():
            page.fill(f"#portal-login [name={name}]", value)
        click("#portal-login [type=submit]")
        expect(loc(".portal-guide li")).to_have_count(3)
        expect(loc(".biz-account")).to_contain_text(alice["email"])
        fit()
        shot("guide")
        click("[data-do=browse]")
        expect(loc("#portal-content h1")).to_be_focused()
        expect(loc("#portal-plans .biz-row strong")).to_have_text("华南 <b>示例</b>")
        expect(loc("#portal-plans b")).to_have_count(0)
        page.select_option("#portal-plans [name=filter]", "private")
        page.fill("#portal-plans [name=q]", "无匹配")
        expect(loc("#portal-plans .biz-empty")).to_be_visible()
        click("#portal-plans [data-do=portal-clear]")
        click("[data-do=buy]")
        expect(loc("#sheet")).to_contain_text("30.50")
        fit()

        def pay(version, balance):
            with page.expect_request("**/api/v2/portal/action") as request:
                click("#sheet [type=submit]")
            payload = request.value.post_data_json
            assert (payload["account"], payload["id"], payload["subscription_version"]) == (owner, plan, version)
            expect(loc("[data-records=orders] .biz-row").first).to_contain_text("已完成", timeout=30000)
            expect(loc("#portal-balance")).to_have_text(balance)
            return api(page, "portal/state")

        state = pay("0", "¥22.50")
        order_id = state["orders"][0]["id"]
        orders = loc("[data-records=orders]")
        orders.locator("[name=q]").fill(order_id[-15:])
        orders.locator("select").select_option("failed")
        expect(orders.locator(".biz-empty")).to_be_visible()
        orders.locator("select").select_option("completed")
        expect(orders.locator(".biz-row")).to_contain_text(order_id)
        click("[data-do=portal-ledger]")
        ledger = loc("[data-records=ledger]")
        expect(ledger).to_be_focused()
        ledger.locator("[data-do=portal-page]").click()
        expect(ledger.locator(".biz-row")).to_have_count(20)
        ledger.locator("[name=q]").fill("首笔")
        ledger.locator("select").select_option("in")
        expect(ledger.locator(".biz-row")).to_contain_text("首笔测试")
        ledger.locator("[data-do=biz-history]").click()
        archive = loc("#commerce-archive")
        archive.locator("[name=q]").fill("首笔")
        expect(archive.locator(".biz-empty")).to_be_visible()
        archive.locator("[data-do=biz-history-page][data-id=next]").first.click()
        expect(archive.locator("[name=q]")).to_have_value("首笔")
        expect(archive.locator(".biz-row")).to_contain_text("首笔测试")
        fit()
        click("#sheet [data-do=close]")
        tab("subs")
        first = state["subscriptions"][0]
        endpoint, = first["endpoints"]
        echo(endpoint, 64)
        expect(loc(".portal-summary")).to_contain_text("7 天内到期")
        expect(loc("main")).not_to_contain_text(target)
        click("[data-do=portal-soon]")
        search = loc("#portal-home [name=q]")
        search.fill(endpoint)
        with page.expect_response("**/api/v2/portal/state"):
            page.evaluate("window.dispatchEvent(new Event('focus'))")
        expect(search).to_be_focused()
        expect(search).to_have_value(endpoint)
        expect(loc("#portal-home select")).to_have_value("soon")
        click(".biz-entries [data-do=biz-copy]")
        expect(loc("#toast")).to_contain_text("已复制")
        assert page.evaluate("window.copied") == endpoint
        page.evaluate("window.denyCopy=true")
        click(".biz-entries [data-do=biz-copy]")
        expect(loc("#sheet textarea")).to_have_value(endpoint)
        expect(loc("#sheet textarea")).to_be_focused()
        page.keyboard.press("Escape")
        click("[data-do=portal-clear]")
        for width in (320, 375, 768, 1024, 1440):
            page.set_viewport_size({"width": width, "height": 920})
            fit()
            if width in (375, 1440):
                shot(f"subscriptions-{width}")
        click(".portal-subscription [data-do=buy]")
        expect(loc("#sheet")).to_contain_text("已用流量不清零")
        state = pay(first["version"], "¥14.50")
        renewed, = state["subscriptions"]
        assert renewed["expires"] == first["expires"] + 2 * 86400 and renewed["endpoints"] == [endpoint]
        action("grant", account=owner, id=plan, enabled=False)
        click("[data-do=refresh]")
        tab("subs")
        expect(loc(".portal-subscription")).to_contain_text("暂不可购买")
        expect(loc(".portal-subscription [data-do=buy]")).to_have_count(0)
        expect(loc(".biz-entries")).to_contain_text(endpoint)

        # Edge projections that cannot be created by accelerating the controller clock.
        snapshot = api(page, "portal/state")
        snapshot["apps"] = {"tickets": False, "bots": False, "payments": False}
        snapshot["settings"]["tickets"] = True
        snapshot["subscriptions"].extend([
            {**renewed, "plan": "old", "expires": int(time.time()) - 1, "endpoints": ["stale.test:11"]},
            {**renewed, "plan": "stop", "expires": 0, "endpoints": ["stale.test:12"]},
            {**renewed, "plan": "missing", "endpoints": [], "upload": None, "download": None},
        ])
        snapshot["subscriptions"][0].update(upload=1024, download=2048, endpoints=[endpoint, "[::1]:50123"])
        page.route("**/api/v2/portal/state", lambda route: route.fulfill(json=snapshot))
        page.reload(wait_until="networkidle")
        expect(loc(".portal-summary")).to_contain_text("3 KiB")
        expect(loc("#portal-home")).not_to_contain_text("stale.test")
        expect(loc("#portal-nav [data-id=tickets],#portal-nav [data-id=telegram]")).to_have_count(0)
        expect(loc('.biz-account [href="/pay"]')).to_be_hidden()
        click('.biz-entries > [data-do=biz-copy][data-id*="50123"]')
        assert page.evaluate("window.copied") == endpoint + "\n[::1]:50123"
        for key, text in (("expired", "已到期"), ("stopped", "已停用"), ("missing", "入口当前不可用")):
            page.select_option("#portal-home select", key)
            expect(loc(".portal-subscription")).to_contain_text(text)
        page.set_viewport_size({"width": 320, "height": 840})
        page.emulate_media(color_scheme="dark")
        click("[data-language]")
        page.check("#language-picker [value=en]")
        click("#language-picker [type=submit]")
        click("[data-do=portal-clear]")
        expect(loc(".portal-summary")).to_contain_text("Active plans")
        fit()
        shot("dark-english")
        snapshot["orders"][0].update(account=other)
        click("[data-do=refresh]")
        expect(loc("#portal-login")).to_be_visible()
        expect(loc("body")).not_to_contain_text(endpoint)
        expect(loc("#sheet")).to_be_empty()
        page.unroute("**/api/v2/portal/state")
        api(page, "portal/login", bob)
        page.reload(wait_until="networkidle")
        expect(loc(".biz-account")).to_contain_text(bob["email"])
        expect(loc("body")).not_to_contain_text(endpoint)
        expect(loc("#portal-home [name=q]")).to_have_count(0)
        assert not errors, errors
        print("PASS", engine, "HTTPS 首购与续费、TCP、订阅筛选、复制、历史流水、权限与账户隔离", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("--screenshots", type=Path)
    args = parser.parse_args()
    with sync_playwright() as playwright:
        for name in ("chromium", "webkit"):
            exercise(playwright, name, args.binary.resolve(), args.screenshots)
