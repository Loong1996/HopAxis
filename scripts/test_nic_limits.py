#!/usr/bin/env python3
"""Verify the node editor and preview with local assets and in-memory responses."""
from copy import deepcopy
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright
from test_i18n import CSP, DASHBOARD, ORIGIN, STATE


def exercise(engine):
    state = deepcopy(STATE)
    node = state["nodes"][0]
    node.update(error="", interfaces=["lo", "eth0", "wan0"], drivers=["native", "limits-v1", "nic-limit-v1"])
    plans, errors = [], []

    def serve(route):
        if route.request.url == ORIGIN + "/api/v2/public/theme" and route.request.method == "GET":
            return route.fulfill(json={})
        req = route.request
        path = urlsplit(req.url).path
        if req.url.startswith(ORIGIN + "/"):
            if path == "/":
                return route.fulfill(path=DASHBOARD / "index.html", headers={"Content-Security-Policy": CSP})
            if path.startswith("/assets/") and (DASHBOARD / path[1:]).is_file():
                return route.fulfill(path=DASHBOARD / path[1:])
            if path == "/api/v2/state":
                return route.fulfill(json=state)
            if path == "/api/v2/plans" and req.method == "POST":
                plans.append(req.post_data_json["catalog"]["nodes"][0])
                return route.fulfill(json={"id": "test", "plan": {"changes": ["test"], "order": ["n"]}})
        errors.append(req.url)
        return route.abort()

    opts = {"channel": "chrome"} if engine.name == "chromium" and not Path(engine.executable_path).exists() else {}
    browser = engine.launch(**opts)
    try:
        page = browser.new_page(viewport={"width": 390, "height": 840}, reduced_motion="reduce",
                                service_workers="block")
        page.route("**/*", serve)
        page.on("pageerror", lambda error: errors.append(str(error)))
        page.set_default_timeout(4000)
        loc = page.locator
        page.goto(ORIGIN + "/")
        # The authenticated application now loads after the first state response.
        expect(loc(".console main")).to_be_visible()
        page.evaluate("async () => (await import('/assets/changes.js')).edit('nodes','n')")
        loc("summary").filter(has_text="动态限速与连接限制").click()
        dynamic = loc("[name=limit_dynamic]")
        expect(dynamic).not_to_be_checked()
        dynamic.check()
        loc("summary").filter(has_text="网卡反馈与突发抑制").click()
        source = loc("[name=limit_interface]")
        expect(source).to_have_value("")
        expect(source.locator("option")).to_have_count(3)
        source.select_option("wan0")
        loc("[name=direction]").select_option("max")
        loc("[name=burst_ms]").fill("4")
        step = loc("[name=step_mbps]")
        step.fill("201")
        submit = loc("#sheet [type=submit]")
        submit.click()
        expect(loc("#sheet-error")).to_contain_text("调节量")
        assert not plans
        step.fill("25")
        submit.click()
        expect(loc("#sheet")).to_contain_text("wan0 · MAX · 800 → 600 Mbit/s")
        settings = plans[-1]["limits"]
        assert settings["dynamic"] == dict(interface="wan0", direction="max", burst_ms=4, step_mbps=25,
                                            trigger_mbps=800, trigger_seconds=60, limit_mbps=600,
                                            release_mbps=400, release_seconds=180)
        page.keyboard.press("Escape")
        source.select_option("")
        submit.click()
        expect(loc("#sheet-title")).to_have_text("变更预览")
        assert set(plans[-1]["limits"]["dynamic"]) == {
            "trigger_mbps", "trigger_seconds", "limit_mbps", "release_mbps", "release_seconds"}
        page.keyboard.press("Escape")
        dynamic.uncheck()
        submit.click()
        expect(loc("#sheet-title")).to_have_text("变更预览")
        assert "limits" not in plans[-1]
        page.keyboard.press("Escape")
        expect(loc("#sheet[open] #sheet-title")).to_have_text("编辑节点")
        loc("[name=inspect_reply]").check()
        submit.click()
        expect(loc("#sheet-error")).to_contain_text("请先选择要拦截的协议")
        loc("[name=block_http]").check()
        loc("[name=handshake_ms]").fill("800")
        submit.click()
        expect(loc("#sheet-title")).to_have_text("变更预览")
        assert plans[-1]["limits"] == {"block_http": True, "inspect_reply": True, "handshake_ms": 800}
        page.keyboard.press("Escape")
        page.keyboard.press("Escape")

        page.evaluate("""async limits => {
          const {ui}=await import('/assets/state.js')
          const {limitStatus}=await import('/assets/limits.js')
          const n=ui.state.nodes[0]
          n.limits={nic:{interface:'wan0',direction:'max',state:'reducing',cap_mbps:750,
                         burst_bytes:375000,rx_rate:125000,tx_rate:250000}}
          const {mountRegion}=await import('/assets/react-root.js')
          const box=document.createElement('div')
          const render=()=>{mountRegion(box,limitStatus('nodes',{id:'n',limits}));return box.innerHTML}
          if (!render().includes('逐步降速') || !render().includes('750 Mbit/s') ||
              !render().includes('TX 2 Mbit/s · RX 1 Mbit/s')) throw Error('live rates')
          n.limits.nic.state='degraded'
          n.limits.nic.error='missing <b>wan0</b>'
          if (!render().includes('保护限速') || render().includes('<b>wan0</b>')) throw Error('error display')
          n.online=false
          if (!render().includes('待上报') || render().includes('750 Mbit/s')) throw Error('stale report')
          n.interfaces=[]
          n.online=true
          ui.state.catalog.nodes[0].limits=limits
          ;(await import('/assets/changes.js')).edit('nodes','n')
        }""", settings)
        expect(source).to_have_value("wan0")
        expect(loc("[name=direction]")).to_have_value("max")
        page.evaluate("async () => (await import('/assets/i18n.js')).setLanguage('en')")
        expect(loc("#sheet")).to_contain_text("Interface feedback and burst control")
        expect(loc("#sheet")).to_contain_text("Also inspect the first reply")
        expect(source).to_have_value("wan0")
        assert page.evaluate("document.querySelector('#sheet').scrollWidth<=document.querySelector('#sheet').clientWidth+1")
        assert not errors, errors
        print(engine.name, "NIC feedback editor, preview and status passed")
    finally:
        browser.close()


if __name__ == "__main__":
    with sync_playwright() as playwright:
        exercise(playwright.chromium)
        exercise(playwright.webkit)
