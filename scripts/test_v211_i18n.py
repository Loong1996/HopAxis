#!/usr/bin/env python3
"""Check 2.11 admin labels, read-only previews and business text boundaries."""
import re

from playwright.sync_api import expect
from isolated_next import LOOP, port, run


def exercise(lab):
    page, loc = lab.page, lab.loc
    name = "升级预检"
    command = "hopaxis update # 功能开关"
    han = re.compile("[一-鿿]")
    lab.commit(dict(nodes=[dict(id="entry", name=name, address=LOOP, bind=LOOP, pool=str(port()))]))
    lab.node("entry")
    lab.ready()

    def language(code):
        page.evaluate("async code => (await import('/assets/i18n.js')).setLanguage(code)", code)
        expect(loc("html")).to_have_attribute("lang", code)

    def fits(label):
        overflow = page.evaluate("""() => [...document.querySelectorAll(
            'html,.hub-tabs,.ability-row,.ability-bar,.sheet-body,.sheet-foot'
        )].filter(el=>el.clientWidth && el.scrollWidth > el.clientWidth+1)
           .map(el=>[el.className,el.clientWidth,el.scrollWidth])""")
        assert not overflow, (label, overflow)
        if lab.out and lab.engine == "chromium":
            lab.out.mkdir(parents=True, exist_ok=True)
            page.screenshot(path=lab.out / (label+".png"), caret="initial")

    def close():
        page.keyboard.press("Escape")
        expect(loc("#sheet")).to_be_hidden()

    lab.visit("features")
    expect(loc(".ability-row")).to_have_count(22)
    scope = loc("#ability-scope")
    before = lab.call("features")
    for language_code, label in (("en", "Features"), ("zh-CN", "功能开关"), ("en", "Features")):
        language(language_code)
        expect(loc(".hub-tabs [aria-current=page]")).to_have_text(label)
        expect(loc("#ability-scope option[value=entry]")).to_have_text(name+" · entry")
    for width in (1440, 390, 320):
        page.set_viewport_size({"width": width, "height": 844})
        fits("features-en-"+str(width))
        expect(loc(".hub-tabs")).not_to_contain_text(han)
        expect(loc(".ability-grid")).not_to_contain_text(han)
        expect(loc(".ability-more")).not_to_contain_text(han)
    scope.select_option("entry")
    expect(loc(".ability-grid")).not_to_contain_text(han)
    lab.button("feature-toggle", "bbr")
    expect(loc(".ability-row[data-id=bbr]")).to_have_attribute("aria-checked", "false")
    expect(loc("#info-bbr-persist")).to_have_text("Enable the parent feature first")
    lab.button("feature-save")
    expect(loc("#sheet-title")).to_have_text("Review feature settings")
    expect(loc("#sheet h3")).to_contain_text(name)
    expect(loc("#sheet .notice")).not_to_contain_text(han)
    expect(loc("#sheet .check")).not_to_contain_text(han)
    for field in loc("#sheet .field").all():
        expect(field).not_to_contain_text(han)
    fits("review-en-320")
    close()
    lab.button("feature-discard")
    assert lab.call("features") == before

    lab.visit("maintenance")
    page.route("**/api/v2/maintenance/preflight/entry", lambda r: r.fulfill(json={
        "state": "noexec", "version":"v2.10.0", "command":command, "targets": []
    }))
    lab.button("check-upgrade", "entry")
    expect(loc("#sheet-title")).to_have_text("Upgrade check")
    expect(loc("#sheet .details dd").first).to_have_text(name)
    expect(loc("#sheet .notice").first).to_contain_text("noexec")
    expect(loc("#sheet .notice").first).not_to_contain_text(han)
    expect(loc("#sheet .sheet-body h3")).to_have_text("Native systemd repair")
    expect(loc("#repair-node-script")).to_have_value(command)
    fits("preflight-en-320")
    page.evaluate("async () => (await import('/assets/sheet.js')).report(new Error('功能开关'))")
    expect(loc("#sheet-error")).to_have_text("功能开关")
    language("zh-CN")
    expect(loc("#sheet-title")).to_have_text(name)
    language("en")
    expect(loc("#sheet-error")).to_have_text("功能开关")
    expect(loc("#repair-node-script")).to_have_value(command)
    close()
    lab.visit("bot-hub")
    expect(loc("#bot-hub summary").filter(has_text="Callback paths")).to_have_count(2)
    expect(loc('#bot-hub [data-do=settings-edit]').filter(has_text="Connection credentials")).to_have_count(2)
    lab.button("bot-edit")
    expect(loc("#sheet .hx-bot-grid")).not_to_contain_text(han)
    close()

    # Only complete UI messages are translated. Embedded addresses and names
    # remain byte-for-byte unchanged, even when the name itself is a label.
    labels = page.evaluate("""async () => {
      const {t} = await import('/assets/i18n.js')
      const {packageProgress} = await import('/assets/update-delivery.js')
      const {speedBudget} = await import('/assets/observe-speed.js')
      const node = document.createElement('div')
      const sources = ['local','cache','mirror','panel','panel-fill','github','previous','host']
      const {mountRegion, emptyRegion} = await import('/assets/react-root.js')
      mountRegion(node, sources.map(source=>packageProgress({status:'pending',download:{
        source,phase:'check',arch:'amd64',fallback:'panel'
      }})))
      document.body.append(node)
      await new Promise(done=>requestAnimationFrame(()=>done(true)))
      const names = [...node.querySelectorAll('.node-delivery')].map(el=>el.textContent)
      node.remove()
      mountRegion(node, speedBudget({budget:'1 MiB',edges:[{from:'entry',to:'entry',auto:true}]}))
      const budget=node.textContent
      emptyRegion(node)
      return {names,budget,ports:t('已核验相邻端口 19801 → 10999'),
        route:t('我已获授权管理 entry → ix。允许在版本 28 上向下一跳 [2001:db8::c]:10999 所在的主机运行一次 MTR 路由报告。允许使用 ICMP 或在当前 TCP 端口做限跳握手。报告可能包含内部 IP。'),
        literal:t('记录 已核验相邻端口 19801 → 10999')}
    }""")
    assert len(labels["names"]) == 8
    assert all("Previous source did not finish" in n and "Panel cache" in n and not han.search(n)
               for n in labels["names"]), labels
    assert "升级预检 → 升级预检" in labels["budget"] and "prefer verified ports" in labels["budget"], labels
    assert labels["ports"] == "Verified adjacent ports 19801 → 10999"
    assert not han.search(labels["route"]) and "[2001:db8::c]:10999" in labels["route"], labels
    assert labels["literal"] == "记录 已核验相邻端口 19801 → 10999"

    visitor = lab.new_page(320)
    visitor.goto(lab.origin + "/", wait_until="networkidle")
    expect(visitor.locator("#portal-login")).to_be_visible()
    visitor.evaluate("async () => (await import('/assets/i18n.js')).setLanguage('en')")
    expect(visitor.locator("#portal-login h1")).not_to_contain_text(han)
    visitor.close()
    print(lab.engine, "PASS v2.11 bilingual settings, safety prompts, sources, CLI, bots and portal")


if __name__ == "__main__":
    run(exercise, {"HOPAXIS_MIRROR_ONLY":"1"})
