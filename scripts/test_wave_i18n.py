#!/usr/bin/env python3
"""本机浏览器双语回归。只读仓库资源，所有 API 均使用内存数据，禁止意外请求。"""
import argparse
import re
from pathlib import Path
from urllib.parse import urlsplit

from test_ui import menu_item
from playwright.sync_api import expect, sync_playwright
from test_i18n import CSP, DASHBOARD, ORIGIN, PORTAL, STATE, profile_read


def fixtures():
    # 直接取控制器内置文案，避免测试副本与应用目录不一致。
    source = (DASHBOARD.parent / "control/apps.go").read_text(encoding="utf-8")
    apps = [{"id": key, "name": name, "description": description,
             "requires": re.findall(r'"([^"]+)"', deps)}
            for key, name, description, deps in re.findall(
                r'^\s*\{"([\w-]+)", "([^"]+)", "([^"]+)", (nil|\[\]string\{[^}]*\}),', source, re.M)]
    assert {"commerce", "payments", "sources", "bulletins"} <= {app["id"] for app in apps}
    plugin = {"id": "demo", "name": "应用中心", "description": "搜索插件", "version": "1",
              "source": "hopaxis", "actions": [], "widgets": ["nodes.health"]}
    bulletin = {"title": "重要公告", "body": "来源分析", "id": "b", "version": "1",
                "important": True, "audience": "all", "publish_at": 1700000000}
    account = {"id": "a", "email": "demo@example.test", "cents": 200}
    plan = {"id": "p", "enabled": True, "valid": True, "body": {
        "name": "购买周期", "price": 100, "days": 7, "public": True, "max_quantity": 3,
        "periods": [{"days": 30, "price": 350}]}}
    return {
        "public/theme": {},
        "releases": [{"version": "v2.1.0", "digest": "a"*64,
                      "mirror_scripts": ["install.sh", "load-image.sh"],
                      "files": {"install.sh": "b"*64, "load-image.sh": "c"*64, "compose.yaml": "d"*64}},
                     {"version": "v2.0.0", "digest": "e"*64, "files": {"install.sh": "f"*64}}],
        "state": {**STATE, "catalog": {**STATE["catalog"],
                  "entry_groups": [{"id": "g", "name": "入口组", "nodes": ["n"]}]}},
        "dns": {"rules": []},
        "member-rollouts": [],
        "target-policy": {"revision": 2, "version": 1, "targets": ["backend.test:443"], "services": [
            {"id": "s", "name": "禁止转发目标", "target": "backend.test:443", "action": "stop",
             "hits": [{"kind": "primary", "target": "backend.test:443"}]}]},
        "apps": {"revision": 1, "apps": apps, "status": {"sources": "enabled", "payments": "disabled"}},
        "plugins": {"items": [{**plugin, "installed": plugin, "enabled": True}]},
        "plugins/remote": {"sources": [{"source": "demo", "host": "catalog.test"}], "packages": {}},
        "sources": {"enabled": False, "hours": 24, "regions": [{"cidr": "192.0.2.0/24", "name": "保存"}]},
        "assistant/config": {"enabled": False},
        "bulletins": {"items": [bulletin], "reads": {"1": 1}, "now": 1700000010, "accounts": [account]},
        "portal/state": {**PORTAL, "accounts": [account], "plans": [plan], "apps": {"bulletins": True},
                         "bulletins": {"urgent": bulletin["title"], "unread": 1}},
        "portal/options": {},
        "portal/federation/status": {"providers": [], "bound": []},
        "portal/bulletins": {"account": "a", "unread": 1, "items": [bulletin]},
    }


def exercise(engine):
    replies = fixtures()
    errors = []

    def serve(route):
        if profile_read(route):
            return
        req = route.request
        path = urlsplit(req.url).path
        if req.method == "GET" and req.url == ORIGIN + "/api/v2/bulletins/developer":
            return route.fulfill(json={"configured": False})
        if req.method == "POST" and req.url == ORIGIN+"/api/v2/sources/geography" and req.post_data_json == {}:
            return route.fulfill(json={"enabled":False, "areas":[], "total":0, "manifest":{"active":{"slot":0}}, "data":{}})
        if req.method == "GET" and req.url.startswith(ORIGIN + "/"):
            if path in ("/", "/portal"):
                file = "index.html" if path == "/" else "portal.html"
                return route.fulfill(path=DASHBOARD / file, headers={"Content-Security-Policy": CSP})
            if path.startswith("/assets/") and (DASHBOARD / path[1:]).is_file():
                return route.fulfill(path=DASHBOARD / path[1:])
            key = path.removeprefix("/api/v2/")
            if key in replies:
                return route.fulfill(json=replies[key])
        errors.append(f"{req.method} {req.url}")
        return route.abort()

    launch = {}
    if engine.name == "chromium" and not Path(engine.executable_path).exists():
        launch["channel"] = "chrome"
    browser = engine.launch(**launch)
    try:
        page = browser.new_page(service_workers="block", reduced_motion="reduce",
                                viewport={"width": 1360, "height": 850})
        page.context.route("**/*", serve)
        page.on("pageerror", lambda exc: errors.append(str(exc)))
        page.set_default_timeout(5000)
        loc = page.locator

        def language(code):
            page.evaluate("async code => (await import('/assets/i18n.js')).setLanguage(code)", code)
            expect(loc("html")).to_have_attribute("lang", code)

        def nav(key):
            menu_item(page, key).click()

        def close():
            expect(loc("body.busy")).to_have_count(0)
            page.keyboard.press("Escape")
            expect(loc("#sheet")).not_to_be_visible()

        page.goto(ORIGIN + "/#apps", wait_until="networkidle")
        expect(loc("main h1")).to_have_text("应用中心")
        language("en")
        for selector in (".sidebar", "#app-center"):
            expect(loc(selector)).not_to_contain_text(re.compile("[一-鿿]"))
        expect(loc("#apps-search")).to_have_accessible_name("Search apps")
        loc("#apps-search").fill("payments")
        expect(loc(".app-row")).to_have_count(1)
        loc("[data-do=apps-enable]").click()
        expect(loc("#sheet-title")).to_have_text("Enable “Online payments”")
        expect(loc("#sheet")).to_contain_text("Also enable Users and plans")
        language("zh-CN")
        expect(loc("#sheet-title")).to_have_text("启用「在线支付」")
        expect(loc("#apps-search")).to_have_value("payments")
        close()
        language("en")
        loc("[data-do=apps-downloads]").click()
        expect(loc("#sheet-title")).to_have_text("China mirrors and offline installation")
        loc("[name=releaseHost]").fill(ORIGIN)
        loc("[name=releaseTunnel]").check()
        loc("[name=release]").select_option("v2.0.0")
        expect(loc("#mirror-command")).to_have_count(0)
        expect(loc("#mirror-steps .warn")).to_contain_text("mirror-only support")
        loc("[name=release]").select_option("v2.1.0")
        loc("[name=role]").select_option("docker")
        expect(loc("[name=role] option:checked")).to_have_text("Offline Docker image")
        command = loc("#mirror-command").input_value()
        assert "sh load-image.sh" in command and ORIGIN + "/releases" in command
        language("zh-CN")
        expect(loc("[name=role] option:checked")).to_have_text("Docker 离线镜像")
        expect(loc("#mirror-command")).to_have_value(command)
        close()
        language("en")
        replies["releases"] = []
        loc("[data-do=apps-downloads]").click()
        expect(loc("#sheet h3")).to_have_text(["Serve files locally", "Fully offline"])
        expect(loc("#mirror-prepare")).to_have_accessible_name("Prepare mirror directory")
        expect(loc("#sheet")).not_to_contain_text(re.compile("[一-鿿]"))
        close()
        nav("groups")
        expect(loc(".group-info strong")).to_have_text("入口组")
        loc(".group-info").click()
        expect(loc("#sheet-title")).to_have_text("入口组")
        close()
        nav("member-rollout")
        expect(loc("#member-rollouts .empty h2")).to_have_text("No rollout history")
        nav("target-policy")
        expect(loc("#target-results strong")).to_have_text("禁止转发目标")
        loc("[data-target-action]").check()
        expect(loc("#target-batch button")).to_have_text("Preview deactivation · 1")
        language("zh-CN")
        expect(loc("[data-target-action]")).to_be_checked()
        language("en")
        expect(loc("[data-target-action]")).to_be_checked()
        nav("plugins")
        expect(loc(".plugin-count small")).to_have_text("Plugins · 1 / 1")
        expect(loc(".plugin-package h2")).to_have_text("应用中心")
        expect(loc(".plugin-package p")).to_have_text("搜索插件")
        loc("[data-do=plugin-signed]").click()
        expect(loc("#sheet-title")).to_have_text("Import signed bundle")
        close()
        loc("[data-do=plugin-view]").click()
        expect(loc("#sheet-title")).to_have_text("应用中心")
        expect(loc("#sheet h3")).to_have_text("Node health")
        expect(loc("#sheet strong")).to_have_text("登录")
        close()
        nav("assistant")
        expect(loc("#assistant-mode")).to_contain_text("Your question stays in the browser")
        loc("[data-do=assistant-settings]").click()
        expect(loc("#sheet h3")).to_have_text(["Model providers", "Read-only MCP"])
        expect(loc("[data-do=assistant-model-new]")).to_have_text("Add provider")
        expect(loc("[data-do=assistant-mcp-policy]")).to_have_text("MCP access")
        close()
        nav("sources")
        loc("[data-do=sources-start]").click()
        expect(loc("#sheet-title")).to_have_text("Start source collection")
        expect(loc("[name=regions]")).to_have_value("192.0.2.0/24 保存")
        close()
        nav("bulletins")
        expect(loc("#bulletin-board h2")).to_have_text("Announcements · 1")
        loc("[data-do=bulletin-edit]").click()
        expect(loc("[name=audience] option:checked")).to_have_text("All customers")
        language("zh-CN")
        expect(loc("[name=audience] option:checked")).to_have_text("全部客户")
        language("en")
        expect(loc("[name=audience]")).to_have_value("all")
        expect(loc("[name=title]")).to_have_value("重要公告")
        expect(loc("[name=body]")).to_have_value("来源分析")
        close()
        page.set_viewport_size({"width": 360, "height": 780})
        page.goto(ORIGIN + "/portal", wait_until="networkidle")
        expect(loc("#portal-nav")).not_to_contain_text(re.compile("[一-鿿]"))
        expect(loc("#portal-bulletin strong")).to_have_text("Important announcement")
        loc("#portal-bulletin button").click()
        expect(loc("#bulletin-inbox h3")).to_have_text("Customer announcements · 1 unread")
        expect(loc("[data-do=bulletin-read]")).to_have_text("Mark as read")
        for lang in ("zh-CN", "en"):
            language(lang)
            expect(loc("#bulletin-inbox article strong")).to_have_text("重要公告")
            expect(loc("#bulletin-inbox article p")).to_have_text("来源分析")
            assert page.evaluate("document.documentElement.scrollWidth <= innerWidth + 1")
        loc('#portal-nav [data-id=plans]').click()
        loc("[data-do=buy]").click()
        expect(loc("#sheet h3")).to_have_text("购买周期")
        loc("[name=period_days]").select_option("30")
        loc("[name=quantity]").fill("2")
        expect(loc("#buy-subtotal")).to_have_text("30 days × 2 = 60 days · Before discounts ¥7.00")
        language("zh-CN")
        expect(loc("#buy-subtotal")).to_have_text("30 天 × 2 期，共 60 天 · 抵扣前合计 ¥7.00")
        expect(loc("[name=period_days]")).to_have_value("30")
        expect(loc("[name=quantity]")).to_have_value("2")
        close()
        assert not errors, errors
        print(f"{engine.name}: {len(replies['apps']['apps'])} apps, mirrors, groups, destination policy, "
              "plugins, assistant, sources, announcements, plan periods and protected text passed")
    finally:
        browser.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="chromium")
    choice = parser.parse_args().browser
    with sync_playwright() as playwright:
        for name in (["chromium", "webkit"] if choice == "both" else [choice]):
            exercise(getattr(playwright, name))
