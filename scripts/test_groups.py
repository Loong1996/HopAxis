#!/usr/bin/env python3
"""Exercise resource groups and ordered GOST path editing with in-memory API replies."""
import argparse
import secrets
import socket
import tempfile
import time
from datetime import datetime, timezone
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

from test_modules import check_layout
from test_service_selection import CSP, ORIGIN, ROOT
from test_ui import launch, running, spare_port


def exercise(browser, width):
    page = browser.new_page(viewport={"width": width, "height": 800}, locale="zh-CN",
                            reduced_motion="reduce", service_workers="block")
    page.set_default_timeout(5000)
    errors, plans = [], []
    page.on("pageerror", lambda err: errors.append(str(err)))
    ids = list("abcdefghij")
    path = dict(hops=["c", "d"], hop_candidates=[[], ["e"]], mapping="")
    common = dict(entry_group="edge", driver="gost", protocol="tcp", allow=["127.0.0.1"])
    template = dict(id="t", name="双出口", group_path=path, exit_group="ex", carrier="mux-wss",
                    policy=dict(strategy="failover", exits=["x", "y"]),
                    paths=[dict(entry=i, **path) for i in "ab"], **common)
    catalog = dict(nodes=[dict(id=i, name="节点"+i, address="127.0.0."+str(j+1))
                          for j, i in enumerate(ids+["x", "y"])],
                   entry_groups=[dict(id="edge", name="华东", nodes=["a", "b"])],
                   exit_groups=[dict(id="ex", name="出口", nodes=["x", "y"])],
                   templates=[template, dict(id="v", name="逐项", paths=[dict(entry=i) for i in "ab"], **common)],
                   services=[dict(id="s", template_id="t", name="香港", port=20001, target="127.0.0.1:8765")])
    today = datetime.now(timezone.utc).date().isoformat()
    usage = [dict(day=today, role="entry", service_id="s", node_id="a", rx=1024, tx=2048, incomplete=True),
             dict(day=today, role="entry", service_id="unrelated", node_id="b", rx=1024, tx=1024),
             dict(day=today, role="transit", listener_id="exit", node_id="x", rx=1024, tx=0)]
    routes = [dict(service_id="s", entry=i, endpoint="127.0.0.1:20001", port=20001,
                   target="127.0.0.1:8765", exits=[dict(node_id="x", listener_id="exit", endpoint="127.0.0.4:80")],
                   listener_ids=[i, "exit"]) for i in "ab"]
    state = dict(version="dev", revision=7, catalog=catalog, usage=usage, plan=dict(routes=routes))

    def respond(route):
        if route.request.url == ORIGIN + "/api/v2/public/theme" and route.request.method == "GET":
            return route.fulfill(json={})
        req = route.request
        key = urlsplit(req.url).path
        if req.url.startswith(ORIGIN+"/"):
            if key == "/":
                return route.fulfill(path=ROOT / "index.html", headers={"Content-Security-Policy": CSP})
            if key.startswith("/assets/") and (ROOT / key[1:]).is_file():
                return route.fulfill(path=ROOT / key[1:])
            if key == "/api/v2/state":
                return route.fulfill(json=state)
            if key == "/api/v2/dns":
                if width <= 400:
                    return route.fulfill(status=404, json={"error": "已禁用"})
                return route.fulfill(json=dict(rules=[dict(rule=dict(entry_group="edge", name="@", zone="example.test", family="A"))]))
            if key == "/api/v2/plans" and req.method == "POST":
                assert req.post_data_json["revision"] == 7
                plans.append(req.post_data_json["catalog"])
                return route.fulfill(json=dict(id="p", plan=dict(changes=["更新资源目录"])))
            if key == "/api/v2/plans/p/apply" and req.method == "POST":
                state["catalog"] = plans[-1]
                return route.fulfill(json=dict(job=dict(id="job", status="succeeded")))
        errors.append(req.url)
        return route.abort()

    page.route("**/*", respond)
    loc = page.locator

    def click(selector):
        loc(selector).click()
        expect(loc("body.busy")).to_have_count(0)

    def field(name):
        return loc("#sheet [name="+name+"]")

    def submit():
        click("#sheet [type=submit]")

    def preview():
        submit()
        expect(loc("#sheet-title")).to_have_text("变更预览")
        check_layout(page)
        return plans[-1]

    def close():
        click("#sheet [data-do=close]")

    def back():
        click("#sheet [data-do=back]")

    page.goto(ORIGIN+"/#groups", wait_until="networkidle")
    expect(loc(".group-info")).to_contain_text("≥ 3 KiB")
    expect(loc(".group-info")).to_contain_text("2 个模板 · 1 条线路")
    check_layout(page)
    click("[data-do=group-new]")
    field("name").fill("测试组")
    field("group_node").select_option("c")
    field("group_node").select_option("f")
    click("#group-order [data-do=group-up]")
    assert preview()["entry_groups"][-1]["nodes"] == ["f", "c"]
    submit()
    expect(loc(".group-line")).to_have_count(2)
    click(".group-line:last-of-type [data-do=group-delete]")
    expect(loc("#sheet")).to_contain_text("将删除入口组")
    assert len(plans[-1]["entry_groups"]) == 1
    submit()
    click("[data-do=group-delete]")
    expect(loc("#sheet-title")).to_contain_text("解除模板引用")
    close()
    click("[data-do=group-edit]")
    field("group_node").select_option("f")
    submit()
    expect(loc("#sheet-error")).to_contain_text("逐项")
    expect(field("member_mode")).to_have_count(2)
    field("member_mode").last.select_option("custom")
    click("#group-required [data-do=add-hop]")
    field("hop").select_option("h")
    draft = preview()
    assert draft["templates"][1]["paths"][-1]["hops"] == ["h"]
    assert draft["templates"][0]["group_path"] == path
    expect(loc("#sheet")).to_contain_text("节点f")
    back()
    expect(field("hop")).to_have_value("h")
    field("member_mode").first.select_option("custom")
    field("hop_candidate").select_option("j")
    draft = preview()
    assert draft["templates"][0]["paths"][-1]["hop_candidates"] == [[], ["j"]]
    assert draft["templates"][0]["group_path"] == path
    close()
    click(".actions [data-do=group-show]")
    expect(loc("#sheet")).to_contain_text("香港")
    if width > 400:
        expect(loc("#group-dns")).to_contain_text("example.test")
    else:
        expect(loc("#group-dns")).to_have_count(0)
    click("[data-do=edit-templates][data-id=t]")
    check_layout(page)
    field("name").fill("双出口改名")
    edited = preview()["templates"][0]
    for key in ("entry_group", "exit_group", "group_path", "paths", "carrier", "policy"):
        assert edited[key] == template[key], (key, edited)
    expect(loc(".group-review")).to_contain_text("备选 节点e")
    back()
    field("entry_group").select_option("")
    field("exit_group").select_option("")
    edited = preview()["templates"][0]
    assert not any(k in edited for k in ("entry_group", "exit_group", "group_path"))
    assert edited["paths"] == template["paths"] and edited["policy"] == template["policy"]
    back()
    field("policy_strategy").select_option("")
    submit()
    expect(loc("#sheet-error")).to_contain_text("固定出口不能设备选")
    close()

    click("[data-do=group-reuse]")
    expect(field("entry_group")).to_have_value("edge")
    field("name").fill("固定多跳")
    field("driver").select_option("gost")
    field("allow").fill("127.0.0.1")
    submit()
    expect(loc("#sheet-error")).to_contain_text("逐一指定路径")
    field("group_default").select_option("path")
    field("carrier").select_option("wss")
    submit()
    expect(loc("#sheet-error")).to_contain_text("承载")
    for node in "cd":
        click(".group-default [data-do=add-hop]")
        field("hop").last.select_option(node)
    expect(loc(".group-default [data-do=add-candidate]:visible")).to_have_count(1)
    click(".group-default [data-do=add-candidate]:visible")
    field("hop_candidate").select_option("e")
    field("member_mode").first.select_option("custom")
    loc(".member-path [name=hop_candidate]").select_option("g")
    created = preview()["templates"][-1]
    assert "policy" not in created and created["carrier"] == "wss"
    assert "entry" not in created["group_path"] and created["group_path"]["hop_candidates"] == [["e"]]
    assert len(created["paths"]) == 1 and created["paths"][0]["hop_candidates"] == [["g"]]
    back()
    check_layout(page)
    field("hop_candidate").first.select_option("d")
    submit()
    expect(loc("#sheet-error")).to_contain_text("重复")
    field("hop_candidate").first.select_option("e")
    field("driver").select_option("native")
    submit()
    expect(loc("#sheet-error")).to_contain_text("正向 GOST")
    field("driver").select_option("gost")
    click(".group-default [data-do=add-hop]")
    loc(".group-default [name=hop]").last.select_option("i")
    for depth, choices in [(0, "f"), (1, "gh")]:
        hop = loc(".group-default .hop-row").nth(depth)
        for choice in choices:
            hop.locator("[data-do=add-candidate]").click()
            hop.locator("[name=hop_candidate]").last.select_option(choice)
    expect(loc(".group-default .group-hint")).to_contain_text("9 条")
    submit()
    expect(loc("#sheet-error")).to_contain_text("组合超过 8 条")
    close()

    click("[data-do=group-kind][data-id=exit_groups]")
    expect(loc(".group-info")).to_contain_text("1 KiB")
    click("[data-do=group-reuse]")
    field("name").fill("候选出口")
    field("entry").select_option("a")
    field("allow").fill("127.0.0.1")
    submit()
    expect(loc("#sheet-error")).to_contain_text("明确选择出口策略")
    field("policy_strategy").select_option("round_robin")
    created = preview()["templates"][-1]
    assert created["exit_group"] == "ex" and created["policy"]["exits"] == ["x", "y"]
    close()
    click("[data-do=group-edit]")
    click("[data-do=group-down]")
    draft = preview()
    assert draft["exit_groups"][0]["nodes"] == draft["templates"][0]["policy"]["exits"] == ["y", "x"]
    close()

    page.goto(ORIGIN+"/#routes")
    click("[data-do=new-services]:visible")
    field("target").fill("127.0.0.1:8080")
    click("#sheet summary:has-text('多落地')")
    field("target_strategy").select_option("random")
    field("other_targets").fill("127.0.0.1:8000")
    assert preview()["services"][-1]["targets"]["strategy"] == "random"
    back()
    field("template_id").select_option("")
    field("entry_group").select_option("edge")
    field("group_default").select_option("path")
    field("allow").fill("127.0.0.1")
    draft = preview()
    assert draft["templates"][-1]["entry_group"] == "edge"
    assert draft["services"][-1]["template_id"] == draft["templates"][-1]["id"]
    assert not errors, errors
    page.close()
    print(f"PASS groups at {width}px")


def loopback(browser, binary):
    # Commit only metadata. Preview a service without applying or starting any Node.
    port = spare_port(socket.AF_INET)
    address = f"127.0.0.1:{port}"
    origin = "https://" + address
    password = secrets.token_urlsafe(24)
    with tempfile.TemporaryDirectory(prefix="groups-") as root, running(binary, [
        "controller", "--listen", address, "--data", root
    ], HOPAXIS_ADMIN_PASSWORD=password) as server:
        for _ in range(120):
            assert server.poll() is None
            try:
                with socket.create_connection(("127.0.0.1", port), timeout=.2):
                    break
            except OSError:
                time.sleep(.05)
        else:
            raise AssertionError("controller did not start")
        page = browser.new_page(ignore_https_errors=True, locale="zh-CN", service_workers="block",
                                reduced_motion="reduce")
        page.set_default_timeout(6000)
        page.route("**/*", lambda r: r.continue_() if r.request.url.startswith(origin+"/") else r.abort())
        errors = []
        page.on("pageerror", lambda err: errors.append(str(err)))
        api = origin+"/api/v2/"

        def post(path, body):
            response = page.request.post(api+path, data=body)
            assert response.ok, response.text()
            return response.json()

        def snapshot():
            return page.request.get(api+"state").json()["catalog"]

        post("login", {"password": password})
        nodes = [dict(id=i, name="节点"+i, address="127.0.0."+str(j+1), pool="21000-21099")
                 for j, i in enumerate("abcdef")]
        p = post("plans", {"revision": 0, "catalog": {"nodes": nodes}})
        assert post("plans/"+p["id"]+"/apply", {})["job"]["status"] == "succeeded"
        page.goto(origin+"/admin#groups", wait_until="networkidle")
        loc = page.locator

        def commit():
            loc("#sheet [type=submit]").click()
            expect(loc("#sheet-title")).to_have_text("变更预览")
            loc("#sheet [type=submit]").click()
            expect(loc("#sheet[open],body.busy")).to_have_count(0)

        loc("[data-do=group-new]").first.click()
        loc("[name=name]").fill("入口集合")
        for node in "ab":
            loc("[name=group_node]").select_option(node)
        commit()
        group = snapshot()["entry_groups"][0]
        assert group["nodes"] == ["a", "b"]
        loc("[data-do=group-reuse]").click()
        loc("[name=name]").fill("固定出口和候选中转")
        loc("[name=driver]").select_option("gost")
        loc("[name=carrier]").select_option("mux-tls")
        loc("[name=group_default]").select_option("path")
        for node in "cd":
            loc("[data-do=add-hop]").click()
            loc("[name=hop]").last.select_option(node)
        loc("[data-do=add-candidate]:visible").click()
        loc("[name=hop_candidate]").select_option("e")
        loc("[name=allow]").fill("127.0.0.1")
        commit()
        loc("[data-do=group-edit]").click()
        loc("[name=group_node]").select_option("f")
        commit()
        t = snapshot()["templates"][0]
        assert t["entry_group"] == group["id"] and t["carrier"] == "mux-tls"
        assert [p["entry"] for p in t["paths"]] == ["a", "b", "f"]
        assert all(p["hops"] == ["c", "d"] and p["hop_candidates"] == [["e"]] for p in t["paths"])
        page.goto(origin+"/admin#templates")
        loc("[data-do=use-template]").click()
        loc("[name=target]").fill("127.0.0.1:8080")
        loc("#sheet summary:has-text('多落地')").click()
        loc("[name=target_strategy]").select_option("failover")
        loc("[name=other_targets]").fill("127.0.0.1:8081")
        with page.expect_response(api+"plans") as result:
            loc("#sheet [type=submit]").click()
        assert result.value.ok, result.value.text()
        plan = result.value.json()["plan"]
        assert len(plan["routes"]) == 3 and all(len(r["relay_paths"]) == 1 for r in plan["routes"])
        expect(loc("#sheet-title")).to_have_text("变更预览")
        expect(loc("#sheet")).to_contain_text("备用中转路径")
        assert not snapshot()["services"] and not errors, errors
        page.close()
        print("PASS loopback metadata apply, expanded paths and standby multi-target preview")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browser", choices=("chromium", "webkit"), default="chromium")
    parser.add_argument("--binary", help="Also verify a disposable local controller's preview and apply APIs")
    args = parser.parse_args()
    with sync_playwright() as pw:
        browser = launch(pw, args.browser)
        try:
            if args.binary:
                loopback(browser, args.binary)
            for viewport in (1280, 360):
                exercise(browser, viewport)
        finally:
            browser.close()
