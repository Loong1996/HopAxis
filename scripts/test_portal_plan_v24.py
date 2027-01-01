#!/usr/bin/env python3
"""Xboard 套餐 A 验收。仅在本机 Docker 内网运行，使用已有镜像和 Playwright。

例：python3 scripts/test_portal_plan_v24.py --binary bin/v24/25/hopaxis --browser both
二进制须是本机 Docker 架构的 Linux 版。临时控制器、Node 和回显服务均由
test_selfservice_next 管理。只预置模板、测试账户和模拟余额，发布及购买均走
浏览器。报告和 Chromium 截图默认保存到 bin/v24/25。
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import secrets

from playwright.sync_api import expect, sync_playwright

import test_selfservice_next as lab
from test_ui import menu_item, launch


PLAN = "套餐 A"
ALIAS = "公开入口 A"
PORTS = range(20001, 20006)  # 20000 在节点排除列表中


def submit(page, *, close=True):
    page.locator("#sheet button[type=submit]").click()
    expect(page.locator("body.busy")).to_have_count(0)
    error = page.locator("#sheet-error:visible")
    assert not error.count(), error.inner_text()
    if close:
        expect(page.locator("#sheet")).to_be_hidden()


def publish(page, origin, password, block, capture):
    loc = page.locator
    page.goto(origin + "/admin#themes", wait_until="networkidle")
    loc("#password").fill(password)
    loc("#login [type=submit]").click()
    loc("[data-do=theme-install][data-id=xboard]").click()
    loc("[data-do=theme-publish][data-id=xboard]").click()
    expect(loc("#sheet [name=layout]")).to_have_value("xboard")
    submit(page)
    expect(loc("html")).to_have_attribute("data-theme-layout", "xboard")

    page.goto(origin + "/admin#commerce", wait_until="networkidle")
    loc("[data-do=biz-section][data-id=plans]").click()
    loc("[data-do=biz-offer]").click()
    loc("#sheet [name=name]").fill(PLAN)
    loc("[data-self-wizard] summary").click()
    template = loc("[name=quick_template]")
    template.select_option(label=template.locator("option", has_text="内部模板").inner_text())
    loc("[name=quick_protocol]").select_option("both")
    loc("[name=quick_mode]").select_option("random")
    loc("[name=quick_public]").check()
    for key, value in {
        "label": ALIAS, "first": "20000", "last": str(PORTS[-1]), "limit": "5", "reserve": "0",
        "addresses": block + "3," + block + "4", "ports": "443,8443",
    }.items():
        loc(f"[name=quick_{key}]").fill(value)
    capture(page, "wizard")
    loc("[data-self-fill]").click()
    expect(loc("[name=self_product_type]")).to_have_value("selfservice")
    expect(loc("[name=sp_destination_mode]")).to_have_value("custom")
    expect(loc("[name=sp_random]")).to_be_checked()
    for key in ("sp_auto", "sp_manual"):
        expect(loc(f"[name={key}]")).not_to_be_checked()
    expect(loc("#sheet [name=public]")).to_be_checked()
    loc("#sheet [name=price]").fill("1.50")
    submit(page, close=False)
    expect(loc("#sheet-title")).to_have_text("确认发布")
    expect(loc("#sheet")).to_contain_text("所有登录用户")
    capture(page, "publish")
    submit(page)
    expect(loc("#commerce")).to_contain_text(PLAN)
    page.close()


def navigate(page, section):
    nav = page.locator("#portal-nav")
    menu = page.locator("#theme-menu")
    expect(menu).to_have_attribute("aria-expanded", "false")
    menu.click()
    expect(menu).to_have_attribute("aria-expanded", "true")
    menu_item(page, section, "#portal-nav").click()
    expect(page.locator("#portal-content")).to_have_attribute("data-section", section)
    expect(nav).to_be_hidden()


def listeners(ctl):
    # 直接核对 Node 所在命名空间的实际监听，过滤控制器和临时客户端端口。
    result = {}
    for proto in ("tcp", "udp"):
        lines = lab.docker("exec", ctl, "cat", "/proc/net/" + proto).splitlines()[1:]
        ports = {int(line.split()[1].split(":")[1], 16) for line in lines
                 if line.split()[3] == ("0A" if proto == "tcp" else "07")}
        result[proto] = sorted(ports.intersection(range(20000, 20100)))
    return result


def purchase(page, origin, credentials, plan_id, capture):
    loc = page.locator
    page.goto(origin + "/portal", wait_until="networkidle")
    for key in ("email", "password"):
        loc(f"#portal-login [name={key}]").fill(credentials[key])
    loc("#portal-login [type=submit]").click()
    expect(loc(".portal-identity")).to_contain_text(credentials["email"])
    expect(loc("#portal-content")).to_contain_text("暂无订阅")
    capture(page, "home")
    navigate(page, "plans")
    store = loc("#portal-plans")
    for label in (PLAN, ALIAS, "随机", "仅自定义落地"):
        expect(store).to_contain_text(label)
    assert "private-template" not in store.inner_text()
    store.locator(".plan-listing").scroll_into_view_if_needed()
    capture(page, "store")
    loc(f'[data-do=buy][data-id="{plan_id}"]').click()
    expect(loc("#sheet-title")).to_have_text("确认购买")
    expect(loc("#sheet button[type=submit]")).to_have_text("确认使用余额")
    capture(page, "checkout")
    submit(page)
    navigate(page, "selfservice")
    expect(loc(".self-source")).to_contain_text(PLAN)
    expect(loc(".self-rule")).to_have_count(0)
    capture(page, "entitlement")


def exercise(args, engine, pw, evidence):
    errors = []
    with lab.isolated(args) as (ctl, block, admin, client, port, password):
        (uid, buyer, credentials), (_, other, _) = lab.prepare(ctl, admin, client)
        admin("commerce/action", dict(action="adjust", account=uid, amount=500,
                                      key=secrets.token_hex(14), text="隔离测试余额"))
        origin = f"https://127.0.0.1:{port}"
        browser = launch(pw, engine)

        def tab(mobile=False):
            phone = {"width": 320, "height": 680} if engine == "webkit" else {"width": 390, "height": 844}
            page = browser.new_page(ignore_https_errors=True, service_workers="block",
                                    locale="zh-CN", reduced_motion="reduce",
                                    is_mobile=mobile, has_touch=mobile,
                                    viewport=phone if mobile else {"width": 1440, "height": 900})
            page.set_default_timeout(15000)

            def local(route):
                if route.request.url.startswith(origin + "/"):
                    return route.continue_()
                errors.append("已阻止非测试源请求")
                return route.abort()

            page.context.route("**/*", local)
            page.on("pageerror", lambda e: errors.append(str(e)[:120]))
            page.on("console", lambda m: errors.append(m.text[:120]) if "Content Security Policy" in m.text else None)
            return page

        def capture(page, name):
            expect(page.locator("html")).to_have_attribute("data-theme-layout", "xboard")
            page.wait_for_function("getComputedStyle(document.documentElement).getPropertyValue('--xb-rail') !== ''")
            assert page.evaluate("innerWidth") <= page.viewport_size["width"] + 1, (engine, name)
            # Xboard 的桌面标题用负边距延伸到 .content 两侧，按外层实际边界检查。
            overflow = page.evaluate("""() => [...document.querySelectorAll(
                'html,.content,#commerce,.portal-shell,#portal-content,#portal-nav button,.sheet-body,.sheet-foot,.self-editor,'+
                '#portal-plans,#selfservice-portal,.self-source,.self-rule,.self-review,.self-link'
            )].filter(el=>el.clientWidth && el.scrollWidth>el.clientWidth+1)
            .map(el=>[el.id||el.className||el.tagName,el.clientWidth,el.scrollWidth])""")
            assert not overflow, (name, page.viewport_size, overflow)
            assert not errors, errors
            if engine == "chromium":
                expect(page.locator("#toast.visible")).to_have_count(0)
                assert not page.locator("input[type=password]:visible").count()
                page.screenshot(path=args.work / f"{engine}-{name}.png", caret="initial")
            evidence["layouts"][name] = page.viewport_size

        def snapshot():
            data = buyer("portal/selfservice")
            assert data["account"] == uid and not data["grant"]["enabled"]
            assert data["status"] not in ("failed", "rolling_back")
            return data

        try:
            assert not any(s["valid"] for s in snapshot()["sources"])
            publish(tab(), origin, password, block, capture)
            plan, = other("portal/state")["plans"]
            assert plan["body"]["public"] and plan["enabled"] and plan["body"]["price"] == 150
            assert plan["body"]["name"] == PLAN and plan["selfservice"]
            print(engine, "PASS Xboard 浏览器发布，第二个普通账户可见公开套餐 A", flush=True)
            page = tab(mobile=True)
            loc = page.locator
            purchase(page, origin, credentials, plan["id"], capture)
            commerce = buyer("portal/state")
            sub, = commerce["subscriptions"]
            assert sub["selfservice"] and sub["plan"] == plan["id"]
            assert commerce["accounts"][0]["cents"] == 350 and not commerce["grants"]
            assert [r["delta"] for r in commerce["ledger"]] == [-150, 500]
            data = snapshot()
            source, = [s for s in data["sources"] if s["valid"]]
            assert source["kind"] == "subscription" and source["label"] == PLAN
            assert not source["reserved_first"] and not source["reserved_last"]
            grant = source["grant"]
            assert grant["random"] and not grant.get("manual") and not grant.get("auto")
            assert not data["rules"] and not admin("state")["catalog"].get("services")
            assert listeners(ctl) == {"tcp": [], "udp": []}
            evidence["purchase"] = dict(debit_cents=150, remaining_cents=350, subscriptions=1,
                                        manual_grant=False, listeners=0, reserved=0)
            print(engine, "PASS 余额购买，自动开通一份订阅，零手工授权、零预占、零监听", flush=True)

            def confirm_entry(name, expected, host, target, label):
                endpoint = f"127.0.0.1:{expected}"
                rule = loc(".self-rule")
                expect(rule.locator(".self-link code")).to_have_text(endpoint, timeout=30000)
                expect(rule.locator(".status")).to_have_text("已确认")
                assert all("等待节点确认" not in s for s in loc("#toast.visible").all_text_contents())
                expect(rule.locator("[data-do=self-address]")).to_be_visible()
                expect(rule).to_contain_text(f"{host}:{target}")
                state = snapshot()
                row, = state["rules"]
                assert state["status"] == "succeeded" and row["phase"] == "confirmed"
                assert row["source"] == source["id"] and row["endpoints"] == [endpoint]
                assert row["protocol"] == "both" and row["port"] == expected
                assert row["target_host"] == host and row["target_port"] == target
                active = listeners(ctl)
                assert active == {"tcp": [expected], "udp": [expected]}, active
                entry = int(rule.locator(".self-link code").inner_text().split(":")[1])
                traffic = [lab.echo(ctl, entry, proto, f"{label}:{target}") for proto in ("tcp", "udp")]
                rule.scroll_into_view_if_needed()
                capture(page, name)
                evidence["events"].append(dict(step=name, phase=row["phase"], endpoint=endpoint, echo=traffic))
                print(engine, "PASS", name, endpoint, "TCP + UDP", label, target, flush=True)
                return row["id"]

            loc("[data-do=self-create]").click()
            sheet = loc("#sheet")
            expect(sheet.locator("[name=allocation]")).to_have_value("random")
            expect(sheet.locator("[name=allocation] option")).to_have_count(1)
            expect(sheet.locator("[name=port]")).to_be_hidden()
            sheet.locator("[name=name]").fill("回显服务")
            host = sheet.locator("[name=target_host]:visible")
            target = sheet.locator("[name=target_port]:visible")
            host.fill(block + "3")
            # 回显服务实际开放 8444，但本套餐只授权 443 和 8443。拒绝后应能就地更正。
            target.fill("8444")
            with page.expect_response("**/api/v2/portal/selfservice") as rejected:
                sheet.locator("button[type=submit]").click()
            assert rejected.value.status == 422
            expect(loc("#sheet-error")).to_contain_text("目标地址或端口不符合授权与安全策略")
            assert not snapshot()["rules"]
            evidence["rejected_target_port"] = 8444
            target.fill("8443")
            expect(loc("#sheet-error")).to_be_hidden()
            target.scroll_into_view_if_needed()
            capture(page, "create")
            submit(page, close=False)
            proposed = loc("[data-self-proposed]")
            expect(proposed).to_be_visible()
            first = int(proposed.inner_text())
            loc("[data-self-reroll]").click()
            expect(proposed).not_to_have_text(str(first))
            chosen = int(proposed.inner_text())
            assert first in PORTS and chosen in PORTS and chosen != first
            assert not snapshot()["rules"] and listeners(ctl) == {"tcp": [], "udp": []}
            evidence["preview_ports"] = [first, chosen]
            print(engine, "PASS 越权目标端口 8444 已拒绝，随机预览", first, "→", chosen, "未开监听", flush=True)
            capture(page, "reroll")
            submit(page)
            rule_id = confirm_entry("confirmed", chosen, block + "3", 8443, "A")

            loc("[data-do=self-edit]").click()
            expect(sheet.locator("[name=port]")).not_to_be_editable()
            host.fill(block + "4")
            target.fill("443")
            submit(page)
            expect(loc(".self-rule")).to_contain_text(block + "4:443", timeout=30000)
            assert confirm_entry("retained", chosen, block + "4", 443, "B") == rule_id

            loc("[data-do=self-edit]").click()
            sheet.locator("[name=allocation]").select_option("random")
            submit(page, close=False)
            expect(proposed).to_be_visible()
            changed = int(proposed.inner_text())
            assert changed in PORTS and changed != chosen
            submit(page)
            assert confirm_entry("changed", changed, block + "4", 443, "B") == rule_id
            page.set_viewport_size({"width": 320, "height": 680})
            loc(".self-rule").scroll_into_view_if_needed()
            capture(page, "narrow")
            page.set_viewport_size({"width": 1440, "height": 900})
            loc(".self-rule").scroll_into_view_if_needed()
            capture(page, "desktop")
            outsider = other("portal/selfservice")
            assert not outsider["rules"] and not any(s["valid"] for s in outsider["sources"])
            evidence["unsubscribed_account_isolated"] = True
            assert not errors, errors
        finally:
            browser.close()


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("请关闭 Python -O 优化，以启用隔离和验收断言。")
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--browser", choices=("chromium", "webkit", "both"), default="both")
    parser.add_argument("--work", type=Path, default=lab.ROOT / "bin/portal-plan-v24")
    args = parser.parse_args()
    args.work = args.work.resolve()
    args.work.mkdir(parents=True, exist_ok=True)
    os.environ["TMPDIR"] = str(args.work)
    with sync_playwright() as playwright:
        for engine in (("chromium", "webkit") if args.browser == "both" else [args.browser]):
            report = dict(passed=False, browser=engine, layouts={}, events=[],
                          binary_sha256=hashlib.sha256(args.binary.read_bytes()).hexdigest())
            try:
                exercise(args, engine, playwright, report)
                report["passed"] = True
            finally:
                (args.work / f"{engine}-plan.json").write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n")
