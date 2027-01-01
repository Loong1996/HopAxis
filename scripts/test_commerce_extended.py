#!/usr/bin/env python3
"""续费、加量和按量账单的本机端到端验收。

先构建含当前面板的控制器，再用已安装 Chromium、WebKit 的 Playwright 环境运行
python3 scripts/test_commerce_extended.py --binary bin/hopaxis --browser both
可用 --node-binary 指定兼容的旧版 Node，复测升级期间的混合版本。
每个浏览器使用独立临时数据、HTTPS 控制器、mTLS Node 和 TCP 回显服务。
仅使用管理员调账和站内余额。到期前六小时的调度另由 TestCommerceRenewalOptIn
注入时间验证，本脚本不更改系统时钟或数据库。
"""

import argparse
import contextlib
import secrets
import socket
import socketserver
import tempfile
import threading
import time
from pathlib import Path

from playwright.sync_api import expect, sync_playwright

from test_ui import menu_item, Echo, launch, running, spare_port

HOST = "127.0.0.1"
OWNER = "buyer@example.test"
OTHER = "other@example.test"
MIB = 1 << 20


def api(page, path, payload=None, status=200):
    url = "/api/v2/" + path
    client = page.context.request
    res = client.get(url) if payload is None else client.post(url, data=payload)
    try:
        assert res.status == status, (path, res.status, res.text()[:200])
        return res.json() if status == 200 else None
    finally:
        res.dispose()


def wait_for(description, check, timeout=30):
    deadline = time.monotonic() + timeout
    while not check():
        if time.monotonic() >= deadline:
            raise AssertionError(description)
        time.sleep(.25)


def action(page, name, item=None):
    selector = f'[data-do="{name}"]'
    if item is not None:
        selector += f'[data-id="{item}"]'
    page.locator(selector + ":visible").first.click()


def field(page, name):
    return page.locator(f'#sheet [name="{name}"]')


def submit(page, title=None):
    if title:
        expect(page.locator("#sheet-title")).to_have_text(title)
    page.locator('#sheet [type="submit"]').click()


def tab(page, name):
    menu_item(page, name, "#portal-nav").click()


def check_width(page):
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), page.url


def install_node(stack, admin, home, binary, url):
    dest = stack.enter_context(socketserver.ThreadingTCPServer((HOST, 0), Echo))
    threading.Thread(target=dest.serve_forever, daemon=True).start()
    stack.callback(dest.shutdown)
    ports = set()
    while len(ports) < 2:
        ports.add(spare_port(socket.AF_INET))
    target = f"{HOST}:{dest.server_address[1]}"
    catalog = {
        "nodes": [{"id": "edge", "address": HOST, "bind": HOST, "pool": ",".join(map(str, ports))}],
        "destinations": [{"id": "local", "name": "本机回显", "target": target}],
        "templates": [{"id": "entry", "driver": "native", "protocol": "tcp", "meter": True,
                       "allow": [HOST], "paths": [{"entry": "edge"}]}],
        "services": [{"id": "line", "name": "独立专线", "template_id": "entry",
                      "target": target, "disabled": True}],
    }
    plan = api(admin, "plans", {"revision": 0, "catalog": catalog})
    api(admin, "plans/" + plan["id"] + "/apply", {})
    join = api(admin, "nodes/edge/enroll", {})
    token = home / "token"
    token.write_text(join["token"])
    stack.enter_context(running(binary, [
        "node", "--controller", url, "--data", home / "node", "--id", "edge",
        "--token-file", token, "--fingerprint", join["fingerprint"],
    ]))
    wait_for("Node 未上报限额能力", lambda: "limits-v1" in (api(admin, "state")["nodes"][0]["drivers"] or []))
    return target


def echo(endpoint, count):
    host, port = endpoint.rsplit(":", 1)
    assert host == HOST
    payload = b"x" * count
    with socket.create_connection((HOST, int(port)), timeout=5) as conn:
        conn.sendall(payload)
        with conn.makefile("rb") as stream:
            assert stream.read(count) == payload


def prepare(admin, password):
    for email in (OTHER, OWNER):
        action(admin, "biz-new")
        field(admin, "email").fill(email)
        field(admin, "password").fill(password)
        submit(admin)
        expect(admin.locator("#commerce")).to_contain_text(email)
    owner = next(a["id"] for a in api(admin, "commerce/state")["accounts"] if a["email"] == OWNER)
    action(admin, "biz-adjust", owner)
    field(admin, "amount").fill("30")
    field(admin, "text").fill("本机验收")
    submit(admin)
    submit(admin, "确认调账")
    expect(admin.locator("#commerce")).to_contain_text("30.00")
    action(admin, "biz-section", "plans")
    action(admin, "biz-offer")
    field(admin, "name").fill("定额套餐")
    field(admin, "price").fill("8")
    field(admin, "quota").fill("1")
    field(admin, "cycle").select_option("never")
    field(admin, "public").check()
    submit(admin)
    submit(admin, "确认发布")
    expect(admin.locator("#commerce")).to_contain_text("定额套餐")
    admin.goto("/admin#renewals")
    action(admin, "renewal-settings")
    expect(field(admin, "auto")).not_to_be_checked()
    field(admin, "auto").check()
    field(admin, "pack").fill("256")
    field(admin, "checkin").fill("128")
    submit(admin)
    expect(admin.locator("#sheet-error")).to_contain_text("同时填写")
    field(admin, "price").fill("1.25")
    submit(admin)
    expect(admin.locator("#renewal-rules")).to_contain_text("每包 256 MiB，¥1.25")
    return owner


def open_purchase(page):
    tab(page, "plans")
    action(page, "buy")
    expect(page.locator("#sheet-title")).to_have_text("确认购买")


def open_admin_order(admin, owner, plan, kind):
    page = admin.context.new_page()
    page.goto("/admin#commerce", wait_until="networkidle")
    if kind == "stop":
        action(page, "biz-section", "orders")
        action(page, "biz-stop", owner + "/" + plan)
    else:
        action(page, "biz-account", owner)
        action(page, "biz-gift")
        field(page, "plan").select_option(plan)
    expect(page.locator("#sheet")).to_contain_text(OWNER)
    return page


def submit_order(page, kind, version, status=200):
    path = "portal" if kind == "purchase" else "commerce"
    with page.expect_response(f"**/api/v2/{path}/action") as response:
        submit(page)
    sent = response.value.request.post_data_json
    assert (sent["action"], sent["subscription_version"]) == (kind, version)
    assert response.value.status == status, (kind, response.value.status)
    if status == 409:
        expect(page.locator("#sheet-error")).to_contain_text("订阅已更新")
        page.close()


def purchase(page, version):
    open_purchase(page)
    submit_order(page, "purchase", version)
    expect(page.locator("main .biz-row").first).to_contain_text("已完成", timeout=30000)
    return api(page, "portal/state")["subscriptions"][0]


def renewals(admin, user, other, owner):
    plan = api(user, "portal/state")["plans"][0]["id"]
    gift = open_admin_order(admin, owner, plan, "gift")
    sub = purchase(user, "0")
    assert sub["version"] and sub["version"] != "0"
    submit_order(gift, "gift", "0", 409)
    endpoint, = sub["endpoints"]
    echo(endpoint, 32)
    tab(user, "renewals")
    box = user.locator("#portal-renewals")
    expect(box).to_contain_text("自动续费关闭")
    check_width(user)
    for enable in (True, False, True):
        action(user, "renewal-toggle")
        expect(user.locator("#sheet")).to_contain_text(OWNER)
        submit(user, "开启自动续费" if enable else "关闭自动续费")
        expect(box).to_contain_text("已开启自动续费" if enable else "自动续费关闭")
        assert api(user, "portal/renewals")["subscriptions"][0]["active"] == enable

    action(user, "renewal-pack")
    expect(user.locator("#sheet")).to_contain_text("扣除 ¥1.25")
    # 保留用户确认框，管理员更新报价版本。旧报价不得扣款或生成新订单。
    action(admin, "renewal-settings")
    field(admin, "price").fill("1.50")
    submit(admin)
    expect(admin.locator("#renewal-rules")).to_contain_text("¥1.50")
    submit(user, "购买一次性流量包")
    expect(user.locator("#sheet-error")).to_contain_text("价格、规格有变")
    action(user, "back")
    assert api(user, "portal/state")["accounts"][0]["cents"] == 2200
    action(admin, "renewal-settings")
    field(admin, "price").fill("1.25")
    submit(admin)
    expect(admin.locator("#renewal-rules")).to_contain_text("¥1.25")
    tab(user, "subs")
    tab(user, "renewals")
    # 同一账户的另一个购买框和管理员的停用框都早于加量。到期时间不变，
    # 仅比较到期时间无法识别这两个旧确认。
    before_pack = api(user, "portal/state")["subscriptions"][0]["version"]
    old_buy = user.context.new_page()
    old_buy.goto("/portal", wait_until="networkidle")
    open_purchase(old_buy)
    old_stop = open_admin_order(admin, owner, plan, "stop")
    user.bring_to_front()
    action(user, "renewal-pack")
    with user.expect_request(lambda r: r.method == "POST" and r.url.endswith("/portal/renewals")) as sent:
        submit(user, "购买一次性流量包")
    expect(box).to_contain_text("1.25 GiB", timeout=30000)
    quote = sent.value.post_data_json
    assert quote["account"] == owner and quote["action"] == "pack"
    api(other, "portal/renewals", quote, 401)
    api(other, "portal/renewals", {**quote, "action": "disable"}, 401)
    replay = api(user, "portal/renewals", quote)
    state = api(user, "portal/state")
    assert state["accounts"][0]["cents"] == 2075 and len(state["orders"]) == 2
    assert replay["id"] == state["orders"][0]["id"] and replay["state"] == "completed"
    assert state["subscriptions"][0]["expires"] == sub["expires"]
    assert state["subscriptions"][0]["endpoints"] == [endpoint]
    after_pack = state["subscriptions"][0]["version"]
    assert after_pack != before_pack
    # 强制后台刷新到新余额，弹窗必须仍发送打开时的订阅版本。
    old_buy.bring_to_front()
    old_buy.evaluate("window.dispatchEvent(new Event('focus'))")
    expect(old_buy.locator(".biz-account")).to_contain_text("20.75")
    submit_order(old_buy, "purchase", before_pack, 409)
    submit_order(old_stop, "stop", before_pack, 409)
    assert api(user, "portal/state")["orders"] == state["orders"]
    echo(endpoint, 32)
    tab(user, "billing")
    expect(user.locator("main")).to_contain_text("一次性加量")
    tab(user, "renewals")
    action(user, "renewal-checkin")
    with user.expect_request(lambda r: r.method == "POST" and r.url.endswith("/portal/renewals")) as reward:
        submit(user, "签到赠流量")
    expect(box).to_contain_text("1.38 GiB", timeout=30000)
    expect(box.locator('[data-do="renewal-checkin"]')).to_have_count(0)
    claimed = reward.value.post_data_json
    assert claimed["subscription_version"] == after_pack and claimed["action"] == "checkin"
    api(other, "portal/renewals", claimed, 401)
    assert api(user, "portal/renewals", claimed)["state"] == "completed"
    current = api(user, "portal/state")
    assert current["accounts"][0]["cents"] == 2075 and len(current["orders"]) == 3
    after_claim = current["subscriptions"][0]["version"]
    assert after_claim != after_pack
    echo(endpoint, 32)
    # 手动续费清除本期加量和签到赠送，保留原入口和续费授权。
    old_gift = open_admin_order(admin, owner, plan, "gift")
    renewed = purchase(user, after_claim)
    assert renewed["expires"] == sub["expires"] + 30 * 86400 and renewed["endpoints"] == [endpoint], (sub, renewed)
    assert renewed["version"] != after_claim
    submit_order(old_gift, "gift", after_claim, 409)
    tab(user, "renewals")
    expect(box).to_contain_text("每入口额度 1 GiB")
    expect(box).to_contain_text("已开启自动续费")
    api(user, "portal/renewals", {**quote, "key": secrets.token_hex(12)}, 409)
    action(admin, "renewal-settings")
    field(admin, "auto").uncheck()
    submit(admin)
    expect(admin.locator("#renewal-rules")).to_contain_text("自动续费关闭")
    tab(user, "subs")
    tab(user, "renewals")
    expect(box).to_contain_text("定额套餐")
    expect(box.locator('[data-do="renewal-toggle"]')).to_have_count(0)
    assert not api(user, "portal/renewals")["subscriptions"][0]["active"]
    return endpoint


def reconcile(admin, done):
    last = {}
    def check():
        api(admin, "metered", {"action": "reconcile"})
        item = api(admin, "metered")["items"][0]
        last.update({k: item.get(k) for k in ("state", "orders", "error")})
        return done(item)
    try:
        wait_for("等待计费结算或节点确认超时", check, timeout=48)  # 兼容旧 Node 的 5 秒采样 + 30 秒上报和心跳调度
    except AssertionError as error:
        state = api(admin, "state")
        usage = [u for u in state["usage"] or [] if u["service_id"] == "line"]
        raise AssertionError((last, usage, state["nodes"][0].get("meter_error"))) from error
    action(admin, "metered-reload")


def metered(admin, user, other, owner, target):
    admin.goto("/admin#metered")
    action(admin, "metered-grant")
    field(admin, "account").select_option(owner)
    field(admin, "service").select_option("line")
    field(admin, "price").fill("32768")
    field(admin, "factor").fill("1.5")
    submit(admin)
    expect(admin.locator("#sheet")).to_contain_text(OWNER)
    submit(admin, "确认计费授权")
    panel = admin.locator("#metered-admin")
    expect(panel).to_contain_text("独立专线")
    reconcile(admin, lambda g: g["state"] == "active")
    expect(panel).to_contain_text("已启用")
    tab(user, "metered")
    box = user.locator("#metered-portal")
    expect(box).to_contain_text("独立专线")
    item, = api(user, "portal/metered")["items"]
    assert not {"service", "job", "account"}.intersection(item)
    endpoint, = item["endpoints"]
    expect(box).to_contain_text(endpoint)
    assert target not in box.inner_text()
    echo(endpoint, MIB)
    # 1 MiB 上传与回显下载共 2 MiB，32768 分/GiB × 1.5，恰好 96 分。
    reconcile(admin, lambda g: sum(o["paid"] for o in g["orders"]) == 96)
    action(admin, "metered-reconcile")
    submit(admin, "立即结算")
    expect(admin.locator("#sheet")).not_to_be_visible()
    action(user, "metered-refresh")
    for root in (panel, box):
        expect(root.locator("summary")).to_contain_text("¥0.96")
        root.locator("summary").click()
        expect(root.get_by_text("已扣 ¥0.96 / 应付 ¥0.96")).to_be_visible()
        expect(root.get_by_text("上传 1 MiB · 下载 1 MiB", exact=False)).to_be_visible()
        expect(root.get_by_text("最近流水 metered/", exact=False)).to_be_visible()
    check_width(user)
    assert api(user, "portal/state")["accounts"][0]["cents"] == 1179
    for path in ("metered", "commerce/renewals"):
        api(other, path, status=401)
    for name, key in (("metered", "items"), ("renewals", "subscriptions")):
        assert not api(other, f"portal/{name}?account={owner}")[key]
        tab(other, name)
        expect(other.locator("main")).to_contain_text("暂无按流量" if name == "metered" else "当前没有提供")
        assert endpoint not in other.locator("main").inner_text()
    api(other, "metered", {"action": "stop", "id": item["id"]}, 401)
    action(admin, "metered-stop")
    expect(admin.locator("#sheet")).to_contain_text("充值后不再自动恢复")
    action(admin, "back")
    assert not api(admin, "metered")["items"][0]["stop"]
    action(admin, "metered-stop")
    submit(admin, "终止按量授权")
    expect(panel.locator('[data-do="metered-stop"]')).to_have_count(0)
    reconcile(admin, lambda g: g["state"] == "closed")
    expect(panel).to_contain_text("已终止")
    expect(panel.locator('[data-do="metered-stop"]')).to_have_count(0)
    action(user, "metered-refresh")
    expect(box).to_contain_text("已终止")
    expect(box).not_to_contain_text(endpoint)
    expect(box.locator("summary")).to_contain_text("¥0.96")
    assert api(user, "portal/state")["accounts"][0]["cents"] == 1179
    with socket.socket() as sock:
        sock.settimeout(2)
        assert sock.connect_ex((HOST, int(endpoint.split(":")[1]))) != 0


def session_changes(page, other, owner):
    # 模拟另一标签页更换会话且未广播，保留旧页面并请求真实的新账户数据或 401。
    original = page.context.cookies()
    for name in ("renewals", "metered"):
        for switched in (True, False):
            page.context.add_cookies(original)
            page.reload(wait_until="networkidle")
            expect(page.locator("main")).to_contain_text(OWNER)
            page.context.clear_cookies()
            if switched:
                page.context.add_cookies(other.context.cookies())
            with page.expect_response("**/api/v2/portal/" + name) as response:
                tab(page, name)
            assert response.value.status == (200 if switched else 401)
            if switched:
                assert response.value.json()["account"] != owner
            expect(page.locator("#portal-login")).to_be_visible()
            expect(page.locator("main")).not_to_contain_text(OWNER)
            expect(page.locator("main")).not_to_contain_text(OTHER)


def exercise(playwright, engine, args):
    with contextlib.ExitStack() as stack:
        home = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-extended-")))
        port = spare_port(socket.AF_INET)
        url = f"https://{HOST}:{port}"
        password = secrets.token_urlsafe(22)
        controller = stack.enter_context(running(args.binary, [
            "controller", "--data", home / "ctl", "--listen", f"{HOST}:{port}",
        ], HOPAXIS_ADMIN_PASSWORD=password))

        def ready():
            assert controller.poll() is None, "控制器意外退出"
            with socket.socket() as sock:
                sock.settimeout(.2)
                return sock.connect_ex((HOST, port)) == 0

        browser = launch(playwright, engine)
        stack.callback(browser.close)
        errors = []

        def local_only(route):
            if route.request.url.startswith(url + "/"):
                route.continue_()
            else:
                errors.append("已阻止外部请求")
                route.abort()

        def new_page(width):
            context = browser.new_context(base_url=url, ignore_https_errors=True, locale="zh-CN",
                                          reduced_motion="reduce", viewport={"width": width, "height": 850})
            context.set_default_timeout(10000)
            context.route("**/*", local_only)
            context.on("weberror", lambda event: errors.append(str(event.error)))
            return context.new_page()

        wait_for("控制器未启动", ready)
        admin = new_page(1440)
        admin.goto("/admin#commerce")
        admin.fill("#password", password)
        admin.click("#login [type=submit]")
        expect(admin.locator("#commerce")).to_be_visible()
        target = install_node(stack, admin, home, args.node_binary or args.binary, url)
        admin.reload(wait_until="networkidle")
        owner = prepare(admin, password)

        def portal(email, width):
            page = new_page(width)
            page.goto("/portal", wait_until="networkidle")
            page.fill("#portal-login [name=email]", email)
            page.fill("#portal-login [name=password]", password)
            page.click("#portal-login [type=submit]")
            expect(page.locator("#portal-login")).to_have_count(0)
            return page

        user, other = portal(OWNER, 375), portal(OTHER, 1152)
        endpoint = renewals(admin, user, other, owner)
        print("PASS", engine, "续费授权、加量、签到幂等、手动续期与撤权、旧购买/停用/赠送确认", flush=True)
        metered(admin, user, other, owner, target)
        echo(endpoint, 32)
        session_changes(user, other, owner)
        assert not errors, errors
        print("PASS", engine, "按量授权、双向流量、日账单、账户隔离、终止与会话切换", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, default=Path("bin/hopaxis"), help="本机 HopAxis 二进制文件")
    parser.add_argument("--node-binary", type=Path, help="可选，指定不同版本的 Node")
    parser.add_argument("--browser", choices=("both", "chromium", "webkit"), default="both")
    options = parser.parse_args()
    with sync_playwright() as pw:
        for name in (["chromium", "webkit"] if options.browser == "both" else [options.browser]):
            exercise(pw, name, options)
