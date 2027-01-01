#!/usr/bin/env python3
"""从匿名登录页到订阅、额度和工单的回环验收，运行方法见 docs/portal-acceptance.md。"""
import argparse
import contextlib
from pathlib import Path
import secrets
import socket
import sys
import tempfile
import time

from playwright.sync_api import expect, sync_playwright

from test_commerce_extended import HOST, MIB, action, api, echo, field, install_node, submit, tab, wait_for
from test_ui import menu_item, launch, running, spare_port


EMAIL = "journey@example.test"
OTHER = "second@example.test"
PLAN = "回环体验"


def controller(stack, binary, home, profile, password):
    port = spare_port(socket.AF_INET)
    proc = stack.enter_context(running(binary, [
        "controller", "--listen", f"{HOST}:{port}", "--data", home / (profile or "default"),
    ], HOPAXIS_PROFILE=profile, HOPAXIS_ADMIN_PASSWORD=password))

    def ready():
        assert proc.poll() is None, profile
        with socket.socket() as sock:
            return sock.connect_ex((HOST, port)) == 0

    wait_for("临时控制器未启动", ready)
    return f"https://{HOST}:{port}"


def new_page(stack, browser, url, errors):
    ctx = browser.new_context(base_url=url, ignore_https_errors=True, locale="zh-CN",
                              service_workers="block", reduced_motion="reduce",
                              viewport={"width": 1280, "height": 840})
    stack.callback(ctx.close)
    ctx.set_default_timeout(8000)
    ctx.on("weberror", lambda event: errors.append(str(event.error)))

    def local(route):
        if not route.request.url.startswith(url + "/"):
            errors.append("已拦截非测试站点请求")
            return route.abort()
        return route.continue_()

    ctx.route("**/*", local)
    return ctx.new_page()


def fit(page):
    overflow = page.evaluate("""() => [...document.querySelectorAll(
      'html,#portal-nav button,.sheet-body,.sheet-foot,.biz-auth,#portal-content,.ticket-filters'
    )].filter(el=>el.clientWidth && el.scrollWidth>el.clientWidth+1)
      .map(el=>[el.id||el.className,el.clientWidth,el.scrollWidth])""")
    assert not overflow, (page.viewport_size, overflow)


def open_tickets(admin, enabled):
    api(admin, "commerce/action", {"action": "settings", "settings": {"registration": True, "tickets": enabled}})


def configure(admin):
    open_tickets(admin, True)
    plan = api(admin, "commerce/action", {
        "action": "offer", "revision": api(admin, "state")["revision"],
        "plan": {"name": PLAN, "template": "entry", "destination": "local", "public": True,
                 "days": 3, "price": 800, "max_quantity": 2, "limits": {"quota_bytes": MIB, "reset": "never"}},
    })["id"]
    api(admin, "commerce/renewals", {"plan": plan, "auto": True, "pack_bytes": MIB, "pack_price": 125})
    return plan


def sign_in(page, email, password):
    page.fill("#portal-login [name=email]", email)
    page.fill("#portal-login [name=password]", password)
    page.press("#portal-login [name=password]", "Enter")
    expect(page.locator(".portal-identity")).to_contain_text(email)


def onboarding(page, password):
    loc = page.locator
    page.goto("/admin", wait_until="networkidle")
    link = page.get_by_role("link", name="进入用户中心")
    expect(link).to_have_attribute("href", "/portal")
    link.press("Enter")
    expect(loc("#portal-login h1")).to_have_text("用户登录")
    page.goto("/", wait_until="networkidle")
    expect(loc("#portal-login h1")).to_have_text("用户登录")
    expect(loc('#login, a[href^="/admin"]')).to_have_count(0)
    loc("[data-do=switch]").press("Enter")
    email = loc("#portal-login [name=email]")
    secret = loc("#portal-login [name=password]")
    expect(email).to_be_focused()
    email.fill(EMAIL)
    page.keyboard.press("Tab")
    expect(secret).to_be_focused()
    secret.fill(password)
    invite = loc("#portal-login [name=invite]")
    invite.fill("invalid")
    invite.press("Enter")
    expect(loc("#login-error")).to_contain_text("邀请码无效")
    expect(email).to_have_value(EMAIL)
    invite.fill("")
    invite.press("Enter")
    expect(loc("#portal-login [role=status]")).to_contain_text("注册成功")
    expect(email).to_have_value(EMAIL)
    expect(secret).to_have_value("")
    expect(secret).to_be_focused()
    api(page, "portal/state", status=401)
    secret.fill("incorrect-password")
    secret.press("Enter")
    expect(loc("#login-error")).to_have_text("账号或密码错误")
    expect(loc("#portal-login [role=status]")).to_have_count(0)
    expect(email).to_have_value(EMAIL)
    expect(secret).to_have_value("")
    expect(secret).to_be_focused()
    expect(secret).to_have_attribute("aria-describedby", "login-error")
    # Simulate just the factor challenge, without provisioning an authenticator.
    page.route("**/api/v2/portal/login", lambda route: route.fulfill(
        status=403, json={"error": "请输入新的 6 位动态码或未使用的恢复码。"}), times=1)
    secret.fill("simulated-challenge")
    secret.press("Enter")
    expect(loc("#portal-login [name=code]")).to_be_visible()
    expect(secret).to_have_value("")
    expect(email).to_have_value(EMAIL)
    secret.fill(password)
    secret.press("Enter")
    expect(loc(".portal-identity")).to_contain_text(EMAIL)
    api(page, "state", status=401)
    expect(loc(".portal-guide li")).to_have_count(3)
    fit(page)
    # macOS WebKit uses Option+Tab for buttons when full keyboard access is off.
    loc("[data-do=redeem]").focus()
    webkit_mac = sys.platform == "darwin" and page.context.browser.browser_type.name == "webkit"
    page.keyboard.press("Alt+Tab" if webkit_mac else "Tab")
    expect(loc("[data-do=portal-skip]")).to_be_focused()
    page.keyboard.press("Enter")
    expect(loc("#portal-content h1")).to_be_focused()
    loc("[data-do=browse]").press("Enter")
    expect(loc("#portal-content h1")).to_have_text("选购套餐")
    expect(loc("#portal-content h1")).to_be_focused()
    return api(page, "portal/state")["accounts"][0]["id"]


def purchase(page, account, plan, version, balance):
    with page.expect_request("**/api/v2/portal/action") as event:
        submit(page, "确认购买")
    sent = event.value.post_data_json
    assert (sent["action"], sent["account"], sent["id"], sent["subscription_version"]) == (
        "purchase", account, plan, version)
    expect(page.locator("#portal-content h1")).to_have_text("订单与余额")
    expect(page.locator("#portal-content h1")).to_be_focused()
    expect(page.locator("[data-records=orders] .biz-row").first).to_contain_text("已完成", timeout=30000)
    expect(page.locator("#portal-balance")).to_have_text(balance)
    sub, = api(page, "portal/state")["subscriptions"]
    return sub


def first_order(page, admin, account, plan, shot):
    loc = page.locator
    buy = loc("#portal-plans [data-do=buy]")
    # A focus check redraws the plan rows. Don't drop keyboard users back to the page start.
    menu = menu_item(page, "tickets", "#portal-nav")
    expect(menu).to_be_visible()
    open_tickets(admin, False)
    buy.focus()
    page.evaluate("window.dispatchEvent(new Event('focus'))")
    expect(menu).to_have_count(0)
    expect(buy).to_be_focused()
    open_tickets(admin, True)
    page.keyboard.press("Enter")
    expect(loc("#sheet")).to_contain_text(EMAIL)
    expect(loc("#portal-funding")).to_contain_text("余额不足")
    submit(page)
    expect(loc("#sheet-error")).to_contain_text("可用余额不足")
    page.keyboard.press("Escape")
    expect(buy).to_be_focused()
    assert not api(page, "portal/state")["orders"]
    code = api(admin, "commerce/action", {"action": "issue", "code": {
        "kind": "credit", "amount": 2000, "remaining": 1, "expires": int(time.time()) + 3600,
    }})["code"]
    action(page, "redeem")
    field(page, "coupon").fill(code)
    submit(page, "兑换余额或套餐")
    expect(loc("#sheet-title")).to_have_text("确认兑换")
    expect(loc("#sheet")).to_contain_text("¥20.00")
    assert api(page, "portal/state")["accounts"][0]["cents"] == 0
    submit(page, "确认兑换")
    expect(loc("#portal-balance")).to_have_text("¥20.00")
    page.set_viewport_size({"width": 320, "height": 640})
    buy.press("Enter")
    expect(loc("#sheet")).to_contain_text(PLAN)
    expect(loc("#sheet")).to_contain_text("¥20.00")
    expect(loc("#portal-funding")).to_be_hidden()
    field(page, "quantity").fill("2")
    expect(loc("#buy-subtotal")).to_contain_text("¥16.00")
    fit(page)
    shot("confirm-320")
    page.keyboard.press("Escape")
    expect(buy).to_be_focused()
    assert not api(page, "portal/state")["orders"]
    page.keyboard.press("Enter")
    expect(loc("#buy-subtotal")).to_contain_text("¥8.00")
    first = purchase(page, account, plan, "0", "¥12.00")
    endpoint, = first["endpoints"]
    tab(page, "subs")
    expect(loc(".biz-entries")).to_contain_text(endpoint)
    fit(page)
    return first, endpoint


def subscription(page, admin, account, plan, first, endpoint, shot):
    loc = page.locator
    page.set_viewport_size({"width": 1280, "height": 840})
    loc(".portal-subscription [data-do=buy]").press("Enter")
    expect(loc("#sheet")).to_contain_text("已用流量不清零")
    expect(loc("#sheet")).to_contain_text("当前到期时间")
    renewed = purchase(page, account, plan, first["version"], "¥4.00")
    assert renewed["expires"] == first["expires"] + 3 * 86400
    assert renewed["endpoints"] == [endpoint] and renewed["version"] != first["version"]
    tab(page, "renewals")
    for enabled in (True, False):
        action(page, "renewal-toggle")
        expect(loc("#sheet")).to_contain_text(EMAIL)
        submit(page, "开启自动续费" if enabled else "关闭自动续费")
        expect(loc("#portal-renewals")).to_contain_text("已开启自动续费" if enabled else "自动续费关闭")
        assert api(page, "portal/renewals")["subscriptions"][0]["active"] == enabled

    # The only metered entry counts both directions. Observe the real Node's
    # limit report before enabling checks, which otherwise run every 5 minutes.
    def usage(amount):
        limits = api(admin, "state")["nodes"][0].get("limits") or {}
        return any(v["used_bytes"] == amount and (amount < MIB or v.get("paused") == "quota")
                   for v in limits.get("entries", []))

    echo(endpoint, 448 * 1024)
    wait_for("节点未上报 87.5% 用量", lambda: usage(896 * 1024))
    tab(page, "notices")
    inbox = loc("#customer-inbox")
    expect(inbox).to_contain_text("提醒已关闭")
    action(page, "customer-notice-options")
    field(page, "enabled").check()
    field(page, "percent").fill("80")
    submit(page, "站内提醒设置")
    expect(inbox).to_contain_text("入口流量即将用尽")
    expect(inbox).to_contain_text("已用 87%")
    expect(inbox).to_contain_text("账户余额不足")
    expect(loc("#portal-nav [data-id=notices] .portal-count")).to_be_visible()
    fit(page)
    shot("alerts-desktop")

    echo(endpoint, 64 * 1024)
    wait_for("节点未上报额度暂停", lambda: usage(MIB))
    action(page, "customer-notice-options")
    field(page, "percent").fill("100")
    submit(page)
    expect(inbox).to_contain_text("入口流量额度已用尽")
    page.set_viewport_size({"width": 375, "height": 760})
    tab(page, "renewals")
    action(page, "renewal-pack")
    expect(loc("#sheet")).to_contain_text("扣除 ¥1.25")
    expect(loc("#sheet")).to_contain_text("每入口增加 1 MiB")
    expect(loc("#sheet")).to_contain_text("加量截止 " + loc("#sheet dd").nth(2).inner_text())
    fit(page)
    submit(page, "购买一次性流量包")
    expect(loc("#portal-renewals")).to_contain_text("每入口额度 2 MiB", timeout=30000)
    expect(loc("#portal-balance")).to_have_text("¥2.75")
    state = api(page, "portal/state")
    after, = state["subscriptions"]
    assert after["expires"] == renewed["expires"] and after["endpoints"] == [endpoint]
    assert len(state["orders"]) == 3 and all(o["state"] == "completed" for o in state["orders"])
    echo(endpoint, 128)
    fit(page)
    shot("restored-375")


def self_service(page, admin, account, target, subscription_endpoint):
    box = page.locator("#selfservice-portal")
    tab(page, "selfservice")
    expect(box).to_contain_text("自助授权未开通")
    expect(box.locator("[data-do=self-create]")).to_have_count(0)
    # install_node supplies a two-port pool. Keep the subscribed endpoint in place.
    pool = api(admin, "state")["catalog"]["nodes"][0]["pool"]
    port, = set(map(int, pool.split(","))) - {int(subscription_endpoint.rsplit(":", 1)[1])}
    state = api(admin, "selfservice?account=" + account)
    api(admin, "selfservice", {
        "action": "grant", "account": account, "version": state["version"], "revision": state["revision"],
        "grant": {"first": port, "last": port, "limit": 1, "templates": [{"id": "entry", "label": "回环模板"}],
                  "destinations": [{"id": "local", "label": "测试落地"}]},
    })
    action(page, "self-refresh")
    action(page, "self-create")
    field(page, "name").fill("测试专用")
    field(page, "port").fill(str(port))
    expect(page.locator("#sheet")).to_contain_text("测试落地")
    fit(page)
    with page.expect_response("**/api/v2/portal/selfservice") as created:
        submit(page, "新建转发规则")
    assert created.value.ok, created.value.text()
    endpoint = f"{HOST}:{port}"
    expect(box).to_contain_text(endpoint, timeout=30000)
    expect(box).not_to_contain_text(target)
    expect(box.locator("[data-do=self-create]")).to_have_count(0)
    echo(endpoint, 64)
    action(page, "self-stop")
    submit(page, "停用规则")
    expect(box).to_contain_text("已停用", timeout=30000)
    action(page, "self-start")
    submit(page, "启用规则")
    expect(box.locator("[data-do=self-stop]")).to_be_visible(timeout=30000)
    echo(endpoint, 64)
    action(page, "self-delete")
    submit(page, "删除规则")
    expect(box.locator("[data-do=self-create]")).to_be_visible(timeout=30000)
    # The fixed subscription remains available as a read-only ticket reference.
    expect(box).not_to_contain_text("测试专用")
    expect(box).to_contain_text("固定订阅 · 只读")
    expect(box).to_contain_text(PLAN)
    fit(page)


def support(page, admin, plan, shot):
    loc = page.locator
    page.set_viewport_size({"width": 320, "height": 640})
    # A failed module read must replace the loading message and offer a local retry.
    page.route("**/api/v2/portal/tickets?*", lambda route: route.abort(), times=1)
    tab(page, "tickets")
    expect(loc("#ticket-desk [role=alert]")).to_contain_text("无法读取控制器响应")
    expect(loc("#ticket-desk")).not_to_contain_text("正在读取")
    loc("[data-do=portal-retry]").press("Enter")
    expect(loc("#portal-content h1")).to_be_focused()
    action(page, "biz-new-ticket")
    subject = "回环入口咨询"
    field(page, "subject").fill(subject)
    field(page, "category").select_option("service")
    assert any(sub["plan"] == plan for sub in api(page, "portal/state")["subscriptions"])
    field(page, "resource").select_option(label="订阅 · " + PLAN)
    field(page, "text").fill("请确认本期用量")
    fit(page)
    submit(page, "提交工单")
    expect(loc(".ticket-results")).to_contain_text(subject)
    def advance(stage, action_name, **fields):
        item, = api(admin, "commerce/tickets")["items"]
        assert item["state"] == stage
        api(admin, "commerce/tickets", {"action": action_name, "id": item["id"],
                                         "version": item["version"], **fields})
        action(page, "refresh")

    expect(loc(".ticket-results")).to_contain_text("待回复")
    advance("open", "start")
    expect(loc(".ticket-results")).to_contain_text("处理中")
    action(page, "biz-ticket")
    expect(loc("#sheet .ticket-ref")).to_contain_text("订阅 · " + PLAN)
    field(page, "text").fill("保留此草稿")
    action(page, "back")
    advance("processing", "reply", text="请查看入口额度提醒")
    expect(loc(".ticket-results")).to_contain_text("已回复")
    tab(page, "notices")
    inbox = loc("#customer-inbox")
    expect(inbox).to_contain_text("工单收到回复")
    expect(inbox).not_to_contain_text(subject)
    expect(inbox).to_contain_text("流量加量成功")
    action(page, "customer-notice-filter")
    inbox.locator(".biz-row").filter(has_text="工单收到回复").get_by_role("button", name="标为已读").click()
    expect(inbox.locator(".biz-row").filter(has_text="工单收到回复")).to_contain_text("已读")
    action(page, "customer-notice-all")
    expect(inbox).to_contain_text("0 条未读")
    expect(loc("#portal-nav [data-id=notices] .portal-count")).to_have_count(0)
    action(page, "customer-notice-filter")
    expect(inbox).to_contain_text("没有未读通知")

    tab(page, "tickets")
    action(page, "biz-ticket")
    expect(loc("#sheet .ticket-ref")).to_contain_text("订阅 · " + PLAN)
    expect(loc(".biz-thread")).to_contain_text("请查看入口额度提醒")
    expect(field(page, "text")).to_have_value("保留此草稿")
    fit(page)
    action(page, "back")
    advance("answered", "resolve")
    expect(loc(".ticket-results")).to_contain_text("已解决")
    action(page, "biz-ticket")
    expect(loc("#sheet textarea[readonly]")).to_have_value("保留此草稿")
    expect(field(page, "text")).to_have_count(0)
    field(page, "rating").select_option("4")
    field(page, "comment").fill("首次处理")
    submit(page, subject)
    expect(loc(".ticket-results")).to_contain_text("4 / 5")
    action(page, "biz-ticket")
    action(page, "ticket-reopen")
    submit(page, "重开工单")
    expect(loc(".ticket-results")).to_contain_text("待回复")
    action(page, "biz-ticket")
    expect(loc("#sheet .ticket-ref")).to_contain_text("订阅 · " + PLAN)
    expect(field(page, "text")).to_have_value("保留此草稿")
    loc("#sheet summary").filter(has_text="历史评价").click()
    expect(loc("#sheet")).to_contain_text("首次处理")
    fit(page)
    action(page, "ticket-close")
    submit(page, "关闭工单")
    expect(loc(".ticket-results")).to_contain_text("已关闭")
    action(page, "biz-ticket")
    field(page, "rating").select_option("5")
    submit(page, subject)
    expect(loc(".ticket-results")).to_contain_text("5 / 5")
    fit(page)
    shot("ticket-320")
    page.set_viewport_size({"width": 320, "height": 200})
    # Compact themes use a persistent menu toggle instead of a second
    # “back to menu” control in the section heading.
    themed = loc("#theme-menu")
    toggle = themed if themed.is_visible() else loc("[data-do=portal-menu]")
    expect(toggle).to_be_visible()
    toggle.press("Enter")
    current = loc("#portal-nav [aria-pressed=true]")
    expect(current).to_be_focused()
    expect(current).to_be_in_viewport(ratio=1)
    expect(current).to_have_attribute("data-id", "tickets")
    page.keyboard.press("Enter")
    expect(loc("#portal-content h1")).to_be_focused()


def sessions(page, admin, endpoint, password):
    page.set_viewport_size({"width": 1280, "height": 840})
    other_password = secrets.token_urlsafe(22)
    api(admin, "commerce/accounts", {"email": OTHER, "password": other_password})
    second = page.context.new_page()
    second.goto("/portal", wait_until="networkidle")
    expect(second.locator(".biz-entries")).to_contain_text(endpoint)
    page.bring_to_front()
    tab(page, "subs")
    action(page, "buy")
    expect(page.locator("#sheet")).to_contain_text(EMAIL)
    second.bring_to_front()
    action(second, "logout")
    expect(second.locator("#portal-login")).to_contain_text("已退出登录")
    expect(page.locator("#login-error")).to_contain_text("登录状态已变更")
    expect(page.locator("#sheet")).to_be_empty()
    expect(page.locator("#portal-login [name=email]")).to_have_value("")
    expect(page.locator("body")).not_to_contain_text(EMAIL)
    expect(page.locator("body")).not_to_contain_text(endpoint)
    api(page, "portal/state", status=401)
    sign_in(second, OTHER, other_password)
    expect(second.locator(".portal-guide")).to_be_visible()
    expect(second.locator("#portal-balance")).to_have_text("¥0.00")
    page.bring_to_front()
    expect(page.locator("#portal-login")).to_be_visible()
    sign_in(page, EMAIL, password)
    expect(page.locator(".biz-entries")).to_contain_text(endpoint)
    expect(second.locator("#login-error")).to_contain_text("登录状态已变更")
    expect(second.locator("body")).not_to_contain_text(OTHER)
    second.close()
    action(page, "password")
    new_password = secrets.token_urlsafe(22)
    field(page, "current").fill(password)
    field(page, "password").fill(new_password)
    submit(page, "修改密码")
    expect(page.locator("#portal-login")).to_contain_text("密码已修改")
    api(page, "portal/state", status=401)
    sign_in(page, EMAIL, new_password)
    expect(page.locator("#portal-balance")).to_have_text("¥2.75")
    action(page, "logout")
    expect(page.locator("#portal-login")).to_contain_text("已退出登录")
    api(page, "portal/state", status=401)


def exercise(pw, engine, binary, screenshots):
    with contextlib.ExitStack() as stack:
        home = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="portal-journey-")))
        browser = launch(pw, engine)
        stack.callback(browser.close)
        errors = []
        password = secrets.token_urlsafe(22)
        with contextlib.ExitStack() as light:
            # The light opt-out must hide all customer entry points.
            url = controller(light, binary, home, "light", password)
            guest = new_page(light, browser, url, errors)
            guest.goto("/", wait_until="networkidle")
            expect(guest.locator("h1")).to_have_text("用户中心暂未开放")
            expect(guest.locator('#login, #portal-login, a[href^="/admin"]')).to_have_count(0)
            guest.goto("/admin", wait_until="networkidle")
            expect(guest.locator("#login")).to_be_visible()
            expect(guest.locator('a[href="/portal"]')).to_have_count(0)
            assert guest.request.get("/portal").status == 404
        print("PASS", engine, "轻量模式隐藏未启用入口", flush=True)

        # Remove the harness preset and exercise the actual fresh CLI default.
        url = controller(stack, binary, home, "", password)
        admin = new_page(stack, browser, url, errors)
        api(admin, "login", {"password": password})
        target = install_node(stack, admin, home, binary, url)
        plan = configure(admin)
        page = new_page(stack, browser, url, errors)

        def shot(label):
            if screenshots and engine == "chromium":
                screenshots.mkdir(parents=True, exist_ok=True)
                page.wait_for_selector("#toast.visible", state="detached")
                page.screenshot(path=screenshots / (label + ".png"),
                                full_page=not page.locator("#sheet").is_visible(), caret="initial")

        user_password = secrets.token_urlsafe(22)
        account = onboarding(page, user_password)
        print("PASS", engine, "完整模式进入门户、注册、错误恢复、客户会话与键盘导航", flush=True)
        first, endpoint = first_order(page, admin, account, plan, shot)
        expect(page.locator("body")).not_to_contain_text(target)
        print("PASS", engine, "余额不足、兑换、取消和首购确认、订单结算", flush=True)
        subscription(page, admin, account, plan, first, endpoint, shot)
        print("PASS", engine, "续费、自动续费开关、真实入口 87% 提醒和用尽、加量恢复 TCP", flush=True)
        self_service(page, admin, account, target, endpoint)
        print("PASS", engine, "自助授权、创建、停启、删除与 TCP 回显", flush=True)
        support(page, admin, plan, shot)
        print("PASS", engine, "工单五阶段、套餐、草稿重试、站内消息、重开后再评价、短屏返回", flush=True)
        sessions(page, admin, endpoint, user_password)
        print("PASS", engine, "跨标签退出、换号、清除旧确认框、改密与重新登录", flush=True)
        assert not errors, errors


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--browser", choices=("chromium", "webkit", "both"), default="both")
    parser.add_argument("--screenshots", type=Path)
    args = parser.parse_args()
    with sync_playwright() as playwright:
        for name in (("chromium", "webkit") if args.browser == "both" else (args.browser,)):
            exercise(playwright, name, args.binary.resolve(), args.screenshots)
