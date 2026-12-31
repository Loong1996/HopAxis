#!/usr/bin/env python3
"""Verify Node delivery, single-Node selection and SSH handoff with no live network."""
import argparse
from pathlib import Path

from playwright.sync_api import expect, sync_playwright

from test_i18n import CSP, DASHBOARD
from test_modules import check_layout
from test_ui import launch

ORIGIN = "https://panel.example.test"
TARGET = "v2.9.1"
# Inert text only. Include markup, quotes and a translatable label to catch mutations.
COMMAND = "# 模拟升级 · 面板补包\n# <test>& 'probe' " + "node-arch " * 24 + "\n# end\n"


def fixtures():
    clients = [
        ("legacy", "v2.7.0"), ("modern", "v2.9.0"), ("current", TARGET), ("compose", "v2.9.0"),
        ("busy", "v2.9.0"), ("offline", "v2.9.0"), ("diverged", "v2.9.0"), ("disabled", "v2.9.0"),
    ]
    nodes, states = [], []
    for key, version in clients:
        drivers = ["native", "maint-v1"]
        if key != "disabled":
            drivers.append("updates-v1")
        if key != "legacy":
            drivers += ["update-delivery-v1", "ix-source-v1"]
        if key == "compose":
            drivers += ["docker-updates-v1", "delivery-host-legacy"]
        nodes.append(dict(id=key, name="节点 " + key, address=key+".example.test"))
        states.append(dict(id=key, version=version, enrolled=True, online=key != "offline", drivers=drivers,
                           diverged=key == "diverged", update=dict(busy=key == "busy", previous="v2.6.3")))
    template = dict(id="path", name="中转模板", protocol="both", driver="native",
                    paths=[dict(entry="legacy", hops=["modern"])], allow=["192.0.2.0/24"])
    source = {"key": "fixture", "from": "legacy", "to": "modern", "family": "IPv4",
              "host": nodes[0]["address"], "dns": ["192.0.2.73"], "issue": "legacy", "missing": ["legacy"]}
    jobs = []
    for index, kind in enumerate(["panel-fill", "github", "cache", "panel", "local", "mirror", "previous", "host"]):
        download = dict(id=f"job-{index}", source=kind, phase="fetch", image=index == 0,
                        arch="arm64" if index == 0 else "amd64", bytes=5242880)
        if kind != "github":
            download["total"] = 20971520
        else:
            download["fallback"] = "panel"
        jobs.append(dict(id=download["id"], node="modern", action="upgrade", version=TARGET,
                         created="2026-01-02T03:04:05Z", status="pending" if index < 2 else "succeeded",
                         result="", download=download))
    jobs.append(dict(id="unreported", node="legacy", action="upgrade", version=TARGET,
                     created="2026-01-02T03:04:05Z", status="pending", result=""))
    return {
        "state": dict(revision=4, version=TARGET, catalog=dict(nodes=nodes, templates=[template]), nodes=states),
        "public/theme": {}, "maintenance": jobs, "ix-sources?template=path": dict(revision=4, items=[source]),
    }


def exercise(browser, engine, shots):
    replies, writes, errors = fixtures(), [], []
    page = browser.new_page(locale="zh-CN", reduced_motion="reduce", service_workers="block",
                            viewport={"width": 1280, "height": 840})
    page.add_init_script("""Object.defineProperty(navigator, 'clipboard', {value: {
      writeText: async text => { window.copiedCommand=text }
    }})""")
    page.on("pageerror", lambda e: errors.append(str(e)))
    page.set_default_timeout(6000)

    def serve(route):
        r = route.request
        if r.url.startswith(ORIGIN+"/"):
            path = r.url[len(ORIGIN)+1:]
            if r.method == "GET":
                if not path:
                    return route.fulfill(path=DASHBOARD/"index.html", headers={"Content-Security-Policy": CSP})
                if path.startswith("assets/") and path.count("/") == 1 and (DASHBOARD/path).is_file():
                    return route.fulfill(path=DASHBOARD/path)
                if path.startswith("api/v2/") and path[7:] in replies:
                    return route.fulfill(json=replies[path[7:]])
            if r.method == "POST" and path in ("api/v2/maintenance", "api/v2/maintenance/ssh"):
                writes.append((path[7:], r.post_data_json))
                if path.endswith("/ssh"):
                    return route.fulfill(json=dict(command=COMMAND, expires="2030-01-01T10:10:10Z"))
                return route.fulfill(json={})
        errors.append((r.method, r.url))
        return route.abort()

    page.context.route("**/*", serve)
    loc = page.locator
    submit = loc("#sheet [type=submit]")
    consent = loc("#sheet [name=confirm]")
    accel = loc("#sheet [name=accelerate]")

    def check(stage):
        assert not errors, errors
        for width in (1280, 360, 320):
            page.set_viewport_size({"width": width, "height": 800})
            check_layout(page)
            overflow = page.evaluate("""() => [...document.querySelectorAll(
                '.node-delivery, .maintenance-work, #version-choices, .copy-field'
            )].filter(e=>e.clientWidth && e.scrollWidth>e.clientWidth+2)
              .map(e=>[e.id||e.className,e.clientWidth,e.scrollWidth])""")
            if shots and width != 360:
                page.screenshot(path=shots/f"{engine}-{stage}-{width}.png")
            assert not overflow, (stage, width, overflow)
        assert not errors, errors

    def click(selector):
        loc(selector).click()
        expect(loc("body.busy")).to_have_count(0)

    page.goto(ORIGIN+"/#maintenance", wait_until="networkidle")
    assert not errors, errors
    progress = loc("#maintenance-jobs progress")
    expect(progress).to_have_count(1)
    expect(progress).to_have_attribute("max", "20971520")
    expect(progress).to_have_attribute("value", "5242880")
    rows = loc("#maintenance-jobs .node-delivery")
    expect(rows).to_have_count(8)
    for i, source in enumerate(["面板补包", "GitHub 直连", "节点已验缓存", "面板缓存",
                                "本机离线目录", "自定义镜像", "本机上一版", "宿主机缓存"]):
        expect(rows.nth(i)).to_contain_text(source)
    expect(rows.first).to_contain_text("25%")
    expect(rows.first).to_contain_text("arm64 · Docker")
    expect(rows.nth(1)).to_contain_text("amd64 · Node")
    expect(rows.nth(1)).to_contain_text("上一来源未命中")
    expect(rows.nth(1)).to_contain_text("5 MiB")
    expect(loc("#maintenance-jobs")).to_contain_text("等待节点上报下载进度")
    rows.first.scroll_into_view_if_needed()
    check("progress")
    replies["maintenance"][0]["download"]["bytes"] = 10485760
    expect(rows.first).to_contain_text("50%", timeout=5500)

    click('[data-do=maintain][data-id=upgrade]')
    expect(loc("#sheet [name=version]")).to_have_value(TARGET)
    expect(loc("#version-choices [name=ids]")).to_have_count(4)
    expect(loc("#version-choices [value=current]")).to_be_disabled()
    expect(loc("#version-choices")).to_contain_text("旧节点沿用本机源")
    expect(loc("#version-choices")).to_contain_text("请先升级 Compose 宿主更新服务")
    expect(accel).not_to_be_checked()
    loc('#version-choices [value=modern]').check()
    consent.check()
    accel.check()
    expect(consent).not_to_be_checked()
    check("batch")
    consent.check()
    submit.click()
    expect(loc("#sheet[open]")).to_have_count(0)
    assert writes == [("maintenance", {"action": "upgrade", "nodes": ["modern"], "version": TARGET,
                                        "expected": {"modern": {"current": "v2.9.0", "previous": "v2.6.3"}},
                                        "accelerate": True})], writes

    # Inspect an existing path. Only the selected legacy node can be upgraded from this warning.
    page.goto(ORIGIN+"/#templates", wait_until="networkidle")
    click('[data-do=inspect-templates][data-id=path]')
    loc("[data-ix-details] summary").click()
    expect(loc("[data-ix-body]")).to_contain_text("节点 legacy")
    click('[data-do=ix-upgrade][data-id=legacy]')
    expect(loc("#version-choices [name=ids]")).to_have_count(1)
    legacy = loc("#version-choices [name=ids][value=legacy]")
    expect(legacy).to_be_enabled()
    legacy.check()
    expect(accel).not_to_be_checked()
    check("single")
    consent.check()
    submit.click()
    expect(loc("#sheet[open]")).to_have_count(0)
    assert writes[1:] == [("maintenance", {"action": "upgrade", "nodes": ["legacy"], "version": TARGET,
                                            "expected": {"legacy": {"current": "v2.7.0", "previous": "v2.6.3"}}})]
    expect(loc("[data-do=ssh-upgrade]")).to_be_visible()
    click("[data-do=ssh-upgrade]")
    expect(loc("#sheet [name=origin]")).to_have_value(ORIGIN)
    expect(loc("#sheet [name=version]")).to_have_value(TARGET)
    expect(accel).not_to_be_checked()
    loc("#sheet [name=node]").select_option("modern")
    submit.click()
    expect(loc("#sheet-error")).to_be_visible()
    assert len(writes) == 2
    consent.check()
    accel.check()
    expect(consent).not_to_be_checked()
    loc("#sheet [name=version]").fill(TARGET[1:])
    consent.check()
    submit.click()
    command = loc("#ssh-upgrade-command")
    expect(command).to_have_value(COMMAND)
    assert writes[2:] == [("maintenance/ssh", dict(node="modern", current="v2.9.0", version=TARGET,
                                                   accelerate=True, origin=ORIGIN, confirm=True))], writes
    check("ssh")
    click('[data-do=copy][data-id=ssh-upgrade-command]')
    assert page.evaluate("window.copiedCommand") == COMMAND
    assert not page.evaluate("JSON.stringify([localStorage,sessionStorage]).includes('node-arch')")
    click("#sheet [data-do=close]")
    expect(command).to_have_count(0)
    page.evaluate("async () => (await import('/assets/i18n.js')).setLanguage('en')")
    expect(loc("[data-do=ssh-upgrade]")).to_contain_text("Upgrade over SSH")
    expect(rows.first).to_contain_text("Panel fetching missing files")
    expect(loc("[data-do=host-origin]").first).to_have_text("Management endpoint")
    expect(loc("[data-do=host-removal]").first).to_have_text("Removal preflight")
    check("english")
    click('[data-do=maintain][data-id=upgrade]')
    expect(loc("#version-choices")).to_contain_text("Upgrade the Compose host updater first")
    expect(loc("#version-choices")).to_contain_text("This older node still uses its local update sources")
    expect(loc("#sheet")).to_contain_text("Try GH-Proxy for missing panel files")
    check("english-batch")
    click("#sheet [data-do=close]")
    click("[data-do=ssh-upgrade]")
    expect(loc("#sheet-title")).to_have_text("Upgrade over SSH")
    expect(loc("#sheet [name=origin]")).to_have_value(ORIGIN)
    expect(loc("#sheet")).to_contain_text("Panel URL reachable from the node")
    check("english-ssh")
    assert len(writes) == 3 and not errors, errors
    page.close()
    print("PASS", engine, "delivery sources, progress, legacy selection, acceleration, SSH, clipboard, zh/en, 320–1280")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="both")
    parser.add_argument("--shots", type=Path)
    options = parser.parse_args()
    if options.shots:
        options.shots.mkdir(parents=True, exist_ok=True)
    with sync_playwright() as pw:
        for browser_name in ("chromium", "webkit") if options.browser == "both" else [options.browser]:
            active = launch(pw, browser_name)
            try:
                exercise(active, browser_name, options.shots)
            finally:
                active.close()
