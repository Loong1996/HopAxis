#!/usr/bin/env python3
"""Compare the route list and batch picker with local, deterministic API replies."""
import argparse
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

from test_ui import launch, menu_item


ROOT = Path(__file__).resolve().parents[1] / "internal/dashboard"
ORIGIN = "https://127.0.0.1:19810"
CSP = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'"


def fixture():
    routes, services = [], []
    for sid, name, template, port, effective in [
        ("fixed", "固定", "direct", 1001, 1001),
        ("mapped", "商家", "ix", 3333, 3333),
        ("auto", "自动", "direct", 0, 5555),
        ("cs-first", "包月", "direct", 0, 8888),
        ("offline", "离线", "other", 2222, 2222),
        ("disabled", "停止", "direct", 0, None),
        ("cs-second", "到期", "direct", 0, None),
    ]:
        item = dict(id=sid, name=name, template_id=template, port=port,
                    target="origin.test:443", disabled=not effective)
        if sid.startswith("cs-"):
            item["owner"] = "portal-buyer"
        if sid in ("cs-first", "fixed"):
            item["groups"] = ["甲"]
        services.append(item)
        if effective:
            entry = "b" if template == "other" else "a"
            routes.append(dict(service_id=sid, entry=entry, port=effective,
                               endpoint=f"{entry}.test:{effective}", target=item["target"],
                               via=["ix.test:6789"] if template == "ix" else []))
    return dict(
        revision=1, version="dev",
        catalog=dict(
            nodes=[dict(id=n, address=n+".test", name=n) for n in ("a", "b")],
            services=services,
            templates=[dict(id=k, name=k, driver="native", protocol="both", paths=[path])
                       for k, path in [("direct", {"entry": "a"}), ("other", {"entry": "b"}),
                                       ("ix", {"entry": "a", "mapping": "m"})]],
            mappings=[dict(id="m", name="Provider", endpoint="ix.test:6789")],
        ),
        nodes=[dict(id="a", online=True, enrolled=True), dict(id="b", online=False, enrolled=True)],
        plan=dict(routes=routes),
    )


def exercise(browser):
    state = fixture()
    errors, previews = [], []
    page = browser.new_page(viewport={"width": 1360, "height": 900}, locale="zh-CN",
                            reduced_motion="reduce", service_workers="block")
    page.set_default_timeout(5000)
    page.on("pageerror", lambda exc: errors.append(str(exc)))

    def respond(route):
        if route.request.url == ORIGIN + "/api/v2/public/theme" and route.request.method == "GET":
            return route.fulfill(json={})
        url = route.request.url
        path = urlsplit(url).path
        if not url.startswith(ORIGIN + "/"):
            errors.append(url)
            return route.abort()
        if path == "/":
            return route.fulfill(path=ROOT / "index.html", headers={"Content-Security-Policy": CSP})
        if path.startswith("/assets/") and (ROOT / path[1:]).is_file():
            return route.fulfill(path=ROOT / path[1:])
        if path == "/api/v2/state":
            return route.fulfill(json=state)
        if path == "/api/v2/commerce/state":
            return route.fulfill(json={"subscriptions": [], "orders": []})
        if path == "/api/v2/plans":
            previews.append(route.request.post_data_json["catalog"]["services"])
            return route.fulfill(json={"id": "test", "plan": {"changes": ["删除线路"]}})
        errors.append(path)
        return route.abort()

    page.route("**/*", respond)
    loc = page.locator

    def click(selector):
        loc(selector).click()
        expect(loc("body.busy")).to_have_count(0)

    def open_picker():
        click('[data-do=batch]')
        return loc('#batch-rows [data-item]').evaluate_all('els => els.map(el=>el.dataset.item)')

    def close():
        click('#sheet [data-do=close]')

    page.add_init_script("""Object.defineProperty(navigator,'clipboard',{
      value:{writeText:async text=>{window.copied=text}}
    })""")
    page.goto(ORIGIN)
    click('[data-do=route-view][data-id=list]')
    expect(loc('.copy-port[data-id="b.test:2222"]')).to_have_count(0)
    click('.copy-port[data-id="a.test:5555"]')
    assert page.evaluate("window.copied") == "a.test:5555"
    loc("#search").fill("0")
    expect(loc(".route-table .open-line")).to_have_text(["固定"])
    assert open_picker() == ["fixed"]
    click('[data-batch=all]')
    expect(loc("#batch-count")).to_have_text("已选 1 条")
    loc("#batch [name=operation]").select_option("delete")
    click("#sheet button[type=submit]")
    assert previews == [state["catalog"]["services"][1:]]
    close()

    for query, ids in [("UDP Provider 6789", ["mapped"]), ("5555", ["auto"]), ("未命中", [])]:
        loc("#search").fill(query)
        expect(loc(".route-table .open-line")).to_have_count(len(ids))
        assert open_picker() == ids
        if not ids:
            expect(loc("[data-batch=all]")).to_be_disabled()
            expect(loc("#batch-page")).to_be_disabled()
        close()
    loc("#search").fill("")
    click('[data-do=route-filter][data-id=attention]')
    assert open_picker() == ["offline"]
    close()
    click('[data-do=route-filter][data-id=all]')
    for _ in range(2):
        click('[data-do=route-sort][data-id=port]')
        expected = loc(".route-table .open-line").evaluate_all('els => els.map(el=>el.dataset.id)')
        assert open_picker() == expected[:5]
        click('[data-batch=next]')
        assert loc("#batch-rows [data-item]").evaluate_all('els => els.map(el=>el.dataset.item)') == expected[5:]
        close()

    expect(loc('.route-table [data-do=biz-subscriptions]')).to_have_count(2)
    expect(loc('.route-table [data-do=edit-services]')).to_have_count(5)
    open_picker()
    click('[data-batch=all]')
    expect(loc("#batch-count")).to_have_text("已选 5 条")
    expect(loc("#batch-protected")).to_contain_text("2 条订阅线路")
    click('[data-batch=clear]')
    loc("[name=filterGroup]").select_option("g甲")
    click('#batch-page')
    expect(loc("#batch-count")).to_have_text("已选 1 条")
    expect(loc('#batch-page')).to_be_checked()
    expect(loc('[data-item=cs-first]')).to_be_disabled()
    expect(loc('[data-item=fixed]')).to_be_checked()
    click('[data-batch=clear]')
    loc("#batch [name=q]").fill("portal-buyer")
    expect(loc("#batch-page")).to_be_disabled()
    expect(loc("[data-batch=all]")).to_be_disabled()
    click('#batch-protected [data-do=biz-subscriptions]')
    expect(loc('#commerce [data-id=orders]')).to_have_attribute("aria-pressed", "true")
    expect(loc('#sheet')).not_to_be_visible()
    menu_item(page, "routes").click()
    expect(loc("body.busy")).to_have_count(0)
    page.set_viewport_size({"width": 390, "height": 810})
    expect(loc('.service-item[data-id=offline]+.quick-copy')).to_have_count(0)
    expect(loc('.service-item[data-id=disabled]+.quick-copy')).to_have_count(0)
    click('.service-item[data-id=fixed]+.quick-copy')
    assert page.evaluate("window.copied") == "a.test:1001"
    expect(loc('.service-item[data-id=cs-first]')).to_be_visible()
    click('.service-item[data-id=cs-first]')
    # An active subscription permits read-only diagnostics and subscription management only.
    assert sorted(loc('.service-actions button').evaluate_all("rows=>rows.map(row=>row.dataset.do)")) == [
        "biz-subscriptions", "route-health"]
    click('.service-actions [data-do=biz-subscriptions]')
    expect(loc('#commerce [data-id=orders]')).to_have_attribute("aria-pressed", "true")

    # An old selection or a caller bypassing disabled checkboxes cannot
    # build a destructive draft, copy or export the managed service.
    blocked = page.evaluate("""async catalog => {
        const {buildBatch, exportPayload} = await import('/assets/batch-data.js')
        const subscription = catalog.services.find(s=>s.id==='cs-first')
        const ops = ['edit','copy','restart','group','enable','pause','delete','add','export']
        return ops.filter(op=>{
          try {
            if (op==='export') exportPayload([subscription],'json',new Map())
            else buildBatch(catalog,[{id:subscription.id}],{op,text:JSON.stringify([subscription])},new Map())
          } catch(error) { return error.message.includes('订阅线路') }
          return false
        })
    }""", state["catalog"])
    assert len(blocked) == 9, blocked

    # Shortcuts must not choose an arbitrary path, or copy an unavailable
    # address from a stale but superficially healthy management snapshot.
    page.goto(ORIGIN + "/#routes")
    page.reload(wait_until="networkidle")
    active = loc('.service-item[data-id=fixed]+.quick-copy')
    expect(active).to_be_visible()
    expect(active).to_have_accessible_name("复制入口地址 a.test:1001")
    state["nodes"][0]["diverged"] = True
    page.reload(wait_until="networkidle")
    expect(loc('.service-item[data-id=fixed]')).to_contain_text("版本分歧")
    expect(active).to_have_count(0)
    state["nodes"][0]["diverged"] = False
    state["nodes"][1]["online"] = True
    state["catalog"]["templates"][0]["paths"].append(dict(entry="b"))
    state["plan"]["routes"].append(dict(service_id="fixed", entry="b", port=1001,
        endpoint="b.test:1001", target="origin.test:443"))
    page.reload(wait_until="networkidle")
    expect(loc('.service-item[data-id=fixed]')).to_contain_text("已启用")
    expect(active).to_have_count(0)
    expect(loc('.service-item[data-id=auto]+.quick-copy')).to_have_count(0)
    assert not errors, errors


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="both")
    args = parser.parse_args()
    with sync_playwright() as pw:
        for engine in (["chromium", "webkit"] if args.browser == "both" else [args.browser]):
            browser = launch(pw, engine)
            try:
                exercise(browser)
                print(f"PASS {engine}: shared filters, sort, assigned ports and subscription protection")
            finally:
                browser.close()
