#!/usr/bin/env python3
"""Check navigation in an isolated full controller, then publish Xboard to it."""
import secrets

from playwright.sync_api import expect
from isolated_next import LOOP, port, run


def dns_onboarding(lab):
    # Real local profile storage, only test values. Never submit a record
    # or enable scheduled synchronization in this test.
    loc = lab.loc
    writes = []
    lab.page.on("request", lambda r: writes.append(r.url) if r.method != "GET" and "/api/v2/dns" in r.url else None)
    expect(loc('[data-do=new-dns]')).to_have_count(0)
    expect(loc('[data-do=dns-profiles]')).to_have_count(0)

    def save_profile(name, proceed):
        lab.button("dns-start")
        expect(lab.field("provider").locator('option[value=webhook]')).to_have_count(0)
        expect(loc('#sheet [type=submit]')).to_have_text("保存并填写记录" if proceed else "确认并保存")
        lab.field("profile_name").fill(name)
        lab.field("provider").select_option("cloudflare")
        lab.field("secret").fill("example-offline-token")
        lab.submit()
        assert "example-offline-token" not in str(lab.call("dns"))

    save_profile("first", False)
    expect(loc("#sheet")).to_be_hidden()
    expect(loc("#dns-list [data-do=new-nodes]")).to_be_visible()
    expect(loc('[data-do=new-dns]')).to_have_count(0)
    lab.button("dns-profiles")
    lab.button("edit-dns-profile", "panel/first")
    expect(lab.field("secret")).to_have_value("")
    lab.field("secret").fill("example-offline-replacement")
    lab.submit()
    expect(loc("#sheet")).to_be_hidden()
    expect(loc("#toast.visible.problem")).to_have_count(0)
    version = lab.call("dns")["profile_revision"]
    lab.call("dns/profiles", dict(name="first", version=version, delete=True, confirm=True))
    lab.commit(dict(nodes=[dict(id="test", name="本地", address=LOOP, bind=LOOP, pool=str(port()))]))
    lab.page.set_viewport_size({"width": 390, "height": 844})
    lab.page.reload(wait_until="networkidle")
    save_profile("second", True)
    expect(lab.field("profile")).to_have_value("panel/second")
    expect(lab.field("enabled")).not_to_be_checked()
    expect(lab.field("zone")).to_have_value("")
    expect(lab.field("record")).to_have_value("@")
    lab.page.keyboard.press("Escape")
    expect(loc("#sheet")).to_be_hidden()
    expect(loc('[data-do=new-dns]')).to_be_visible()
    assert not lab.call("dns").get("rules")
    assert writes == [lab.api + "dns/profiles"] * 3, writes


def exercise(lab):
    page, loc = lab.page, lab.loc
    pages = ("apps", "features", "market", "plugins", "themes")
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
    expect(loc(".hub-tabs button")).to_have_count(5)

    def activate(key, marker):
        loc(f'.hub-tabs [data-id="{key}"]').click()
        expect(page).to_have_url(lab.origin + "/admin#" + key)
        expect(loc(marker).first).to_be_visible()
        expect(loc(".hub-tabs [aria-current=page]")).to_have_attribute("data-id", key)
        expect(rail.locator("[aria-current=page]")).to_have_attribute("data-id", "apps")

    activate("features", "#ability-scope")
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
    for term, key in [("失联保护", "management-traffic"), ("分波升级", "maintenance"),
                      ("Ｃｌｏｕｄｆｌａｒｅ", "dns"), ("ＤＤＮＳ", "dns"), ("主备 HA", "database")]:
        search.fill(term)
        expect(results).to_have_count(1)
        expect(results).to_have_attribute("data-id", key)
        search.press("ArrowDown")
        expect(results).to_be_focused()
        results.press("ArrowUp")
        expect(search).to_be_focused()
        search.press("Escape")
        expect(search).to_have_value("")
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
    expect(page).to_have_url(lab.origin + "/admin#more")
    expect(search).to_be_focused()
    destinations = loc(".feature-groups [data-id]").evaluate_all("rows=>rows.map(e=>e.dataset.id)")
    assert len(set(destinations)) == len(destinations)
    assert set(pages) <= set(destinations)
    capture("features")

    # A refreshed state should preserve a search and its selection. A deep
    # link reached from search should only open its own group in a long rail.
    search.fill("分波升级")
    search.evaluate("el=>el.setSelectionRange(1,3)")
    page.evaluate("async()=>{const {render}=await import('/assets/console.js');render(true)}")
    expect(search).to_be_focused()
    assert search.evaluate("el=>[el.selectionStart, el.selectionEnd]") == [1, 3]
    expect(search).to_have_value("分波升级")
    search.press("ArrowUp")
    expect(results).to_be_focused()
    results.press("Enter")
    expect(loc(".maintenance-work")).to_be_visible()
    expect(rail.locator(".menu-toggle[aria-expanded=true]")).to_have_count(1)
    expect(rail.locator("[data-id=maintenance]")).to_be_visible()
    lab.visit("dns")
    expect(loc("[data-do=dns-start]")).to_be_visible()
    expect(rail.locator(".menu-toggle[aria-expanded=true]")).to_have_count(1)
    expect(rail.locator("[data-id=dns]")).to_be_visible()
    dns_onboarding(lab)

    # Use a real customer login, with the unread count supplied locally.
    creds = dict(email="navigation@local.test", password=secrets.token_urlsafe(22))
    lab.call("commerce/accounts", creds)
    customer = lab.new_page(320)
    lab.call("portal/login", creds, page=customer)
    payload = lab.call("portal/state", page=customer)
    payload["customer_notices"] = {**(payload.get("customer_notices") or {}), "unread": 3}
    customer.route("**/api/v2/portal/state", lambda route: route.fulfill(json=payload))
    customer.goto(lab.origin + "/portal", wait_until="networkidle")
    expect(customer.locator(".portal-start [data-do=browse]")).to_have_count(0)
    menu = customer.locator("#theme-menu")
    back = customer.locator(".portal-heading [data-do=portal-menu]")
    expect(back).to_be_hidden()
    # Simulate a lengthy list while exercising the real shell's scrolling.
    customer.locator("#portal-content").evaluate("el=>el.style.minHeight='2500px'")
    customer.evaluate("scrollTo(0, document.documentElement.scrollHeight)")
    expect(menu).to_be_in_viewport()
    menu.click()
    expect(customer.locator("#portal-nav")).to_be_in_viewport()
    customer.locator("#portal-group-bell").press("Escape")
    expect(menu).to_be_focused()
    expect(menu).to_have_attribute("aria-expanded", "false")
    customer.locator("#portal-content").evaluate("el=>el.style.minHeight=''")
    customer.set_viewport_size({"width": 720, "height": 350})
    expect(back).to_be_visible()
    back.click()
    expect(menu).to_have_attribute("aria-expanded", "true")
    menu.click()
    customer.set_viewport_size({"width": 320, "height": 760})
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
                                    history=True, keyboard=True, unread=True, dns=True))


if __name__ == "__main__":
    run(exercise, {"HOPAXIS_MIRROR_ONLY": "1"})
