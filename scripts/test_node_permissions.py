"""Node permission summary in the actual controller and two unprivileged local nodes."""
from playwright.sync_api import expect

from isolated_next import run, LOOP, eventually


def exercise(lab):
    lab.commit(dict(nodes=[dict(id=k, address=LOOP) for k in ("default", "limited")]))
    lab.node("default")
    lab.node("limited", HOPAXIS_ALLOW_BBR="0", HOPAXIS_ALLOW_SUPPORT="0",
             HOPAXIS_KERNEL_ACTIONS="install", HOPAXIS_ALLOW_UPDATES="0",
             HOPAXIS_ALLOW_MANAGEMENT_RELAYS="0")
    lab.ready()

    def flags():
        return {n["id"]: [v for v in n["drivers"] if v.startswith("node-auth-")] for n in lab.call()["nodes"]}

    eventually(lambda: all(flags().values()), "node permission summaries")
    report = flags()
    assert report["default"] == ["node-auth-v1-" + "1"*15], report
    assert report["limited"] == ["node-auth-v1-001111111001000"], report
    lab.visit("resources")
    page = lab.page
    expect(lab.loc("main")).not_to_contain_text("node-auth-v1-")
    expect(lab.loc("main")).not_to_contain_text("host-net-v1-")
    for key in ("default", "limited"):
        lab.button("inspect-nodes", key)
        traffic = lab.loc("#sheet [data-traffic-card]")
        expect(traffic.locator(".mt-queue")).to_be_visible()
        header = lab.loc("#node-permissions summary")
        header.click()
        expect(lab.loc("#node-permissions dt")).to_have_count(15)
        for locale in ("zh-CN", "en"):
            page.evaluate("async lang=>(await import('/assets/i18n.js')).setLanguage(lang)", locale)
            en = locale == "en"
            expect(header).to_have_text("Node permissions" if en else "节点功能授权")
            expect(lab.loc("#node-permissions .muted")).to_have_count(7 if key=="limited" else 0)
            expect(lab.loc("#node-permissions dt").first).to_have_text("Redacted diagnostics" if en else "脱敏诊断包")
            for width in (1360, 390, 320):
                page.set_viewport_size(dict(width=width,height=800))
                overflow = lab.loc("#sheet .sheet-body").evaluate("el=>el.scrollWidth-el.clientWidth")
                assert overflow <= 2, (width, overflow)
                fit = traffic.evaluate("""el=>[el.scrollHeight-el.clientHeight,
                  el.getBoundingClientRect().bottom-document.querySelector('#node-permissions').getBoundingClientRect().top]""")
                assert max(fit) <= 2, (key, locale, width, fit)
        lab.shot("permissions-"+key)
        lab.button("close")
    lab.evidence("permissions", dict(default=15, limited=8, widths=[1360,390,320]))


if __name__=="__main__":
    run(exercise, {"HOPAXIS_MIRROR_ONLY":"1"})
