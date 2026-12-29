#!/usr/bin/env python3
"""Exercise the dashboard with 10,000 routes and intercepted, in-memory HTTP responses."""
import argparse
import re
from datetime import datetime, timezone
from statistics import median
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

from test_service_selection import CSP, ORIGIN, ROOT
from test_ui import launch


def fixture(total=10_000):
    day = datetime.now(timezone.utc).date().isoformat()
    hosts = ["entry", "ix1", "ix2", "exit"]
    templates = [
        dict(id="fixed", name="固定模板", driver="gost", protocol="both", meter="entry",
             paths=[dict(entry="entry", hops=["ix1", "ix2"])]),
        dict(id="reverse", name="反向模板", driver="gost", protocol="tcp", meter="entry",
             paths=[dict(entry="entry")], policy=dict(strategy="reverse", exits=["exit"])),
    ]
    protected = {1: ("cs-1", "portal-client"), 2: ("ss-2", "selfservice-client"),
                 3: ("bill-3", "metered-client")}
    services, routes, usage, limits, exits = [], [], [], [], []
    for index in range(1, total + 1):
        sid, owner = protected.get(index, (f"s{index}", "operator"))
        port = 30001 - index
        target = f"dst-{index:05d}.example:443"
        reverse = index % 2 == 0
        disabled = index == 9999
        services.append(dict(id=sid, name=f"线路 {index:05d}", target=target, owner=owner,
                             disabled=disabled, port=port if disabled else 0, groups=["分组甲" if reverse else "分组乙"],
                             limits=dict(quota_bytes=2**30), template_id="reverse" if reverse else "fixed"))
        usage.append(dict(day=day, service_id=sid, rx=index * 1024, tx=0, role="entry"))
        if disabled:
            continue
        listener = f"entry-{index}"
        route = dict(service_id=sid, entry="entry", endpoint=f"edge.example:{port}", port=port,
                     target=target, listener_ids=[listener], via=["ix1.example:40001", "ix2.example:40002"])
        if reverse:
            route.update(via=["carrier.example:50000"],
                         exits=[dict(node_id="exit", listener_id=f"out-{index}", endpoint="carrier.example:50000")])
            exits.append(dict(service_id=sid, listener_id=listener, connected=index != 9998))
        routes.append(route)
        limits.append(dict(service_id=sid, used_bytes=index, paused="quota" if index == 9997 else ""))
    nodes = [dict(id=n, enrolled=True, online=True) for n in hosts]
    nodes[0].update(limits=dict(entries=limits), exits=exits)
    return dict(revision=1, version="test", nodes=nodes, usage=usage, plan=dict(routes=routes),
                catalog=dict(nodes=[dict(id=n, name=n, address=f"{n}.example") for n in hosts],
                             templates=templates, services=services))


def exercise(browser, engine):
    state = fixture()
    errors = []
    page = browser.new_page(viewport={"width": 1360, "height": 880}, locale="zh-CN",
                            reduced_motion="reduce", service_workers="block")
    page.set_default_timeout(10_000)
    page.on("pageerror", lambda exc: errors.append(str(exc)))
    page.on("console", lambda msg: errors.append(msg.text) if msg.type == "error" else None)

    def respond(route):
        if route.request.url == ORIGIN + "/api/v2/public/theme" and route.request.method == "GET":
            return route.fulfill(json={})
        url = route.request.url
        path = urlsplit(url).path
        if url.startswith(ORIGIN + "/") and route.request.method == "GET":
            if path == "/":
                return route.fulfill(path=ROOT / "index.html", headers={"Content-Security-Policy": CSP + "; form-action 'none'"})
            if path.startswith("/assets/") and (ROOT / path[1:]).is_file():
                return route.fulfill(path=ROOT / path[1:])
            if path == "/api/v2/state":
                return route.fulfill(json=state)
        errors.append(url)
        return route.abort()

    page.route("**/*", respond)
    page.goto(ORIGIN, wait_until="networkidle")
    loc = page.locator

    def click(selector):
        loc(selector).click()
        expect(loc("body.busy")).to_have_count(0, timeout=10_000)

    def jump(number):
        loc("#route-page").fill(str(number))
        loc("#route-page").press("Enter")
        expect(loc("#route-page")).to_have_value(str(number))

    def fits():
        assert page.evaluate("""() => {
            const nav = document.querySelector('.route-pages')
            return document.documentElement.scrollWidth <= innerWidth && nav.scrollWidth <= nav.clientWidth + 1
        }"""), page.viewport_size

    def search_timings(selector):
        # Flush layout after a real input event and the label observer. Check a
        # mix of broad and narrow matches, including the final service.
        times = page.evaluate("""async selector => {
            const field = document.querySelector('#search')
            const samples = []
            for (const query of ['模板','分组甲 TCP', 'dst-10000', 'UDP ix2', 'dst-09997', '线路', 'dst-10000', '']) {
                field.value = query
                const start = performance.now()
                field.dispatchEvent(new Event('input', {bubbles:true}))
                await Promise.resolve()
                const items = document.querySelectorAll(selector)
                if (!items.length || items.length>50 || !items[0].getBoundingClientRect().width) throw Error(query)
                if (query==='dst-10000' && (items.length!==1 || items[0].dataset.id!=='s10000')) throw Error(query)
                samples.push(performance.now()-start)
            }
            return samples
        }""", selector)
        print(f"{engine} {selector} input to layout (ms) median {median(times):.1f}, max {max(times):.1f}")
        assert max(times) < 1500

    expect(loc(".route-pages small")).to_contain_text("1–50 · 共 10000 条线路")
    expect(loc(".service-item")).to_have_count(50)
    expect(loc(".topology")).to_have_count(1)
    expect(loc(".station.transit")).to_have_count(2)
    expect(loc("[data-route-step=prev]")).to_be_disabled()
    fits()
    search_timings(".service-item")
    click("[data-route-step=next]")
    expect(loc(".service-item").first).to_have_attribute("data-id", "s101")
    click(".service-item[data-id=s191]")
    click("[data-do=refresh]:visible")
    expect(loc("#route-page")).to_have_value("2")
    expect(loc(".service-item[aria-current=true]")).to_have_attribute("data-id", "s191")
    loc("#route-size").select_option("25")
    expect(loc("#route-page")).to_have_value("4")
    expect(loc(".service-item")).to_have_count(25)
    expect(loc(".service-head h2")).to_have_text("线路 00191")
    loc("#route-size").select_option("50")
    click("[data-do=route-filter][data-id=attention]")
    expect(loc(".service-item strong")).to_have_text(["线路 09997", "线路 09998"])
    expect(loc(".service-item .status")).to_have_text(["额度已耗尽", "等待回连"])
    click("[data-do=route-filter][data-id=disabled]")
    expect(loc(".service-item strong")).to_have_text("线路 09999")
    click("[data-do=route-filter][data-id=all]")
    click("[data-do=route-view][data-id=list]")
    expect(loc(".route-table tbody tr")).to_have_count(50)
    expect(loc(".service-item,.topology")).to_have_count(0)
    search_timings(".open-line")
    click("[data-columns]")
    loc("[data-field=owner] input").check()
    click("#sheet [type=submit]")
    jump(200)
    expect(loc(".open-line").last).to_have_attribute("data-id", "s10000")
    expect(loc("td[data-column=owner]").last).to_have_text("operator")
    expect(loc("[data-route-step=next]")).to_be_disabled()
    click("[data-do=refresh]:visible")
    expect(loc("#route-page")).to_have_value("200")
    click("[data-do=route-sort][data-id=usage]")
    expect(loc("#route-page")).to_have_value("1")
    expect(loc(".open-line").first).to_have_attribute("data-id", "s10000")
    click("[data-do=route-sort][data-id=port]")
    expect(loc(".open-line").first).to_have_attribute("data-id", "s10000")
    click("[data-do=route-sort][data-id=port]")
    expect(loc(".open-line").first).to_have_attribute("data-id", "cs-1")
    expect(loc(".route-table [data-do=biz-subscriptions]")).to_have_count(1)
    expect(loc(".route-table [data-do=page][data-id=selfservice]")).to_have_count(1)
    expect(loc(".route-table [data-do=page][data-id=metered]")).to_have_count(1)
    click("[data-do=batch]")
    expect(loc("#batch-rows [data-item]:disabled")).to_have_count(3)
    click("[data-batch=all]")
    expect(loc("#batch-count")).to_have_text("已选 9997 条")
    click("[data-batch=next]")
    loc("#batch-page").uncheck()
    expect(loc("#batch-count")).to_have_text("已选 9992 条")
    loc("#batch [name=q]").fill("dst-10000")
    expect(loc("#batch-count")).to_have_text("已选 9992 条（筛选外 9991 条）")
    click("#sheet [data-do=close]")
    click("[data-do=route-sort][data-id=port]")
    click(".open-line[data-id=s10000]")
    expect(loc("#route-page")).to_have_value("200")
    expect(loc(".service-item[aria-current=true]")).to_have_attribute("data-id", "s10000")
    expect(loc(".service-heading .status")).to_have_text("已启用")
    expect(loc(".station.transit small")).to_have_text("主动回连")

    # A new response can reorder services or change live metrics without a
    # revision change. The selected ID must be followed across page boundaries.
    services = state["catalog"]["services"]
    services.insert(1, services.pop())
    services[1]["name"] = "移动后的线路"
    state["nodes"][0]["exits"][-1]["connected"] = False
    click("[data-do=refresh]:visible")
    expect(loc("#route-page")).to_have_value("101")
    expect(loc(".service-heading h2")).to_have_text("移动后的线路")
    expect(loc(".service-heading .status")).to_have_text("等待回连")
    loc("#search").fill("分组甲 反向 20001")
    expect(loc(".service-item")).to_have_count(1)
    expect(loc(".service-heading h2")).to_have_text("移动后的线路")
    loc("#search").fill("no-results")
    expect(loc(".no-matches")).to_be_visible()
    click("[data-do=clear-search]")
    expect(loc("#route-page")).to_have_value("1")
    page.set_viewport_size({"width": 320, "height": 790})
    fits()
    page.evaluate("async()=> (await import('/assets/i18n.js')).setLanguage('en')")
    expect(loc("#route-page")).to_have_accessible_name("Page number")
    expect(loc(".route-pages small")).to_contain_text("10000 routes")
    fits()
    page.evaluate("async()=> (await import('/assets/i18n.js')).setLanguage('zh-CN')")
    jump(200)
    click(".service-item[data-id=s9998]")
    expect(loc(".route-pages")).to_be_hidden()
    click("[data-do=back-to-list]")
    expect(loc("#route-page")).to_have_value("200")
    click(".service-item[data-id=s9998]")
    state = fixture(63)
    click("[data-do=refresh]:visible")
    expect(loc("#route-page")).to_have_value("2")
    expect(loc(".service-item")).to_have_count(13)
    expect(loc(".route-pages")).to_be_visible()
    # Replacing the active session must throw away the old account's view
    # and reset pagination, unlike an ordinary same-account data refresh.
    state["staff"] = dict(username="reader", version=1, permissions=["routes.read"])
    loc("[data-do=refresh]:visible").click()
    expect(loc("html")).to_have_class(re.compile(r".*staff-mode.*"))
    expect(loc("#route-page")).to_have_value("1")
    expect(loc(".service-item")).to_have_count(50)
    loc("#search").fill("selfservice-client")
    click(".service-item")
    expect(loc(".service-actions button:visible, .usage-link:visible, [data-do=batch]:visible")).to_have_count(0)
    assert not errors, errors
    page.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="both")
    args = parser.parse_args()
    with sync_playwright() as playwright:
        for name in (["chromium", "webkit"] if args.browser == "both" else [args.browser]):
            instance = launch(playwright, name)
            try:
                exercise(instance, name)
                print(f"PASS {name}: 10,000 routes, bounded DOM, search, paging, selection, refresh and permissions")
            finally:
                instance.close()
