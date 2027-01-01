#!/usr/bin/env python3
"""新版界面双语与窄屏回归。读取仓库资源，拦截全部请求，不启动服务。"""
import argparse
from copy import deepcopy
from pathlib import Path
from urllib.parse import urlsplit

from test_ui import menu_item
from playwright.sync_api import expect, sync_playwright
from test_i18n import CSP, DASHBOARD, ORIGIN, PORTAL, STATE, profile_read


def fixtures():
    # Intentionally use exact UI labels as user data and returned free text.
    state = deepcopy(STATE)
    state.update(version="v2.1.0", controller=ORIGIN, update_available="v2.1.1")
    catalog = state["catalog"]
    catalog["nodes"][0].update(name="更新中心", primary_ipv4="192.0.2.1")
    catalog["nodes"].append({"id": "exit", "name": "保存", "address": "192.0.2.8", "bind": "0.0.0.0"})
    catalog["destinations"] = [{"id": "d", "name": "主题市场", "target": "backend.test:443"}]
    resources = {"speed_v2": True, "probe_port": 23000, "chain": True}
    state["nodes"] = [
        {"id": "n", "online": True, "enrolled": True, "drivers": ["maint-v1", "updates-v1"], "version": "v2.1.0",
         "resources": {**resources, "primary": {"ipv4": {"selected": "192.0.2.2", "fallback": True,
                                                         "candidates": ["192.0.2.2"]}, "reason": "检查更新"}}},
        {"id": "exit", "online": True, "enrolled": True, "resources": resources},
    ]
    state["plan"]["listeners"] = [{"id": "l1", "node_id": "n", "port": 10000},
                                  {"id": "l2", "node_id": "exit", "port": 10001}]
    state["plan"]["routes"][0].update(listener_ids=["l1", "l2"], via=["192.0.2.8:10001"])
    theme = {"id": "demo", "name": "品牌与布局", "version": 1, "light": "#0750aa", "dark": "#9ccaff"}
    plugin = {"id": "demo", "name": "插件设置", "source": "hopaxis", "sha256": "c"*64,
              "version": "1", "description": "应用市场", "actions": [],
              "pages": [{"key": "first", "title": "保存", "settings": ["sample"]}],
              "settings": [{"key": "sample", "label": "告警规则", "type": "text"}]}
    plan = {"id": "p", "enabled": True, "valid": True,
            "body": {"name": "已售罄", "price": 125, "days": 7, "public": True, "template": "t",
                     "destination": "d", "stock_mode": "sold", "stock": 10},
            "inventory": {"mode": "sold", "remaining": 7, "reserved": 1, "used": 2}}
    task = {"id": "task01", "run": 1, "operation": "add", "revision": 2, "total": 1,
            "counts": {"failed": 1}, "items": [{"state": "failed", "service": catalog["services"][0],
                                                "attempts": 1, "reason": "预览重试"}]}
    reading = {"mbps": 8, "bytes": 1000000, "seconds": 1, "samples": [{"bytes": 1000000, "elapsed_us": 1000000}]}
    speed = {"id": "local-test", "service_id": "s", "entry": "n", "kind": "tcp-rate", "revision": 2,
             "finished": True, "speed": {"live": True, "mbps": 10, "bytes_per_direction": 1000000},
             "steps": [{"node": "exit", "receiver": True, "result": {"status": "done", "upload": reading}},
                       {"node": "n", "result": {"status": "failed", "error": "保存", "download": reading}}]}
    portal = {**PORTAL, "ticket_tools": True, "accounts": [{"id": "a", "email": "demo@example.test", "cents": 200}],
              "plans": [plan], "ledger": [], "subscriptions": [{"plan": "p", "account": "a",
                         "expires": 4102444800, "endpoints": ["更新中心", "edge.test:10000"]}]}
    return {
        "public/theme": {}, "state": state, "releases": [],
        "updates": {"current": "v2.1.0", "supported": True, "connected": True, "available": True,
                    "index": "offline", "settings": {"release": {"tag_name": "v2.1.1", "body": "检查更新"}},
                    "host": {"mode": "native", "version": "v2.1.0", "phase": "idle", "error": "保存",
                             "history": [{"from": "v2.0.0", "target": "v2.1.0", "status": "succeeded",
                                          "detail": "检查更新"}]}},
        "handoff": {"driver": "postgres", "version": "v2.1.0", "revision": 2,
                    "otp": True, "fingerprint": "b"*64},
        "external-services": {"node": "n", "nodes": [{"id": "n", "name": "保存", "state": "ready"}],
                              "profiles": [{"name": "重载监听", "health": "tcp_open", "active": 1, "protocol": "tcp"}],
                              "services": [{"id": "s", "name": "外置服务", "profile": "重载监听",
                                            "matches": True, "protocol": "tcp", "entries": 1}]},
        "onboarding/n": {"id": "n", "phase": "new", "catalog": 2, "review": "local", "fingerprint":"a"*64},
        "node-packages": {"settings": {}, "releases": []},
        "installation-config": {"issued": 1705000000, "program": (DASHBOARD.parent / "bootstrap/launch.sh").read_text()},
        "dns": {"profiles": {"保存": "cloudflare"}, "rules": [{"rule": {"id": "d", "enabled": True,
                "zone": "example.test", "name": "@", "family": "A+AAAA", "nodes": ["n"], "same_member": True,
                "profile": "保存", "interfaces_only": True, "clear_missing": True}, "active_member": "n"}]},
        "batch-tasks": [task], "batch-tasks/task01": task,
        "observe/history": [], "observe/latency": {}, "observe/tests": [speed],
        "themes": {"catalog": [theme], "installed": {"demo": theme}, "layout": "classic"},
        "notifications": {"config": {}, "events": []},
        "notifications/rules": {"channels": 0, "counts": {"r": {"open": 1}},
                                "rules": [{"id": "r", "name": "新增规则", "metric": "cpu", "enabled": True,
                                           "threshold": 90, "duration_seconds": 60, "scope": "include", "nodes": ["n"]}]},
        "assistant/config": {"enabled": False}, "assistant/plans": [],
        "plugins": {"items": [{**plugin, "installed": plugin, "enabled": True}]}, "plugins/remote": {},
        "commerce/state": portal, "portal/state": portal, "portal/options": {},
        "portal/tickets": {"account": "a", "attachments": True, "page": 1, "limit": 5,
                           "items": [{"id": "q", "account": "a", "subject": "放弃草稿", "state": "open",
                                      "category": "general", "priority": "normal", "version": 1}]},
        "portal/federation/status": {"providers": [], "bound": []},
    }


def exercise(engine):
    responses, errors = fixtures(), []
    replies = {
        "management-traffic/live": {"nodes": []},
        "onboarding/n": {"id": "n", "phase": "pending", "catalog": 2, "review": "local",
                         "token": "安装与接入", "fingerprint": "a"*64},
        "plugins/runtime": {"values": {"sample": "告警历史"}},
        "portal/ledger": {"account": "a", "type": "ledger", "export": False, "session": "local",
                          "summary": {"count": 1, "income_cents": 125, "expense_cents": 0},
                          "items": [{"account": "a", "note": "账单与导出", "kind": "payment",
                                     "at": 1700000000, "cents": 125, "balance": 125}]},
    }

    def serve(route):
        request = route.request
        if profile_read(route):
            return
        if (request.method == "POST" and request.url == ORIGIN + "/api/v2/commerce/directory"
                and request.post_data_json == {"size": 20}):
            return route.fulfill(json={"items": responses["commerce/state"]["accounts"], "enabled": 1, "total": 1})
        url = urlsplit(request.url)
        if request.url.startswith(ORIGIN + "/"):
            if request.method == "GET":
                if url.path in ("/", "/portal"):
                    name = "index.html" if url.path == "/" else "portal.html"
                    return route.fulfill(path=DASHBOARD / name, headers={"Content-Security-Policy": CSP})
                if url.path.startswith("/assets/") and (DASHBOARD / url.path[1:]).is_file():
                    return route.fulfill(path=DASHBOARD / url.path[1:])
            key = url.path.removeprefix("/api/v2/")
            if request.method == "GET" and key in responses:
                return route.fulfill(json=responses[key])
            if request.method == "POST" and key == "portal/login":
                return route.fulfill(status=400, json={"error": "检查更新"})
            if request.method == "POST" and key == "portal/action" and request.post_data_json["action"] == "create":
                return route.fulfill(status=503, json={"error": "放弃草稿"})
            if request.method == "POST" and key == "portal/tickets":
                if request.post_data_json["action"] == "open":
                    return route.fulfill(json={**responses[key]["items"][0], "attachments": True,
                                               "messages": [{"actor": "admin", "at": 1700000000, "body": "放弃草稿"}]})
                return route.fulfill(status=503, json={"error": "重试"})
            if request.method == "POST" and key in replies:
                return route.fulfill(json=replies[key])
        errors.append(f"{request.method} {url.path}")
        return route.abort()

    launch = {}
    if engine.name == "chromium" and not Path(engine.executable_path).exists():
        launch["channel"] = "chrome"
    browser = engine.launch(**launch)
    try:
        page = browser.new_page(service_workers="block", reduced_motion="reduce", viewport={"width": 1360, "height": 850})
        page.context.route("**/*", serve)
        page.on("pageerror", lambda exc: errors.append(str(exc)))
        page.set_default_timeout(4500)
        loc = page.locator

        def language(code):
            page.evaluate("async code => (await import('/assets/i18n.js')).setLanguage(code)", code)
            expect(loc("html")).to_have_attribute("lang", code)

        def widths():
            for width in (320, 360, 1360):
                page.set_viewport_size({"width": width, "height": 820})
                overflow = page.evaluate("""() => [...document.querySelectorAll(
                  'html, main, #portal, #portal-content, dialog[open], dialog[open] .sheet-body, #updates, #external-services, #batch-tasks, #observe-page, #ticket-desk'
                )].filter(el => el.clientWidth && el.scrollWidth > el.clientWidth + 1)
                  .map(el => [el.id || el.className || el.tagName, el.clientWidth, el.scrollWidth])""")
                assert not overflow, (page.url, width, overflow)
            assert not errors, errors

        def switch(selector, zh, en):
            for lang, label in (("en", en), ("zh-CN", zh), ("en", en)):
                language(lang)
                expect(loc(selector)).to_have_text(label)
                if lang == "zh-CN":
                    widths()
            widths()

        def go(key):
            menu_item(page, key).click()

        def close():
            loc("#sheet [data-do=close]").click()
            expect(loc("#sheet")).not_to_be_visible()

        page.goto(ORIGIN + "/#updates", wait_until="networkidle")
        expect(loc("main h1")).to_have_text("更新中心")
        switch("[data-do=updates-check]", "检查更新", "Check for updates")
        expect(loc(".up-overview pre")).to_have_text("检查更新")
        expect(loc(".up-overview .notice")).to_have_text("保存")
        expect(loc(".block .up-notes p")).to_have_text("检查更新")
        expect(loc(".block .up-row h3")).to_have_text("更新中心")
        expect(loc("[data-do=updates-preview]")).to_have_text("Upgrade to v2.1.1")
        go("handoff")
        expect(loc("#handoff-source")).to_contain_text("Password and one-time code")
        loc("[data-do=handoff-start]").click()
        loc("[name=target]").fill("127.0.0.1:9810")
        loc("[name=dir]").fill("/tmp/确认/保存")
        loc("[name=ready]").check()
        loc("#sheet [type=submit]").click()
        command = loc("#handoff-receive").input_value()
        assert "handoff receive" in command and "/tmp/确认/保存" in command
        switch("#sheet-title", "按顺序执行交接", "Run the handoff commands in order")
        expect(loc("#handoff-receive")).to_have_value(command)
        close()

        go("external-services")
        switch("[data-do=external-reload]", "重载监听", "Reload listeners")
        expect(loc("[name=external-node] option:checked")).to_have_text("保存 · Reported")
        expect(loc(".inventory-row strong")).to_have_text("重载监听")
        expect(loc("#external-services .record strong")).to_have_text("外置服务")
        go("resources")
        loc('[data-do=inspect-nodes][data-id=n]').click()
        expect(loc("#sheet-title")).to_have_text("更新中心")
        expect(loc("#sheet")).to_contain_text("Temporary fallback until 192.0.2.1 returns")
        loc("#sheet [data-do=edit-nodes]").click()
        loc("#primary-settings summary").click()
        loc("[name=primary_ipv4]").select_option("custom")
        loc("[name=primary_ipv4_manual]").fill("192.0.2.7")
        switch("[name=primary_ipv4] option:checked", "手动填写首选 IP…", "Enter preferred IP…")
        expect(loc("[name=primary_ipv4_manual]")).to_have_value("192.0.2.7")
        expect(loc("#primary-settings .notice.warn")).to_have_text("检查更新")
        close()
        loc('[data-do=enroll][data-id=n]').first.click()
        loc("#join-install [name=manager]").fill("https://controller.test")
        loc("#join-install [name=source]").select_option("mirror")
        loc("#join-install [name=mirrorRoot]").fill("https://mirror.test")
        loc("#join-install [name=manifest]").fill("b"*64)
        loc("[data-do=join-issue]").click()
        command = loc("#join-recipe").input_value()
        assert "join-node.sh" in command
        switch("#sheet-title", "更新中心 · 安装与接入", "更新中心 · Install and enroll")
        expect(loc("#join-recipe")).to_have_value(command)
        expect(loc("#join-token")).to_have_value("安装与接入")
        close()

        go("dns")
        expect(loc("#dns-list")).to_contain_text("Follow one active member")
        expect(loc("#dns-list")).to_contain_text("更新中心")
        loc("[data-do=edit-dns]").click()
        switch("[name=family] option:checked", "双栈 · A + AAAA", "Dual stack · A + AAAA")
        expect(loc("[name=clear_missing]")).to_be_checked()
        expect(loc("[name=profile] option:checked")).to_have_text("保存 · cloudflare")
        close()
        go("routes")
        loc("[data-do=batch]:visible").first.click()
        expect(loc("[name=execution] option[value=background]")).to_contain_text("Run in background")
        loc("[data-batch=add]").click()
        loc("#batch-file").set_input_files({"name": "放弃草稿", "mimeType": "text/plain", "buffer": "更新中心".encode()})
        expect(loc("#batch-source")).to_have_text("放弃草稿")
        expect(loc("#batch [name=text]")).to_have_value("更新中心")
        loc("[data-batch=tasks]").click()
        expect(loc("#batch-progress h3")).to_contain_text("1 / 1 processed")
        loc("[data-failed]").check()
        switch("[data-task=retry]", "预览重试（1）", "Preview retry (1)")
        expect(loc("[data-failed]")).to_be_checked()
        expect(loc(".batch-reason")).to_have_text("预览重试")
        close()

        go("observe")
        expect(loc('[data-do="observe-view"][data-id="monitor"]')).to_have_text("Node metrics")
        loc('[data-do="observe-view"][data-id="speed"]').click()
        expect(loc(".observe-curve svg")).to_have_accessible_name("Measured upload and download rates")
        expect(loc(".observe-curve title").first).to_contain_text("Upload")
        expect(loc(".observe-leg .bad").last).to_have_text("保存")
        expect(loc(".observe-result")).to_contain_text("保存 · Receiver")
        loc("[data-observe=kind]").select_option("udp-chain-rate")
        loc("[data-observe=load]").select_option("custom")
        loc("[data-observe=mbps]").fill("33.3")
        switch("[data-observe=load] option:checked", "自定义速率和时长", "Custom rate and duration")
        expect(loc("#observe-budget strong")).to_contain_text("33.3 Mbit/s")
        expect(loc("#observe-budget small")).to_contain_text("更新中心 → 保存 · Test port 23000")
        expect(loc("[data-observe=mbps]")).to_have_value("33.3")
        loc("[data-do=observe-run]").click()
        expect(loc("#sheet-title")).to_have_text("Confirm bandwidth test")
        expect(loc("#sheet dt").nth(2)).to_have_text("更新中心 → 保存")
        expect(loc("#sheet dd").nth(1)).to_have_text("更新中心 → 保存")
        widths()
        close()

        go("notifications")
        loc("[data-do=notice-panel][data-id=rules]").click()
        switch("[data-do=nr-new]", "新增规则", "Add rule")
        expect(loc("#notification-center article strong")).to_have_text("新增规则")
        expect(loc("#notification-center article p")).to_contain_text("Trigger after 60 s")
        loc("[data-do=nr-edit]").click()
        loc("[name=metric]").select_option("bandwidth")
        switch("[name=metric] option:checked", "双向合计带宽", "Total bandwidth")
        expect(loc("[name=name]")).to_have_value("新增规则")
        expect(loc("#nr-nodes")).to_contain_text("更新中心")
        close()

        go("plugins")
        expect(loc(".plugin-package h2")).to_have_text("插件设置")
        expect(loc(".plugin-package p")).to_have_text("应用市场")
        loc("[data-do=plugin-page]").click()
        switch(".plugin-pages + section h3", "插件设置", "Plugin settings")
        expect(loc("#sheet-title")).to_have_text("插件设置")
        expect(loc(".plugin-pages button")).to_have_text("保存")
        expect(loc("#sheet dd")).to_have_text("告警历史")
        loc("#sheet [data-do=plugin-settings]").click()
        switch("#sheet-title", "插件设置 · 插件设置", "Plugin settings · 插件设置")
        expect(loc("[name=setting-sample]")).to_have_value("告警历史")
        close()

        go("assistant")
        loc("[data-do=assistant-draft]").click()
        loc("[data-do=assistant-sample]").first.click()
        switch("#sheet-title", "拟定线路变更", "Draft route change")
        expect(loc("#assistant-instruction")).to_have_value("启用线路 #s1")
        close()
        go("themes")
        switch("[data-do=theme-publish]", "品牌与布局", "Brand and layout")
        expect(loc(".theme-cards h2")).to_contain_text("品牌与布局")
        loc("[data-do=theme-publish]").click()
        loc("[name=brand]").fill("插件设置")
        switch("#sheet-title", "品牌与布局", "Brand and layout")
        switch("[name=layout] option:checked", "侧边导航", "Sidebar")
        expect(loc("[name=brand]")).to_have_value("插件设置")
        expect(loc(".theme-preview-caption")).to_have_text("")
        close()
        go("commerce")
        loc("[data-do=biz-section][data-id=plans]").click()
        expect(loc("[data-do=biz-restock]")).to_have_text("Restock")
        loc("[data-do=biz-offer]").click()
        loc("[name=stock_mode]").select_option("sold")
        switch("[name=stock_mode] option:checked", "累计售出（按期）", "Total periods sold")
        expect(loc("[name=template] option:checked")).to_have_text("保存")
        expect(loc("[name=destination] option:checked")).to_have_text("主题市场")
        close()

        page.goto(ORIGIN + "/portal", wait_until="networkidle")
        expect(loc("#endpoint-0-0")).to_have_text("更新中心")
        expect(loc("#portal-home [data-do=biz-copy]").first).to_have_text("Copy")
        loc("#portal-nav [data-id=plans]").click()
        loc("#portal-plans [name=q]").fill("已售罄")
        switch("#portal-plans [data-do=buy]", "续费", "Renew")
        expect(loc("#portal-plans [name=q]")).to_have_value("已售罄")
        expect(loc("#portal-plans .biz-row strong")).to_have_text("已售罄")
        expect(loc("#portal-plans .biz-row p")).to_contain_text("Periods available")
        menu_item(page, "ledger", "#portal-nav").click()
        expect(loc("#portal-ledger bdi")).to_have_text("账单与导出")
        widths()
        menu_item(page, "tickets", "#portal-nav").click()
        switch("[data-do=ticket-quick]", "回复", "Reply")
        loc("[data-do=ticket-quick]").click()
        expect(loc("#sheet-title")).to_have_text("放弃草稿")
        expect(loc(".biz-thread p")).to_have_text("放弃草稿")
        loc("#sheet textarea[name=text]").fill("放弃草稿")
        upload = {"name": "检查更新.txt", "mimeType": "text/plain", "buffer": b"test"}
        loc("#sheet [name=file]").set_input_files([upload, {**upload, "name": "test.txt"}])
        switch("#sheet [data-progress]", "未发送 · 4 / 4000", "Unsent · 4 / 4000")
        expect(loc("#sheet [data-files]")).to_contain_text("检查更新.txt")
        loc("#sheet [type=submit]").click()
        expect(loc("#sheet-error")).to_have_text("Remove attachments with duplicate names or contents.")
        close()
        expect(loc("[data-draft=q]")).to_have_text("Unsent draft")
        loc("[data-do=ticket-quick]").click()
        expect(loc("#sheet textarea[name=text]")).to_have_value("放弃草稿")
        expect(loc("#sheet [data-files]")).to_contain_text("Attachments were not saved")
        loc("#sheet [data-do=ticket-remove-file]").click()
        loc("#sheet [type=submit]").click()
        expect(loc("#sheet-error")).to_have_text("重试")
        expect(loc("#sheet [data-retry]")).to_contain_text("Delivery status unknown")
        switch("[data-do=ticket-discard]", "放弃草稿", "Discard draft")
        expect(loc("#sheet-error")).to_have_text("重试")
        close()
        loc("[data-do=biz-new-ticket]").click()
        loc("#sheet [name=subject]").fill("检查更新")
        loc("#sheet [name=text]").fill("重试")
        loc("#sheet [type=submit]").click()
        expect(loc("#sheet [data-retry]")).to_contain_text("Submission status unknown")
        switch("[data-do=ticket-check]", "按主题核对", "Check by subject")
        expect(loc("#sheet-error")).to_have_text("放弃草稿")
        expect(loc("#sheet [name=subject]")).to_have_value("检查更新")
        close()
        page.evaluate("window.dispatchEvent(new Event('session-expired'))")
        switch("#login-error", "登录状态已变更，请重新登录。", "Session changed. Sign in again.")
        loc("#portal-login [name=email]").fill("test@example.test")
        loc("#portal-login [name=password]").fill("重试")
        loc("#portal-login [type=submit]").click()
        switch("#login-error", "检查更新", "检查更新")
        assert not errors, errors
        print(f"{engine.name} passed bilingual console and portal checks at 320, 360 and 1360 px")
    except Exception:
        print("Unexpected requests or page errors", errors)
        print("Visible page", page.url, loc("body").inner_text()[-1300:])
        raise
    finally:
        browser.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="chromium")
    choice = parser.parse_args().browser
    with sync_playwright() as playwright:
        for name in (["chromium", "webkit"] if choice == "both" else [choice]):
            exercise(getattr(playwright, name))
