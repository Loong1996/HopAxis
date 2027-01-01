#!/usr/bin/env python3
"""用临时控制器、mTLS Node、账户和回环 TCP 校验客户地图和实时速率，不向公网请求。"""
import argparse
import contextlib
import secrets
import tempfile
from pathlib import Path
from playwright.sync_api import expect, sync_playwright
from test_ui import launch
from test_portal_journey import (controller, new_page, configure, onboarding, first_order,
                                 fit, api, install_node, tab, action, submit, echo, wait_for)


def exercise(engine, browser, binary, shots):
    with contextlib.ExitStack() as stack:
        home = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="portal-routes-")))
        errors = []
        password = secrets.token_urlsafe(22)
        url = controller(stack, binary, home, "full", password)
        admin = new_page(stack, browser, url, errors)
        api(admin, "login", {"password": password})
        target = install_node(stack, admin, home, binary, url)
        state = api(admin, "state")
        catalog = state["catalog"]
        catalog["nodes"][0]["location"] = {"latitude": 31.23, "longitude": 121.47}
        catalog["destinations"][0]["location"] = {"latitude": 35.68, "longitude": 139.65}
        plan = api(admin, "plans", {"revision": state["revision"], "catalog": catalog})
        api(admin, "plans/" + plan["id"] + "/apply", {})
        wait_for("未完成位置标注", lambda: api(admin, "state")["revision"] == state["revision"] + 1)
        plan = configure(admin)
        page = new_page(stack, browser, url, errors)
        account = onboarding(page, secrets.token_urlsafe(22))
        _, endpoint = first_order(page, admin, account, plan, lambda _: None)
        loc = page.locator
        live = []
        page.on("request", lambda r: live.append(r.post_data_json) if r.url.endswith("/portal/service-live") else None)
        expect(loc(".pi-home")).to_be_visible()
        echo(endpoint, 32768)
        wait_for("未收到入口用量", lambda: api(page, "portal/insights", {"account": account, "days": 7})["usage"]["total"] == 65536)
        action(page, "portal-jump", "insights")
        expect(loc(".pi-stages")).to_contain_text("未标注或未分享")
        expect(loc(".pi-stages [data-point]")).to_have_count(0)
        expect(loc(".pi-card").first).to_contain_text("64 KiB")
        expect(loc("body")).not_to_contain_text(target)
        api(page, "map/sharing", status=401)
        admin.goto("/admin#map")
        action(admin, "geo-sharing")
        for key in ("entries", "destinations"):
            admin.locator('#sheet [name="' + key + '"]').check()
        submit(admin)
        expect(admin.locator("#sheet")).not_to_be_visible()
        assert api(admin, "map/sharing")["entries"]
        loc("[data-days='30']").click()
        expect(loc(".pi-stages [data-point]")).to_have_count(2)
        response = api(page, "portal/insights", {"account": account, "days": 30})
        assert response["paths"][0][0]["regions"][0] == {"code": "approx", "latitude": 31, "longitude": 121}
        assert response["paths"][0][1]["regions"][0]["longitude"] == 140
        assert target not in str(response) and "31.23" not in str(response)
        loc("[data-point='point1']").click()
        expect(loc("[data-point='point1']")).to_have_attribute("aria-pressed", "true")
        loc(".pi-earth").press("ArrowRight")
        loc("[data-lens=in]").click()
        loc("[data-lens=reset]").click()
        loc(".pi-samples").scroll_into_view_if_needed()
        expect(loc(".pi-samples .pi-trace")).to_be_visible(timeout=40000)
        echo(endpoint, 4096)
        page.wait_for_function("""()=>[...document.querySelectorAll('.pi-samples title')].some(e=>!e.textContent.includes(' · 0 B/s'))""", timeout=25000)
        assert live and all(r["account"] == account and r["focus"] == response["focus"] and "services" not in r for r in live)
        for width in (1280, 390, 320):
            page.set_viewport_size({"width": width, "height": 840})
            fit(page)
            assert page.evaluate("""()=>[...document.querySelectorAll('.pi-card,.pi-main,.pi-map,.pi-selector,.pi-home')].every(el=>el.clientWidth+1>=el.scrollWidth)""")
            if shots and engine == "chromium":
                shots.mkdir(parents=True, exist_ok=True)
                loc("#portal-content").screenshot(path=shots / ("insights-" + str(width) + ".png"))
        api(admin, "map/sharing", {"version": 1})
        loc("[data-reload]").click()
        expect(loc(".pi-stages [data-point]")).to_have_count(0)
        expect(loc(".pi-stages")).to_contain_text("未标注或未分享")
        tab(page, "subs")
        expect(loc(".pi-home")).to_contain_text("72 KiB", timeout=15000)
        # A permission change can overtake a summary response for the same
        # customer. Completing the old request must not reveal the chart.
        tab(page, "plans")
        page.evaluate("""() => {
          const send = window.fetch
          window.fetch = async (...args) => {
            if (args[0] !== '/api/v2/portal/insights') return send(...args)
            window.fetch = send
            const result = await send(...args)
            await new Promise(resolve => window.releaseSummary = resolve)
            return result
          }
        }""")
        tab(page, "subs")
        page.wait_for_function("() => typeof window.releaseSummary === 'function'")
        hidden = dict(api(page, "portal/state"), insights_enabled=False)
        page.route("**/api/v2/portal/state", lambda route: route.fulfill(json=hidden), times=1)
        action(page, "refresh")
        expect(loc("#portal-nav [data-id=insights]")).to_have_count(0)
        page.evaluate("""async () => {
          window.releaseSummary()
          await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
        }""")
        expect(loc(".pi-home")).to_have_count(0)
        action(page, "refresh")
        expect(loc(".pi-home")).to_contain_text("72 KiB")
        api(page, "portal/logout", {})
        action(page, "portal-jump", "insights")
        expect(loc("#portal-login")).to_be_visible()
        expect(loc(".pi-home")).to_have_count(0)
        assert not errors, errors
        print("PASS", engine, "账户、位置分享和撤销、7/30 日、真实流量、实时速率、权限撤销、窄屏与会话失效", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, default=Path("bin/hopaxis"))
    parser.add_argument("--browser", choices=("chromium", "webkit", "both"), default="both")
    parser.add_argument("--out", type=Path)
    opt = parser.parse_args()
    with sync_playwright() as pw:
        for name in (("chromium", "webkit") if opt.browser == "both" else [opt.browser]):
            active = launch(pw, name)
            try:
                exercise(name, active, opt.binary.resolve(), opt.out)
            finally:
                active.close()
