#!/usr/bin/env python3
"""Run the real dashboard against in-memory DDNS responses, with no network."""
import argparse
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

from test_modules import check_layout
from test_ui import launch

DASHBOARD = Path(__file__).resolve().parents[1] / "internal" / "dashboard"


def exercise(browser, width):
    page = browser.new_page(viewport={"width": width, "height": 780}, locale="zh-CN")
    page.set_default_timeout(5000)
    errors = []
    page.on("pageerror", lambda exc: errors.append(str(exc)))
    rules = []
    sources = {'test': 'webhook'}
    vault = []
    catalog = {
        "nodes": [
            {"id": "a", "name": "上海", "address": "192.0.2.1"},
            {"id": "b", "name": "北京", "address": "2001:db8::1"},
        ],
        "entry_groups": [{"id": "east", "name": "华东入口", "nodes": ["b", "a"]}],
        "services": [{"id": "svc", "name": "业务线路"}],
    }

    def respond(route):
        if route.request.url == "https://127.0.0.1" + "/api/v2/public/theme" and route.request.method == "GET":
            return route.fulfill(json={})
        req = route.request
        path = urlsplit(req.url).path
        if path == "/":
            return route.fulfill(path=DASHBOARD / "index.html")
        if path.startswith("/assets/") and ".." not in path:
            return route.fulfill(path=DASHBOARD / path[1:])
        if path == "/api/v2/state":
            return route.fulfill(json={"catalog": catalog, "revision": 1, "version": "test"})
        if path == "/api/v2/dns/profiles" and req.method == "POST":
            data = req.post_data_json
            key = 'panel/' + data['name']
            assert data['confirm'] and key == 'panel/office'
            if data.get('delete'):
                assert data['version'] == 1 and not rules
                del sources[key]
            else:
                assert data['version'] == 0
                assert data['credential'] == {'provider': 'dnspod', 'key': 'mock-key', 'secret': 'mock-value'}
                sources[key] = 'dnspod'
            vault.append(key)
            return route.fulfill(json={'version':len(vault)})
        if path == "/api/v2/dns":
            if req.method == "GET":
                return route.fulfill(json={"profiles":sources,"rules":rules,"editable":[k for k in sources if k.startswith('panel/')],"profile_revision":len(vault)})
            rule = {**req.post_data_json, "id": "unit"}
            rules[:] = [{"rule": rule}]
            return route.fulfill(json=rule)
        if path == "/api/v2/dns/unit/sync":
            msg = "AAAA 无可发布的健康地址，保留 DNS 原值"
            rules[0].update(error=msg, results={
                "A": {"published": [{"node": "a", "address": "192.0.2.1"}]},
                "AAAA": {"members": [{"node": "b", "reason": "尚未确认线路监听已应用"}]},
            })
            return route.fulfill(status=502, json={"error": msg})
        if path == "/api/v2/dns/unit" and req.method == "DELETE":
            rules.clear()
            return route.fulfill(json={})
        errors.append(req.url)
        return route.abort()

    page.route("**/*", respond)
    page.goto("https://127.0.0.1/#dns", wait_until="networkidle")
    loc = page.locator
    expect(loc("#dns-list")).to_contain_text("暂无记录")
    loc("[data-do=new-dns]").click()
    check_layout(page)
    def field(key):
        return loc(f"#sheet [name={key}]")

    submit = loc("#sheet button[type=submit]")
    field("zone").fill("EXAMPLE.ORG")
    field("record").fill("edge")
    field("dns-picker").select_option("a")
    field("dns-picker").select_option("b")
    loc("#sheet [data-do=move-dns]").click()
    expect(loc("#dns-priority .dns-choice").first).to_contain_text("北京")
    field("entry_group").select_option("east")
    expect(loc("#dns-priority button")).to_have_count(0)
    field("family").select_option("A+AAAA")
    field("max_answers").fill("2")
    submit.click()
    expect(loc("#sheet-error")).to_contain_text("绑定")
    field("service_id").select_option("svc")
    field("probe").select_option("ping")
    field("fail_seconds").fill("120")
    field("recover_seconds").fill("60")
    field("no_failback").check()
    field("enabled").check()
    submit.click()
    expect(loc("#dns-list")).to_contain_text("edge.example.org · A+AAAA")
    assert rules[0]["rule"] == {
        "id": "unit", "zone": "example.org", "name": "edge", "profile": "test",
        "nodes": [], "entry_group": "east", "family": "A+AAAA", "max_answers": 2,
        "service_id": "svc", "probe": "ping", "fail_seconds": 120, "recover_seconds": 60,
        "no_failback": True, "enabled": True,
    }
    loc("[data-do=edit-dns]").click()
    expect(field("probe")).to_have_value("ping")
    expect(field("no_failback")).to_be_checked()
    check_layout(page)
    loc("#sheet [data-do=close]").click()
    loc("[data-do=sync-dns]").click()
    submit.click()
    expect(loc("#sheet-error")).to_contain_text("保留 DNS 原值")
    loc("#sheet [data-do=close]").click()
    expect(loc("#dns-list")).to_contain_text("192.0.2.1")
    loc("#dns-list summary", has_text="AAAA").click()
    expect(loc("#dns-list .dns-choice")).to_contain_text("尚未确认线路监听已应用")
    check_layout(page)
    loc("[data-do=delete-dns]").click()
    submit.click()
    expect(loc("#dns-list")).to_contain_text("暂无记录")
    loc('[data-do=dns-profiles]').click()
    loc('[data-do=new-dns-profile]').click()
    field('provider').select_option('dnspod')
    field('profile_name').fill('office')
    field('key').fill('mock-key')
    field('secret').fill('mock-value')
    check_layout(page)
    submit.click()
    expect(loc('#sheet')).not_to_be_visible()
    assert vault == ['panel/office']
    loc('[data-do=new-dns]').click()
    field('profile').select_option('panel/office')
    field('zone').fill('example.org')
    field('record').fill('dual')
    field('family').select_option('A+AAAA')
    field('max_answers').fill('4')
    field('entry_group').select_option('east')
    field('address_only').check()
    loc('#sheet summary',has_text='TTL').click()
    field('ttl').fill('600')
    field('line').fill('默认')
    field('line_id').fill('0')
    check_layout(page)
    submit.click()
    expect(loc('#dns-list')).to_contain_text('dual.example.org')
    assert rules[0]['rule']['address_only'] and not rules[0]['rule']['service_id']
    assert rules[0]['rule']['ttl']==600 and rules[0]['rule']['line_id']=='0'
    assert 'mock-key' not in page.content() and 'mock-value' not in page.content()
    loc('[data-do=delete-dns]').click()
    submit.click()
    expect(loc('#dns-list')).to_contain_text('暂无记录')
    loc('[data-do=dns-profiles]').click()
    loc('[data-do=delete-dns-profile]').click()
    submit.click()
    expect(loc('#sheet')).not_to_be_visible()
    assert len(vault)==2 and len(sources)==1 and not rules and not errors, errors
    page.close()
    print(f"DNS groups dashboard {width}px passed")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browser", default="chromium", choices=["chromium", "firefox", "webkit"])
    args = parser.parse_args()
    with sync_playwright() as p:
        browser = launch(p, args.browser)
        try:
            for width in (1280, 360):
                exercise(browser, width)
        finally:
            browser.close()
