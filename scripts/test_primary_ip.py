#!/usr/bin/env python3
"""Test address selection and same-member DDNS in the real, offline dashboard."""
import argparse
from datetime import datetime, timezone
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

from test_dns_groups import DASHBOARD
from test_modules import check_layout
from test_ui import launch


def exercise(browser, width, output):
    page = browser.new_page(viewport={"width": width, "height": 840}, locale="zh-CN")
    page.set_default_timeout(6000)
    errors = []
    page.on("pageerror", lambda error: errors.append(str(error)))
    stamp = datetime.now(timezone.utc).isoformat()
    v6 = "2001:db8:1abc:2def:3bbb:4999:5444:6888"
    ips = ["192.0.2.5", "192.0.2.7"]
    item = {"id": "a", "name": "入口甲", "address": "edge.example.org", "egress_ip": "10.0.0.1",
            "primary_ipv4": "192.0.2.99", "primary_ipv6": v6, "bind": "",
            "reachable_from": {"b": "ix-b.example.org"}, "nat": [{"port": 1024, "external": 18080}]}
    catalog = {
        "nodes": [item, {"id": "b", "name": "入口乙", "address": "2001:db8::2"}],
        "entry_groups": [{"id": "east", "name": "华东入口", "nodes": ["a", "b"]}],
        "services": [{"id": "svc", "name": "业务线路"}],
    }
    resources = {"public": [*ips, v6], "addresses": [*ips, "10.0.0.1", v6], "sampled_at": stamp,
                 "primary": {"ipv4": {"candidates": [*ips, "10.0.0.1"], "selected": ips[0], "fallback": True},
                             "ipv6": {"candidates": [v6], "selected": v6}}}
    state = {"version": "unit", "revision": 1, "catalog": catalog,
             "nodes": [{"id": "a", "online": True, "enrolled": True, "resources": resources}]}
    exit_requests = []
    previews = []
    rules = []

    def respond(route):
        req = route.request
        url = urlsplit(req.url)
        path = url.path
        if url.netloc != "127.0.0.1":
            errors.append(req.url)
            return route.abort()
        if path == "/":
            return route.fulfill(path=DASHBOARD / "index.html")
        if path.startswith("/assets/") and ".." not in path:
            return route.fulfill(path=DASHBOARD / path[1:])
        if path == "/api/v2/plugins/sidebar" and req.method == "GET":
            return route.fulfill(json=[])
        if path == "/api/v2/management-traffic/live" and req.method == "POST":
            assert req.post_data_json == {"nodes": ["a"]}
            return route.fulfill(json={"nodes": state["nodes"]})
        if path == "/api/v2/hosts/a/public-exit" and req.method == "GET":
            exit_requests.append(path)
            return route.fulfill(json={"revision": 1, "identity": "fixture", "ipv4": False, "ipv6": False})
        if path == "/api/v2/public/theme":
            return route.fulfill(json={})
        if path == "/api/v2/state":
            return route.fulfill(json=state)
        if path == "/api/v2/plans" and req.method == "POST":
            previews.append(req.post_data_json["catalog"]["nodes"][0])
            return route.fulfill(json={"id": "test", "plan": {"changes": ["更新资源目录，不改变当前监听"]}})
        if path == "/api/v2/dns":
            if req.method == "GET":
                return route.fulfill(json={"profiles": {"unit": "webhook"}, "rules": rules})
            rule = {**req.post_data_json, "id": "unit"}
            rules[:] = [{"rule": rule, "active_member": "a", "results": {
                "A": {"published": [{"node": "a", "address": ip} for ip in ips]},
                "AAAA": {"cleared": True, "note": "已清理本任务在该地址族的旧记录", "last": stamp},
            }}]
            return route.fulfill(json=rule)
        errors.append(req.url)
        return route.abort()

    def shot(name):
        check_layout(page)
        if output:
            output.mkdir(parents=True, exist_ok=True)
            page.screenshot(path=output / f"{name}-{width}.png")

    try:
        page.route("**/*", respond)
        page.goto("https://127.0.0.1/#resources", wait_until="networkidle")
        loc = page.locator

        def field(name):
            return loc(f"#sheet [name={name}]")

        submit = loc("#sheet button[type=submit]")
        close = loc("#sheet [data-do=close]")
        loc("[data-do=inspect-nodes][data-id=a]").click()
        expect(loc("#sheet")).to_contain_text("临时回退，等待 192.0.2.99 恢复")
        shot("primary-detail")
        loc("#sheet [data-do=edit-nodes]").click()
        loc("#primary-settings summary").click()
        expect(field("primary_ipv4")).to_have_value("192.0.2.99")
        expect(field("primary_ipv6")).to_have_value(v6)
        expect(field("address")).to_have_value("edge.example.org")
        expect(loc("[data-primary-state=ipv4]")).to_contain_text(ips[0])
        assert not exit_requests
        loc("[data-public-exit]").click()
        expect(field("ipv4")).not_to_be_checked()
        expect(field("ipv6")).not_to_be_checked()
        expect(loc("[data-copy-exit]")).to_have_count(0)
        loc("#sheet [data-do=back]").click()
        assert len(exit_requests) == 1
        shot("primary-editor")
        field("primary_ipv4").select_option(ips[1])
        field("primary_ipv6").select_option("custom")
        field("primary_ipv6_manual").fill("2001:db8::3")
        expect(loc("[data-primary-apply=ipv6]")).to_be_hidden()
        expect(field("address")).to_have_value("edge.example.org")
        submit.click()
        expect(loc("#sheet-title")).to_have_text("变更预览")
        expect(loc("#sheet .preview-title")).to_contain_text("2001:db8::3")
        expect(loc("#sheet .preview-title")).to_contain_text(ips[1])
        saved = previews[-1]
        for key in ("address", "egress_ip", "reachable_from", "nat", "bind"):
            assert saved[key] == item[key], (key, saved)
        assert saved["primary_ipv4"] == ips[1] and saved["primary_ipv6"] == "2001:db8::3"
        loc("#sheet [data-do=back]").click()
        loc("[data-primary-apply=ipv4]").click()
        expect(field("address")).to_have_value(ips[1])
        expect(field("reach_b")).to_have_attribute("placeholder", ips[1])
        expect(field("reach_b")).to_have_value("ix-b.example.org")
        field("primary_ipv6").select_option("")
        submit.click()
        expect(loc("#sheet-title")).to_have_text("变更预览")
        assert previews[-1]["address"] == ips[1] and "primary_ipv6" not in previews[-1]
        close.click()

        page.goto("https://127.0.0.1/#dns", wait_until="networkidle")
        loc("[data-do=new-dns]").click()
        expect(field("same_member")).to_be_hidden()
        field("zone").fill("example.org")
        field("record").fill("edge")
        field("entry_group").select_option("east")
        field("service_id").select_option("svc")
        field("family").select_option("A+AAAA")
        field("same_member").check()
        field("clear_missing").check()
        field("interfaces_only").check()
        field("max_answers").fill("4")
        field("all_addresses").check()
        field("fail_seconds").fill("120")
        field("recover_seconds").fill("180")
        field("enabled").check()
        field("same_member").scroll_into_view_if_needed()
        shot("dns-same-member")
        field("all_addresses").uncheck()
        submit.click()
        expect(loc("#sheet-error")).to_contain_text("同步全部")
        field("all_addresses").check()
        submit.click()
        expect(loc("#dns-list")).to_contain_text("最近确认成员")
        flags = ["interfaces_only", "same_member", "all_addresses", "clear_missing"]
        assert all(rules[0]["rule"][k] for k in flags)
        loc("#dns-list summary", has_text="AAAA").click()
        expect(loc("#dns-list")).to_contain_text("已清理本任务")
        shot("dns-results")
        loc("[data-do=sync-dns]").click()
        expect(loc("#sheet")).to_contain_text("允许清理")
        close.click()
        loc("[data-do=edit-dns]").click()
        for key in flags:
            expect(field(key)).to_be_checked()
        field("family").select_option("A")
        field("max_answers").fill("1")
        submit.click()
        expect(loc("#dns-list")).to_contain_text("edge.example.org · A")
        assert not any(k in rules[0]["rule"] for k in flags[1:])
        assert not errors, errors
        print(f"Primary addresses and same-member DDNS passed at {width}px")
    finally:
        page.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browser", default="chromium", choices=["chromium", "webkit", "firefox"])
    parser.add_argument("--screenshots", type=Path)
    args = parser.parse_args()
    with sync_playwright() as p:
        browser = launch(p, args.browser)
        try:
            for width in (1280, 360):
                exercise(browser, width, args.screenshots)
        finally:
            browser.close()
