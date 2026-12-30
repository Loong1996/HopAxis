#!/usr/bin/env python3
"""Check navigation in an isolated full controller, then publish Xboard to it."""
import secrets

from playwright.sync_api import expect
from isolated_next import run


def exercise(lab):
    page, loc = lab.page, lab.loc
    pages = ("apps", "market", "plugins", "themes")
    failures = []
    page.on("response", lambda r: failures.append((r.status, r.url)) if r.status >= 400 else None)
    # Lightweight installations can locate the theme switch from the
    # catalog without requesting an unavailable theme endpoint or enabling it.
    lab.call("apps", dict(action="disable", id="themes", revision=lab.call("apps")["revision"]))
    lab.visit("market")
    expect(loc(".hub-tabs [data-id=themes]")).to_have_count(0)
    lab.button("apps-locate", "themes")
    expect(loc("#apps-search")).to_have_value("themes")
    expect(loc(".app-row")).to_have_count(1)
    expect(loc(".app-row [data-do=apps-enable]")).to_be_visible()
    assert lab.call("apps")["status"]["themes"] == "disabled"
    lab.button("apps-enable", "themes")
    lab.submit()
    expect(loc(".hub-tabs [data-id=themes]")).to_be_visible()
    loc("#apps-search").fill("")
    lab.visit("routes")
    page.reload(wait_until="networkidle")
    rail = loc(".sidebar")
    buttons = rail.locator(".nav-scroll [data-id]:visible")
    expect(rail.locator(".menu-toggle")).to_have_count(7)
    expect(buttons).to_have_count(6)
    expect(rail.locator("[data-id=apps]")).to_have_count(1)
    for key in pages[1:]:
        expect(rail.locator(f'[data-id="{key}"]')).to_have_count(0)

    def capture(name):
        if lab.out and lab.engine == "chromium":
            lab.out.mkdir(parents=True, exist_ok=True)
            # Capture the actual viewport so sticky headers are shown once.
            page.screenshot(path=lab.out / (name + ".png"), animations="disabled")

    def verify_disclosures(p):
        assert p.evaluate("""() => [...document.querySelectorAll('.menu-toggle')].every(btn=>{
          const body=document.getElementById(btn.getAttribute('aria-controls'))
          return body && body.hidden === (btn.getAttribute('aria-expanded')==='false')
        })""")
        assert p.evaluate("()=>document.documentElement.scrollWidth<=innerWidth+1")

    # The selected group opens by default. A manual choice survives polling.
    resources = rail.locator("#rail-stack")
    resources.press("Enter")
    expect(rail.locator("[data-id=resources]")).to_be_visible()
    expect(rail.locator("[data-id=routes]")).not_to_be_visible()
    lab.button("refresh")
    expect(resources).to_have_attribute("aria-expanded", "true")
    resources.press("Space")
    expect(buttons).to_have_count(0)
    verify_disclosures(page)
    rail.locator("[data-id=apps]").click()
    expect(loc("#apps-search")).to_be_visible()
    expect(loc(".hub-tabs button")).to_have_count(4)

    def activate(key, marker):
        loc(f'.hub-tabs [data-id="{key}"]').click()
        expect(page).to_have_url(lab.origin + "/#" + key)
        expect(loc(marker).first).to_be_visible()
        expect(loc(".hub-tabs [aria-current=page]")).to_have_attribute("data-id", key)
        expect(rail.locator("[aria-current=page]")).to_have_attribute("data-id", "apps")

    activate("market", ".market-row")
    lab.button("market-theme", "custom-harbor")
    expect(loc("#sheet .theme-meta")).to_contain_text("example")
    expect(loc("#sheet #theme-demo")).to_be_visible()
    page.keyboard.press("Escape")
    expect(loc("#sheet")).to_be_hidden()
    activate("plugins", "#plugin-query")
    page.go_back()
    expect(loc(".market-row").first).to_be_visible()
    activate("apps", "#apps-search")
    page.reload(wait_until="networkidle")
    expect(loc("#app-center")).to_be_visible()
    expect(loc("#module-market")).to_have_count(0)
    activate("themes", "#theme-market article")
    lab.button("theme-install", "xboard")
    lab.button("theme-publish", "xboard")
    lab.submit()
    expect(loc("html")).to_have_attribute("data-theme-layout", "xboard")
    activate("apps", "#apps-search")
    verify_disclosures(page)
    capture("app-center")

    # Each old label remains a single search result. Searching must not
    # permanently expand all the sections of the small-screen feature index.
    page.set_viewport_size({"width": 360, "height": 800})
    capture("app-phone")
    loc(".tab-bar [data-id=more]").click()
    results = loc(".feature-groups .module-link:visible")
    expect(results).to_have_count(0)
    search = loc("#feature-search")
    for old, key in [("主题市场", "themes"), ("插件商店", "plugins"), ("应用市场", "market")]:
        search.fill(old)
        expect(results).to_have_count(1)
        expect(results).to_have_attribute("data-id", key)
        verify_disclosures(page)
        search.fill("")
        expect(results).to_have_count(0)
    search.fill("Xboard")
    search.press("Enter")
    expect(loc("#theme-market article").first).to_be_visible()
    verify_disclosures(page)
    page.set_viewport_size({"width": 1360, "height": 920})
    # WebKit may throttle the History API after many rapid mobile visits.
    page.evaluate("""() => {
      const push=history.pushState
      history.pushState=function(){
        history.pushState=push
        throw new DOMException('busy','SecurityError')
      }
    }""")
    page.keyboard.press("Control+k")
    expect(page).to_have_url(lab.origin + "/#more")
    expect(search).to_be_focused()
    destinations = loc(".feature-groups [data-id]").evaluate_all("rows=>rows.map(e=>e.dataset.id)")
    assert len(set(destinations)) == len(destinations)
    assert set(pages) <= set(destinations)
    capture("features")

    # Use a real customer login, with the unread count supplied locally.
    creds = dict(email="navigation@local.test", password=secrets.token_urlsafe(22))
    lab.call("commerce/accounts", creds)
    customer = lab.new_page(320)
    lab.call("portal/login", creds, page=customer)
    payload = lab.call("portal/state", page=customer)
    payload["customer_notices"] = {**(payload.get("customer_notices") or {}), "unread": 3}
    customer.route("**/api/v2/portal/state", lambda route: route.fulfill(json=payload))
    customer.goto(lab.origin + "/portal", wait_until="networkidle")
    menu = customer.locator("#theme-menu")
    menu.click()
    notice = customer.locator("#portal-group-bell")
    expect(notice.locator(".fold-badge")).to_have_text("3")
    notice.press("Enter")
    expect(menu).to_have_attribute("aria-expanded", "true")
    expect(notice.locator(".fold-badge")).to_be_hidden()
    expect(customer.locator("#portal-nav [data-id=notices] .portal-count")).to_have_text("3")
    verify_disclosures(customer)
    customer.locator("#portal-nav [data-id=notices]").click()
    expect(menu).to_have_attribute("aria-expanded", "false")
    expect(customer.locator("#portal-content")).to_have_attribute("data-section", "notices")
    assert not failures and not lab.errors, (failures, lab.errors)
    lab.evidence("navigation", dict(groups=7, destinations=len(destinations), hub=pages,
                                    history=True, keyboard=True, unread=True))


if __name__ == "__main__":
    run(exercise, {"HOPAXIS_MIRROR_ONLY": "1"})
