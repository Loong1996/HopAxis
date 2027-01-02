#!/usr/bin/env python3
"""Offline Live2D import, publication, cold start, sandbox and removal."""
from hashlib import sha256
import secrets

from playwright.sync_api import expect

from isolated_next import run
from test_widget_companions import fixture, LIVE


def exercise(lab):
    page, loc = lab.page, lab.loc
    data, preset = fixture(lab.root)
    library = "plugins/widgets/library"
    page.set_viewport_size(dict(width=350 if lab.engine == "webkit" else 1250, height=840))
    lab.visit("apps")
    lab.button("apps-store")
    lab.button("plugin-market")
    lab.button("plugin-acquire", LIVE)
    lab.button("plugin-manage", LIVE+"/install")
    lab.submit()
    lab.button("plugin-permissions", LIVE)
    lab.button("plugin-trust")
    lab.submit()
    lab.button("plugin-widget-config")
    expect(lab.field("widgetSource")).to_have_value("demo")
    loc("[data-live-settings]").click()
    expect(loc("[data-live-library]")).to_be_visible()
    lab.field("bundle").set_input_files(dict(name="looks.json", mimeType="application/json", buffer=data))
    lab.field("bundle_sha256").fill(sha256(data).hexdigest())
    lab.field("cubism").check()
    lab.field("runtime").set_input_files(dict(name="reviewed.runtime.js", mimeType="text/javascript", buffer=preset))
    lab.field("runtime_sha256").fill("1"*64)
    lab.field("licensed").check()
    lab.field("confirm").check()
    assert lab.field("password").count() == 0
    lab.submit()
    expect(loc("#sheet-error")).to_contain_text("需复核")
    lab.field("reviewed_runtime").check()
    lab.submit()
    expect(loc("#sheet-error")).to_contain_text("摘要")
    expect(lab.field("password")).to_have_count(0)
    assert not lab.call(library)["available"]
    lab.field("runtime_sha256").fill(sha256(preset).hexdigest())
    expect(lab.field("reviewed_runtime")).not_to_be_checked()
    expect(lab.field("confirm")).not_to_be_checked()
    lab.field("reviewed_runtime").check()
    lab.field("confirm").check()
    assert page.evaluate("() => {const p=document.querySelector('#sheet .sheet-body');return p.scrollWidth<=p.clientWidth+2}")
    if lab.out:
        lab.out.mkdir(parents=True, exist_ok=True)
        page.screenshot(path=lab.out/("review-"+lab.engine+".png"))
    assert lab.field("password").count() == 0
    lab.submit()
    expect(lab.field("widgetSource")).to_have_value("local")
    expect(lab.field("widgetEnabled")).not_to_be_checked()
    assert not lab.call("public/widgets?surface=public")
    status = lab.call(library)
    assert status["available"] and status["stored"] and len(status["looks"]) == 4
    assert status["runtime_sha256"] == sha256(preset).hexdigest()
    lab.field("widgetEnabled").check()
    lab.field("widgetPortal").check()
    lab.field("widgetMobile").select_option("manual")
    lab.field("widgetConsent").check()
    lab.submit()
    expect(loc("#sheet")).not_to_be_visible()
    lab.controller.terminate()
    lab.controller.wait(timeout=15)
    lab.restart_controller()
    assert lab.call(library) == status
    account = dict(email="test-portal@widget.invalid", password=secrets.token_urlsafe(24))
    lab.call("commerce/accounts", account)
    visitor = lab.new_page(400, sandboxed_frame=True)
    visitor.emulate_media(reduced_motion="no-preference")
    visitor.route("blob:**", lambda route: route.continue_())
    lab.call("portal/login", account, page=visitor)
    lab.call(library, page=visitor, code=401)
    loads = []
    visitor.on("request", lambda req: loads.append(req.url) if "/widgets/content" in req.url else None)
    visitor.goto(lab.origin+"/portal", wait_until="networkidle")
    widget = visitor.locator("[data-widget=live2d]")
    widget.click()
    assert not loads and not visitor.locator("iframe").count()
    visitor.locator("[data-widget-load=live2d]").click()
    frame = visitor.frame_locator(".hx-widget-dialog iframe")
    expect(frame.locator("body")).to_have_attribute("data-sample", "adapter-ok")
    expect(visitor.locator(".hx-widget-dialog iframe")).to_have_attribute("sandbox", "allow-scripts")
    assert visitor.evaluate("typeof window.PIXI === 'undefined' && !document.body.dataset.sample")
    assert len(loads) == 1
    if lab.out:
        visitor.screenshot(path=lab.out/("isolated-"+lab.engine+".png"))
    visitor.locator(".hx-widget-close-session").click()
    page.reload(wait_until="networkidle")
    lab.visit("plugins")
    lab.button("plugin-permissions", LIVE)
    lab.button("plugin-widget-config")
    loc("[data-live-settings]").click()
    lab.field("operation").select_option("remove")
    expect(lab.field("bundle")).to_have_count(0)
    assert lab.field("password").count() == 0
    lab.field("confirm").check()
    lab.submit()
    expect(lab.field("widgetSource")).to_have_value("demo")
    expect(lab.field("widgetEnabled")).not_to_be_checked()
    assert not lab.call(library)["stored"]
    assert not lab.call("public/widgets?surface=portal", page=visitor)
    assert not list((lab.root/"controller/widget-library").iterdir())
    lab.evidence("live-library", dict(rejected_unreviewed=True, rejected_wrong_hash=True,
       persisted=True, isolated=True, silent_before_consent=True, removed=True))


if __name__ == "__main__":
    run(exercise, {"HOPAXIS_MIRROR_ONLY": "1", "HOPAXIS_AUTO_CHECK": "0"})
