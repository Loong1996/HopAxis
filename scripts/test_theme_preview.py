#!/usr/bin/env python3
"""Default appearance and isolated previews on a fresh loopback controller."""
from playwright.sync_api import expect
from isolated_next import run


def exercise(lab):
    p, loc = lab.page, lab.loc
    requests = []
    p.on("request", lambda req: requests.append((req.method, req.url.removeprefix(lab.origin))))
    p.on("console", lambda m: lab.errors.append(m.text) if "Content Security Policy" in m.text else None)

    def fit(tab, shot=""):
        tab.evaluate("()=>document.fonts.ready.then(()=>new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(()=>r(true)))))")
        spill = tab.evaluate("""() => [...document.querySelectorAll(
          'html, #login, #portal-login, #theme-demo, .theme-viewer-top, .theme-screen-control, dialog[open] .sheet-body, dialog[open] .sheet-foot'
        )].filter(e=>e.clientWidth&&e.scrollWidth>e.clientWidth+1).map(e=>[e.id||e.className,e.clientWidth,e.scrollWidth])""")
        assert not spill, (shot, tab.viewport_size, spill)
        if lab.out and lab.engine == "chromium" and shot:
            lab.out.mkdir(parents=True, exist_ok=True)
            tab.screenshot(path=lab.out / (shot+".png"), caret="initial")

    def layout(tab, value=None):
        if value:
            expect(tab.locator("html")).to_have_attribute("data-theme-layout", value)
        else:
            expect(tab.locator("html[data-theme-layout]")).to_have_count(0)
        assert not tab.locator(".ql-mobile-theme,.ql-appearance,.ql-map,.ql-caption").count()

    def preview(css, skin="qinglan", mode="false"):
        iframe = loc("#theme-demo iframe")
        expect(iframe).to_be_visible()
        expect(iframe).to_have_attribute("sandbox", "allow-same-origin")
        frame = p.frame_locator("#theme-demo iframe")
        expect(frame.locator(css).first).to_be_visible()
        expect(frame.locator("html")).to_have_attribute("data-theme-layout", skin)
        expect(frame.locator("html")).to_have_attribute("data-dark", mode)
        expect(frame.locator("script,form,input,a,iframe")).to_have_count(0)
        expect(frame.locator("body")).to_have_css("overflow", "hidden")
        assert iframe.evaluate("f => f.contentDocument.URL==='about:blank'")
        return frame

    def escape():
        p.keyboard.press("Escape")
        expect(loc("#sheet")).to_be_hidden()

    # First-time sign-in uses a local vector. The full scene loads after login.
    for path, name in (("/admin", "admin"), ("/", "portal"), ("/portal", "portal-alias")):
        tab = lab.new_page()
        seen = []
        tab.on("request", lambda req: seen.append(req.url.removeprefix(lab.origin)))
        tab.goto(lab.origin+path, wait_until="networkidle")
        layout(tab)
        expect(tab.locator("#login" if path=="/admin" else "#portal-login")).to_be_visible()
        assert "/assets/qinglan.png" not in seen and "/assets/qinglan-mist.svg" not in seen and "/assets/logo.svg" in seen, name
        fit(tab, name+"-default")
        tab.emulate_media(color_scheme="dark")
        tab.set_viewport_size({"width": 320, "height": 720})
        expect(tab.locator("html")).to_have_attribute("data-dark", "true")
        fit(tab, name+"-default-dark-320")
        tab.close()

    p.goto(lab.origin+"/admin#themes", wait_until="networkidle")
    layout(p)
    expect(loc(".theme-current")).to_contain_text("默认主题")
    snapshot = lab.call("themes")
    assert snapshot["default_theme"] == "classic" and not snapshot["active"] and not snapshot["installed"]
    requests.clear()
    lab.button("theme-preview","qinglan")
    preview(".stage-grid")
    fit(p,"preview-console")
    loc("[data-stage=dark]").click()
    for key, target in (("login","#login"),("portal","#portal-content"),("pay",".pay-pricing"),("status",".sb-public")):
        lab.field("destination").select_option(key)
        preview(target,mode="true")
        fit(p,"preview-"+key+"-dark")
    loc("[data-stage=phone]").click()
    lab.field("destination").select_option("console")
    frame = preview(".compact-header","qinglan","true")
    expect(frame.locator(".side-panel")).to_be_hidden()
    fit(p,"preview-console-phone")
    escape()
    for theme in ("xboard","tide","lucent"):
        lab.button("theme-preview",theme)
        preview(".stage-grid", "xboard" if theme=="xboard" else "classic")
        fit(p,"preview-"+theme)
        escape()
    assert not [entry for entry in requests if entry[0]!="GET"], requests
    assert snapshot == lab.call("themes")

    lab.button("theme-install","xboard")
    lab.button("theme-preview","xboard")
    loc("#sheet [data-do=theme-publish]").click()
    expect(lab.field("layout")).to_have_value("xboard")
    lab.field("brand").fill("山海节点")
    lab.field("login").fill("渡口点灯")
    lab.field("destination").select_option("login")
    expect(preview("#login","xboard").locator("#login h1")).to_have_text("山海节点")
    lab.button("theme-expand")
    preview("#login","xboard")
    p.keyboard.press("Escape")
    expect(lab.field("brand")).to_have_value("山海节点")
    expect(lab.field("destination")).to_have_value("login")
    expect(preview("#login","xboard").locator("#login p")).to_have_text("渡口点灯")
    escape()
    assert lab.call("public/theme")=={}
    lab.button("theme-publish","xboard")
    lab.submit()
    layout(p,"xboard")
    p.reload(wait_until="networkidle")
    layout(p,"xboard")
    expect(loc(".theme-current")).to_contain_text("Xboard")
    chosen = lab.call("public/theme")
    p.set_viewport_size({"width":320,"height":740})
    p.evaluate("async()=> (await import('/assets/i18n.js')).setLanguage('en')")
    lab.button("theme-preview","qinglan")
    expect(loc("#sheet-title")).to_have_text("Theme preview")
    expect(loc("[data-stage=phone]")).to_have_attribute("aria-pressed","true")
    preview(".ql-overview")
    fit(p,"preview-ferry-320-en")
    loc("[data-stage=desktop]").click()
    fit(p,"preview-ferry-desktop-on-phone")
    escape()
    layout(p,"xboard")
    assert chosen == lab.call("public/theme")
    p.set_viewport_size({"width":1440,"height":900})
    lab.button("theme-reset")
    lab.submit()
    layout(p)
    assert lab.call("public/theme")=={}
    assert "xboard" in lab.call("themes")["installed"]

    # Existing explicit browser selections take priority over the default.
    p.evaluate("()=>localStorage.setItem('hopaxis-color','violet')")
    p.reload(wait_until="networkidle")
    expect(loc("html")).to_have_attribute("data-brand-color","violet")
    assert loc("html").get_attribute("data-theme-layout") is None
    expect(loc("link[data-theme-sheet=qinglan]")).to_have_count(0)
    lab.button("theme-library")
    loc('#language-picker [value=site]').check()
    loc("#language-picker [type=submit]").click()
    layout(p)
    assert "xboard" in lab.call("themes")["installed"]
    print(lab.engine, "PASS defaults, 5 sandbox pages, responsive preview, draft, publish, local override and restore")


if __name__ == "__main__":
    run(exercise, {"HOPAXIS_MIRROR_ONLY":"1"})
