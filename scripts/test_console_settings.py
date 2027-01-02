#!/usr/bin/env python3
"""Real React hub, isolated control plane, synthetic credentials and no remote calls."""
import json
import secrets
from playwright.sync_api import expect
from isolated_next import run


def exercise(lab):
    page, loc = lab.page, lab.loc
    lab.visit("features")
    expect(loc("#ability-scope")).to_be_visible()
    expect(loc(".ability-row")).to_have_count(22)
    result = lab.call("console-settings")
    keys = {d["id"] for d in result["items"]}
    assert {"federation", "telegram", "discord", "bot-portal", "db-profiles",
            "panel-access", "panel-ca", "developer", "captcha", "payout", "dns-webhooks",
            "catalogs", "theme-links", "ssh", "recovery", "updates-source", "package-mirrors"} <= keys
    search = loc("#settings-search")

    def show(tab):
        loc(f'.config-tabs [data-section="{tab}"]').click()
        expect(search).to_have_value("")

    def fits():
        assert page.evaluate("""() => [document.documentElement,...document.querySelectorAll(
          '#feature-switches,.setting-item,.config-tabs,.sheet-body,.config-row,.config-toolbar'
        )].every(el => !el.clientWidth || el.scrollWidth <= el.clientWidth+1)""")

    def cancel():
        page.keyboard.press("Escape")
        expect(loc("#sheet")).not_to_be_visible()

    def apply():
        assert loc('#sheet [name=password]').count() == 0
        loc('#sheet [name=confirm]').check()
        lab.submit()
        expect(loc("#sheet")).not_to_be_visible()

    def field(key):
        return loc(f'#sheet [data-config-field="{key}"]')

    def section(key):
        lab.button("settings-edit", key)
        expect(loc(f'#sheet [data-config="{key}"]')).to_be_visible()

    # The directory is a single authority for every registered service. Lists
    # in the browser must not silently omit modules added by a future release.
    for width in (1440, 320, 390):
        page.set_viewport_size({"width":width,"height":850})
        found = set()
        for tab in ("apps","access","messages","extensions","host","nodes"):
            show(tab)
            fits()
            if tab=="apps":
                expect(loc("[data-application]").first).to_be_visible()
            if tab=="host":
                expect(loc(".setting-grid [data-do=host-settings]")).to_be_visible()
            if tab=="messages":
                lab.shot("settings-"+str(width))
            visible = loc('.configuration [data-do=settings-edit]').evaluate_all("els=>els.map(e=>e.dataset.id)")
            if width == 320:
                for ident in visible:
                    section(ident)
                    fits()
                    cancel()
            found.update(visible)
        assert keys <= found, keys-found

    # A reused environment name should take the user straight to the right
    # role and field in the offline deployment editor, including in English.
    page.evaluate("""async () => (await import('/assets/i18n.js')).setLanguage('en')""")
    search.fill("HOPAXIS_ALLOW_OFFICIAL_PACKAGES")
    lab.button("host-settings")
    expect(lab.field("host_role")).to_have_value("controller")
    expect(loc("#deploy-ALLOW_OFFICIAL_PACKAGES")).to_be_visible()
    fits()
    cancel()
    show("access")
    section("captcha")
    expect(loc("#sheet-title")).to_have_text("Cap verification")
    expect(loc("#sheet .config-row")).to_contain_text("Cap site URL")
    fits()
    cancel()
    page.evaluate("""async () => (await import('/assets/i18n.js')).setLanguage('zh-CN')""")
    show("nodes")

    # Scope toggles survive section switches and a search. They never
    # implicitly save or change the controller's defaults.
    lab.button("feature-toggle","bbr")
    show("apps")
    show("nodes")
    expect(loc('[data-do=feature-toggle][data-id=bbr]')).to_have_attribute("aria-checked","false")
    show("apps")
    # Installing or switching an app updates its status in place. A separate
    # pending node draft and the user's selected section must survive it.
    assistant = loc('[data-application=assistant] [role=switch]')
    for before, after in (("true", "false"), ("false", "true")):
        expect(assistant).to_have_attribute("aria-checked", before)
        assistant.click()
        lab.submit()
        expect(assistant).to_be_visible()
        expect(assistant).to_have_attribute("aria-checked", after)
        expect(loc('[data-section=apps]')).to_have_attribute("aria-current", "page")
    show("nodes")
    expect(loc('[data-do=feature-toggle][data-id=bbr]')).to_have_attribute("aria-checked","false")
    lab.button("feature-discard")
    assert not lab.call("features")["disabled"]
    search.fill("HOPAXIS_AI_ENDPOINT")
    lab.button("assistant-settings")
    expect(loc("#sheet")).not_to_contain_text("HOPAXIS_AI_ENDPOINT")
    expect(loc("[data-do=assistant-model-new]")).to_be_visible()
    expect(loc("[data-do=assistant-mcp-policy]")).to_be_visible()
    fits()
    cancel()
    show("apps")
    for button in ("biz-settings","access-settings","payment-edit","notice-edit","sb-config","sources-configure"):
        show("access" if button=="access-settings" else "messages" if button=="notice-edit" else "apps")
        lab.button(button)
        expect(loc("#sheet")).to_be_visible()
        cancel()

    show("access")
    section("captcha")
    endpoint = "https://captcha.example.org/test/"
    token = secrets.token_hex(20)
    field("endpoint").fill(endpoint)
    field("secret").fill(token)
    apply()
    status = lab.call("console-settings/captcha")
    assert status["kept"]==[{"secret":True}] and token not in json.dumps(status)
    page.reload(wait_until="networkidle")
    show("access")
    section("captcha")
    expect(field("endpoint")).to_have_value(endpoint)
    expect(field("secret")).to_have_value("")
    assert token not in page.content()
    field("endpoint").fill("https://other.example.org/site/")
    expect(field("secret")).to_have_attribute("required","")
    loc("#sheet button").filter(has_text="还原面板设置").click()
    expect(loc("#sheet-title")).to_have_text("还原面板设置")
    page.keyboard.press("Escape")
    expect(field("endpoint")).to_have_value("https://other.example.org/site/")
    field("endpoint").fill(endpoint)
    apply()
    section("captcha")
    loc("#sheet button").filter(has_text="还原面板设置").click()
    apply()
    assert not lab.call("console-settings/captcha")["configured"]

    section("dns-webhooks")
    field("name").fill("回环演示")
    field("method").select_option("PUT")
    field("endpoint").fill("https://dns.example.org/hook/test")
    field("token").fill(token)
    apply()
    profiles = lab.call("dns")["profiles"]
    assert profiles.get("webhook/回环演示") == "webhook"
    assert token not in json.dumps(lab.call("console-settings/dns-webhooks"))

    search.fill("HOPAXIS_UPDATE_INDEX")
    section("updates-source")
    field("url").fill("https://releases.example.org/index.json")
    apply()
    assert lab.call("updates")["index"]=="index"
    show("extensions")
    section("package-mirrors")
    field("url").fill("https://pkg.example.org/releases")
    loc("#sheet button").filter(has_text="再添加一项").click()
    field("url").last.fill("https://backup.example.org/releases")
    loc("#sheet [data-config-row]").first.locator("button").click()
    expect(field("url")).to_have_value("https://backup.example.org/releases")
    apply()
    assert any(m["url"]=="https://backup.example.org/releases" for m in lab.call("node-packages")["sources"])
    assert lab.secret not in page.content() and token not in page.content()
    lab.evidence("console-settings", {"categories":6, "providers":len(keys), "masked":True,
                  "nested_draft":True, "widths":[1440,320,390], "index":"custom", "mirror_entries":1})


if __name__=="__main__":
    run(exercise,{"HOPAXIS_MIRROR_ONLY":"1","HOPAXIS_AUTO_CHECK":"0"})
