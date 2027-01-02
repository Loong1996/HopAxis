"""Release indicator and in-place checks in the packaged admin UI with a local update fixture."""

import argparse
from pathlib import Path
import secrets
import socket
import tempfile
from playwright.sync_api import expect, sync_playwright
from test_ui import launch, running, spare_port
from test_channel_listeners import wait, reachable


def exercise(binary, engine, out):
    with tempfile.TemporaryDirectory() as tmp, sync_playwright() as pw:
        password = secrets.token_urlsafe(22)
        port = spare_port(socket.AF_INET)
        addr = f"127.0.0.1:{port}"
        origin = "https://" + addr
        with running(
            binary.resolve(), ["controller", "--data", tmp, "--listen", addr], HOPAXIS_ADMIN_PASSWORD=password
        ):
            wait(lambda: reachable(port), "server")
            browser = launch(pw, engine)
            page = browser.new_page(
                ignore_https_errors=True,
                service_workers="block",
                locale="zh-CN",
                reduced_motion="reduce",
                viewport={"width": 1380, "height": 900},
            )
            page.set_default_timeout(7500)
            errors = []
            page.on("pageerror", lambda e: errors.append(str(e)))
            loc = page.locator
            page.goto(origin + "/admin#secure-channels", wait_until="networkidle")
            loc("#password").fill(password)
            loc("#login button[type=submit]").click()
            btn = loc(".side-panel .panel-version")
            expect(btn).to_be_visible()
            expect(loc(".side-panel [data-do=refresh]")).to_have_count(0)
            expect(btn.locator("i")).to_have_attribute("data-release", "unknown")
            version = btn.inner_text()
            state = "current"
            hits = []
            future = "v2.99.0"

            def mock(route):
                method = route.request.method
                op = route.request.url.split("/api/v2/updates")[-1]
                hits.append((method, op))
                if op == "/preview":
                    route.fulfill(
                        json=dict(current=version, version=future, ticket="fake", revision=0, sync_host=True)
                    )
                    return
                assert op in ("", "/check")
                offer = state in ("available", "important")
                route.fulfill(
                    json=dict(
                        current=version,
                        release_state=state,
                        connected=True,
                        sync_host=True,
                        supported=True,
                        index="offline",
                        available=offer,
                        host=dict(mode="docker", phase="idle", version=version, source="offline"),
                        settings=dict(
                            revision=1,
                            automatic=False,
                            checked_at="2027-01-01T00:00:00Z",
                            release=dict(
                                tag_name=future if offer else version,
                                body="## 重要功能更新\n\n支持按需发布 Docker 管理端口，修复旧节点地址切换和 Windows 显示缩放。",
                            ),
                        ),
                    )
                )

            page.route(origin + "/api/v2/updates**", mock)

            def shot(name):
                assert not errors, errors
                assert page.evaluate("document.documentElement.scrollWidth<=innerWidth")
                if out:
                    out.mkdir(parents=True, exist_ok=True)
                    page.screenshot(path=out / (engine + "-" + name + ".png"))

            btn.hover()
            card = loc("#version-card")
            expect(card).to_be_visible()
            expect(btn.locator("i")).to_have_attribute("data-release", "current")
            assert hits == [("GET", "")], hits
            state = "available"
            check = card.locator(".release-buttons button").first
            check.hover()
            page.wait_for_timeout(290)
            check.click()
            expect(btn.locator("i")).to_have_attribute("data-release", "available")
            state = "important"
            check.click()
            expect(btn.locator("i")).to_have_attribute("data-release", "important")
            shot("hover")
            card.locator(".primary").click()
            expect(loc("#sheet [name=confirm]")).to_be_visible()
            expect(loc("#sheet [name=password]")).to_have_count(0)
            assert not any(op == "/apply" for _, op in hits)
            page.keyboard.press("Escape")
            expect(loc("#sheet")).not_to_be_visible()
            loc(".quick-language [lang=en]").click()
            expect(loc("html")).to_have_attribute("lang", "en")
            expect(loc("main h1")).not_to_contain_text("节点管理通道")
            loc(".quick-language [lang=zh-CN]").click()
            page.set_viewport_size({"width": 1010, "height": 780})
            for layout in ("compact", "xboard", "qinglan", "top", "classic"):
                page.evaluate("l=>document.documentElement.dataset.themeLayout=l", layout)
                assert btn.evaluate(
                    "b=>b.querySelector('span').scrollWidth<=b.querySelector('span').clientWidth+1"
                ), layout
                assert loc(".base-tools").evaluate("b=>b.scrollWidth<=b.clientWidth+1"), layout
            btn.press("Enter")
            expect(card).to_be_visible()
            page.keyboard.press("Escape")
            expect(card).to_have_count(0)
            page.goto(origin + "/admin#updates", wait_until="networkidle")
            expect(loc("#updates .up-release")).to_be_visible()
            loc(".up-notes summary").first.click()
            page.evaluate(
                """()=>{window.original=[...['main','#updates','.up-release'].map(q=>document.querySelector(q))]}"""
            )
            state = "current"
            loc("main [data-do=updates-check]").click()
            expect(btn.locator("i")).to_have_attribute("data-release", "current")
            expect(loc(".up-notes").first).to_have_attribute("open", "")
            assert page.evaluate("window.original.every(e=>e.isConnected)")
            shot("checked")
            browser.close()
            print(
                "PASS",
                engine,
                "status, hover, one-click language, approval, keyboard, width and stable update DOM",
                flush=True,
            )


if __name__ == "__main__":
    arg = argparse.ArgumentParser(description=__doc__)
    arg.add_argument("--binary", type=Path, required=True)
    arg.add_argument("--out", type=Path)
    args = arg.parse_args()
    for engine in ("chromium", "webkit"):
        exercise(args.binary, engine, args.out)
