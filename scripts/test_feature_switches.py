#!/usr/bin/env python3
"""Real TLS controller, local registered node and browser. No outside requests."""
from playwright.sync_api import expect
from isolated_next import LOOP, port, run


def exercise(lab):
    lab.commit(dict(nodes=[dict(id="entry", name="入口 A", address=LOOP, bind=LOOP, pool=str(port()))]))
    lab.node("entry")
    lab.ready()
    loc = lab.loc
    lab.visit("features")
    scope = loc("#ability-scope")
    expect(scope).to_be_visible()
    expect(loc(".ability-row")).to_have_count(22)
    expect(loc('.ability-row[aria-checked=true]')).to_have_count(22)
    switches = lambda key: loc(f'.ability-row[data-id="{key}"]')

    def commit():
        lab.button("feature-save")
        assert lab.field("password").count() == 0
        lab.field("confirm").check()
        lab.submit()
        expect(loc("#sheet")).to_be_hidden()

    for width in (1360, 320, 390):
        lab.page.set_viewport_size({"width": width, "height": 840})
        assert lab.page.evaluate("document.documentElement.scrollWidth<=innerWidth+1")
        assert loc('.hub-tabs button').count() == 5
        lab.shot("permissions-"+str(width))
    before = lab.call("features")
    lab.button("feature-toggle", "bbr")
    expect(scope).to_be_disabled()
    expect(switches("bbr")).to_have_attribute("aria-checked", "false")
    lab.button("feature-discard")
    assert lab.call("features") == before
    lab.button("feature-toggle", "support")
    lab.button("feature-toggle", "trace")
    commit()
    assert lab.call("features")["disabled"] == ["support", "trace"]
    lab.call("support-packs", {"action": "preview", "nodes": ["entry"]}, 403)
    scope.select_option("entry")
    expect(switches("trace")).to_be_disabled()
    lab.button("feature-toggle", "updates")
    commit()
    assert lab.call("features")["nodes"] == {"entry": ["updates"]}
    lab.call("maintenance/preflight/entry", code=403)
    lab.page.reload(wait_until="networkidle")
    scope.select_option("entry")
    expect(switches("updates")).to_have_attribute("aria-checked", "false")
    lab.button("feature-reset")
    commit()
    assert lab.call("features")["nodes"] == {}
    expect(switches("trace")).to_be_disabled()
    lab.call("maintenance/preflight/entry")
    scope.select_option("")
    lab.button("feature-reset")
    commit()
    v = lab.call("features")
    assert v["disabled"] == [] and v["nodes"] == {} and v["revision"] == 4
    lab.call("support-packs", {"action": "preview", "nodes": ["entry"]})
    # Avoid leaking login material in failure reports and screenshots.
    assert lab.secret not in lab.page.content()
    lab.evidence("feature-switches", {"switches": 22, "global_and_node": True,
                 "revisions": 4, "widths": [1360, 320, 390]})


if __name__ == "__main__":
    run(exercise, controller_env={"HOPAXIS_MIRROR_ONLY": "1"})
