#!/usr/bin/env python3
"""Verify exit policies on a closed browser fixture using the planner's public route shape."""
import argparse
import json
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

from test_service_selection import CSP, ORIGIN, ROOT
from test_ui import launch


def exercise(browser):
    hosts = {n: dict(id=n, enrolled=True, online=True) for n in ["gz", "sz", "x", "y"]}
    hosts["y"]["online"] = False
    hosts["gz"]["exits"] = [
        dict(service_id="multi", listener_id="gz-first", branch=1, latency_ms=43),
        dict(service_id="rev", listener_id="stale", connected=True),
        dict(service_id="rev", listener_id="gz-secondary", connected=False),
    ]
    dest = "dst.example:443"
    services, templates, routes = [], [], []
    for sid, strategy, entries, exits, port in [
        ("multi", "failover", ["gz", "sz"], ["x", "y"], 12345),
        ("rev", "reverse", ["gz"], ["x"], 12456)
    ]:
        services.append(dict(id=sid, name=sid, template_id=sid, port=port, target=dest))
        templates.append(dict(id=sid, name=sid, policy=dict(strategy=strategy, exits=exits),
                              driver="gost", protocol="both", paths=[dict(entry=i) for i in entries]))
        for entry in entries:
            if strategy == "reverse":
                branches = [dict(node_id="x", endpoint="carrier.example:20123", listener_id="connector")]
            else:
                branches = [dict(node_id="x", endpoint="common.example:20345", listener_id="common"),
                            dict(node_id="y", endpoint=entry+"-ix.example:20456", listener_id="alternate")]
            listener_id = entry + ("-first" if strategy == "failover" else "-secondary")
            routes.append(dict(service_id=sid, entry=entry, port=port, target=dest,
                               endpoint=entry+".example:"+str(port), exits=branches,
                               via=[branches[0]["endpoint"]], listener_ids=[listener_id, branches[0]["listener_id"]]))
    data = dict(version="dev", revision=12, nodes=list(hosts.values()), plan=dict(routes=routes),
                history=[dict(revision=10, created_at="2026-01-01T00:00:00Z", actor="test")],
                catalog=dict(services=services, templates=templates,
                             nodes=[dict(id=n, name="Node "+n, address=n+".example") for n in hosts]))
    page = browser.new_page(viewport={"width": 1420, "height": 970}, locale="zh-CN",
                            reduced_motion="reduce", service_workers="block")
    page.set_default_timeout(5000)
    errors = []
    page.on("pageerror", lambda err: errors.append(str(err)))

    def respond(route):
        if route.request.url == ORIGIN + "/api/v2/public/theme" and route.request.method == "GET":
            return route.fulfill(json={})
        url = route.request.url
        path = urlsplit(url).path
        if url.startswith(ORIGIN+"/"):
            if path == "/":
                return route.fulfill(path=ROOT / "index.html", headers={"Content-Security-Policy": CSP})
            if path.startswith("/assets/") and (ROOT / path[1:]).is_file():
                return route.fulfill(path=ROOT / path[1:])
            if path == "/api/v2/history/10/preview":
                listeners = [dict(id="common", port=20345, node_id="x"),
                             dict(id="alternate", port=20456, node_id="y"),
                             dict(id="connector", port=0, node_id="x", strategy="reverse-exit")]
                return route.fulfill(json=dict(id="preview", plan=dict(routes=routes, listeners=listeners,
                                                                        changes=["恢复旧配置"])))
            if path == "/api/v2/state":
                return route.fulfill(json=data)
        errors.append(path)
        return route.abort()

    page.route("**/*", respond)
    page.goto(ORIGIN)
    loc = page.locator

    def click(selector):
        loc(selector).click()
        expect(loc("body.busy")).to_have_count(0)

    def health(value):
        expect(loc(".service-heading .status")).to_have_text(value)

    def refresh():
        click("[data-do=refresh]:visible")

    health("部分出口离线")
    expect(loc(".service .notice")).to_contain_text("Node y")
    expect(loc(".lane>span")).to_have_text(["入口", "候选出口", "落地"])
    expect(loc(".station.transit")).to_have_count(3)
    expect(loc(".shared")).to_have_count(1)
    links = json.loads(loc(".topology").get_attribute("data-links"))
    # Two entries share one endpoint but access the alternate via different addresses.
    assert {tuple(v) for v in links} == {(0, 2), (0, 3), (1, 2), (1, 4), (2, 5), (3, 5), (4, 5)}
    expect(loc(".route-line .chain")).to_have_count(4)
    expect(loc(".route-line [data-do=copy-address]")).to_have_count(2)
    expect(loc(".service .details").first).to_contain_text("上次连接 Node y · 43 ms")
    loc("#search").fill("sz-ix.example:20456")
    expect(loc(".service-item")).to_have_count(1)
    click("[data-do=batch]")
    expect(loc("#batch-rows [data-item]")).to_have_count(1)
    click("#sheet [data-do=close]")
    loc("#search").fill("")
    hosts["x"]["online"] = False
    refresh()
    health("出口离线")
    hosts["x"]["online"] = hosts["y"]["online"] = True
    hosts["x"]["error"] = "test"
    refresh()
    health("部分出口异常")
    hosts["x"]["error"] = ""
    refresh()
    health("已启用")
    loc("#search").fill("20123")
    health("等待回连")
    expect(loc(".lane>span")).to_have_text(["入口", "反向出口", "落地"])
    expect(loc(".station.transit small")).to_have_text("主动回连")
    expect(loc(".route-line .chain").first).not_to_contain_text("20123")
    expect(loc(".route-line .chain").last).to_contain_text("入口承载")
    expect(loc(".route-line .chain").last).to_contain_text("carrier.example:20123")
    hosts["gz"]["exits"][2]["connected"] = True
    refresh()
    health("已启用")
    page.set_viewport_size({"width": 360, "height": 844})
    click(".service-item")
    expect(loc(".route-line .chain").last).to_be_visible()
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")
    click(".tab-bar [data-id=activity]")
    click(".activity [data-id=history]")
    click("[data-do=rollback]")
    expect(loc("#sheet .route-line")).to_have_count(3)
    expect(loc("#sheet .route-line .chain")).to_have_count(6)
    expect(loc("#sheet .details")).to_contain_text("Node y · 20456")
    expect(loc("#sheet .details")).to_contain_text("Node x · 仅出站")
    expect(loc("#sheet .route-line").last).to_contain_text("入口承载")
    assert page.evaluate("document.querySelector('.sheet-body').scrollWidth <= innerWidth")
    assert not errors, errors
    page.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="both")
    choice = parser.parse_args().browser
    with sync_playwright() as pw:
        for name in (["chromium", "webkit"] if choice == "both" else [choice]):
            b = launch(pw, name)
            try:
                exercise(b)
                print(f"PASS {name}: multi-exit topology, search, degraded/failed exits and reverse carrier")
            finally:
                b.close()
