#!/usr/bin/env python3
"""Exercise the real console's saved defaults without contacting any remote host."""
import re
from playwright.sync_api import expect
from isolated_next import run, LOOP, port

ADVERTISED = 'https://gateway.test:9800'
FIXED = 'https://[2001:db8::5]:9800'


def exercise(lab):
    page, loc, field = lab.page, lab.loc, lab.field
    lab.commit(dict(nodes=[dict(id="edge", name="试用节点", address=LOOP, bind=LOOP, pool=str(port()))]))
    before = lab.call()
    assert before["controller"] == ADVERTISED
    assert lab.call("node-packages")["capabilities"]["cache"]

    def check_width():
        assert page.evaluate("""() => [...document.querySelectorAll('html,main,dialog[open],.sheet-body,.join-address')]
          .every(el=>el.scrollWidth<=el.clientWidth+1)""")

    def end():
        page.keyboard.press("Escape")
        expect(loc("#sheet")).to_be_hidden()

    def settings():
        lab.visit("settings")
        lab.button("join-address")
        expect(field("joinMode")).to_be_visible()

    settings()
    expect(field("joinMode")).to_have_value("auto")
    expect(loc("#join-auto-info")).to_contain_text(ADVERTISED)
    field("joinMode").select_option("fixed")
    for invalid in ("https://localhost:9800", "https://127.0.0.1:9800", "https://[::1]",
                    "http://host.test", "https://host.test/path", "https://x:y@host.test"):
        field("joinOrigin").fill(invalid)
        lab.submit()
        expect(loc("#sheet-error")).to_be_visible()
        assert lab.call("installation-address")["revision"] == 0
    field("joinOrigin").fill(FIXED + "/")
    check_width()
    lab.submit()
    expect(loc("#sheet")).to_be_hidden()
    assert lab.call("installation-address")["origin"] == FIXED
    page.reload(wait_until="networkidle")
    settings()
    expect(field("joinOrigin")).to_have_value(FIXED)
    lab.shot("join-address-settings")
    end()

    for width in (1360, 320):
        page.set_viewport_size(dict(width=width, height=760))
        lab.visit("maintenance")
        lab.button("enroll", "edge")
        summary = loc("#sheet .join-address summary")
        expect(summary).to_contain_text(FIXED)
        expect(field("manager")).to_have_value(FIXED)
        expect(field("manager")).to_be_hidden()
        check_width()
        lab.shot(f"join-address-{width}")
        summary.click()
        field("manager").fill("https://this-node.test:9860")
        expect(loc("#join-linux")).to_have_value(re.compile(r"--controller 'https://this-node.test:9860'"))
        expect(summary).to_contain_text("本次指定")
        check_width()
        loc("#sheet [data-address-reset]").click()
        expect(field("manager")).to_have_value(FIXED)
        expect(field("manager")).to_be_hidden()
        end()
        if not loc(".maintenance-work details").evaluate("el=>el.open"):
            loc(".maintenance-work details summary").click()
        lab.button("discovery-open")
        expect(summary).to_contain_text(FIXED)
        expect(field("manager")).to_be_hidden()
        check_width()
        end()
        assert lab.call("installation-address")["revision"] == 1

    settings()
    field("joinMode").select_option("auto")
    lab.submit()
    expect(loc("#sheet")).to_be_hidden()
    lab.visit("maintenance")
    lab.button("enroll", "edge")
    expect(field("manager")).to_have_value(ADVERTISED)
    expect(loc("#sheet .join-address summary")).to_contain_text("控制器公开地址")
    end()
    after = lab.call()
    for key in ("controller", "revision", "fingerprint", "catalog"):
        assert before[key] == after[key]
    assert not lab.errors, lab.errors
    lab.evidence("join-address", dict(automatic=True, fixed=True, temporary=True, bulk=True,
                                     reset=True, widths=[1360, 320]))


if __name__ == "__main__":
    run(exercise, {"HOPAXIS_MIRROR_ONLY": "1", "HOPAXIS_ADVERTISE": ADVERTISED})
