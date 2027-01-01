#!/usr/bin/env python3
"""Exercise packaged HopAxis console and real Node forwarding on loopback."""
import argparse
import contextlib
import os
from pathlib import Path
import secrets
import shlex
import socket
import socketserver
import subprocess
import tempfile
import threading
import time

from playwright.sync_api import expect, sync_playwright


def menu_item(page, key, scope=".sidebar"):
    """Reveal an authorized navigation item with the same controls as a user."""
    if scope == ".sidebar" and key in {"themes", "plugins", "market", "features"}:
        page.locator('.sidebar [data-id=more]').click()
        scope = ".feature-groups"
    if scope == "#portal-nav":
        # Navigation is mounted asynchronously after the login returns. On
        # small screens its disclosure depends on the signed-in theme CSS.
        expect(page.locator("#portal-nav")).to_be_attached()
        page.wait_for_function("""() => {
          const layout = document.documentElement.dataset.themeLayout
          if (!['qinglan','xboard'].includes(layout)) return true
          const sheet = document.querySelector('link[data-theme-sheet="'+layout+'"]')
          return sheet?.sheet && !!document.getElementById('theme-menu')
        }""")
        small = page.locator('#theme-menu[aria-expanded="false"]')
        if small.is_visible():
            small.click()
    item = page.locator(f'{scope} [data-id="{key}"]')
    body = item.evaluate("el => el.closest('.menu-items[hidden]')?.id")
    if body:
        page.locator(f'.menu-toggle[aria-controls="{body}"]').click()
        expect(page.locator("body.busy")).to_have_count(0)
    expect(item).to_be_visible()
    return item


class Echo(socketserver.BaseRequestHandler):
    def handle(self):
        while data := self.request.recv(16384):
            self.request.sendall(data)


def spare_port(*families):
    with contextlib.ExitStack() as closers:
        port = 0
        for family in families:
            host = "::1" if family == socket.AF_INET6 else "127.0.0.1"
            for proto in (socket.SOCK_STREAM, socket.SOCK_DGRAM):
                sock = closers.enter_context(socket.socket(family, proto))
                sock.bind((host, port))
                port = sock.getsockname()[1]
        return port


@contextlib.contextmanager
def running(binary, args, **env):
    clean = {k: v for k, v in os.environ.items() if not k.startswith("HOPAXIS_")}
    # Tests that supply a synthetic administrator credential exercise an
    # already-configured site. Explicit password-file fixtures can exercise
    # the real first-login wizard instead.
    with contextlib.ExitStack() as files:
        if args[0] == "controller" and env.get("HOPAXIS_ADMIN_PASSWORD") and "--password-file" not in args:
            initial = files.enter_context(tempfile.NamedTemporaryFile(mode="w"))
            initial.write(env.pop("HOPAXIS_ADMIN_PASSWORD"))
            initial.flush()
            env.update(HOPAXIS_ADMIN_PASSWORD_FILE=initial.name, HOPAXIS_UNATTENDED_SETUP="1")
        with subprocess.Popen(
            [binary, *args],
            env={**clean, "HOPAXIS_PROFILE":"full", **env},
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        ) as proc:
            try:
                yield proc
            finally:
                if proc.poll() is None:
                    proc.terminate()
                    try:
                        proc.wait(timeout=6)
                    except subprocess.TimeoutExpired:
                        proc.kill()


def launch(playwright, browser):
    engine = getattr(playwright, browser)
    options = {"headless": True}
    if browser == "chromium" and not Path(engine.executable_path).exists():
        options["channel"] = "chrome"
    return engine.launch(**options)


def exercise(args, engine, playwright):
    with contextlib.ExitStack() as stack:
        temp = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-ui-")))
        password = secrets.token_urlsafe(18)
        # Only local ephemeral TLS is used. No machine-wide trust changes.
        port = spare_port(socket.AF_INET)
        url = f"https://127.0.0.1:{port}"
        ctl = stack.enter_context(running(
            args.binary, ["controller", "--data", temp / "ctl", "--listen", f"127.0.0.1:{port}"],
            HOPAXIS_ADMIN_PASSWORD=password,
        ))
        browser = launch(playwright, engine)
        stack.callback(browser.close)
        page = browser.new_page(
            ignore_https_errors=True, locale="zh-CN", reduced_motion="reduce",
            viewport={"width": 1440, "height": 900}, color_scheme="light",
        )
        page.set_default_timeout(6000)
        errors = []
        page.on("pageerror", lambda exc: errors.append(str(exc)))
        page.on("request", lambda req: errors.append(req.url) if not req.url.startswith(url + "/") else None)
        page.on("console", lambda msg: errors.append(msg.text) if "Content Security Policy" in msg.text else None)
        loc = page.locator

        def shot(label):
            # Playwright's WebKit screenshot helper injects inline CSS. Keep the
            # console's CSP intact and run the same checks without screenshots.
            if args.screenshots and engine == "chromium":
                args.screenshots.mkdir(exist_ok=True, parents=True)
                page.wait_for_selector("#toast.visible", state="detached")
                page.screenshot(path=args.screenshots / f"{engine}-{label}.png", full_page=label!="mobile", caret="initial")

        def action(what, key=None):
            sel = f'[data-do="{what}"]'
            if key is not None:
                sel += f'[data-id="{key}"]'
            loc(sel + ":visible").first.click()

        def ready():
            page.wait_for_selector("body:not(.busy)", state="attached")
            if loc("#sheet-error:visible").count():
                raise AssertionError(page.inner_text("#sheet-error"))

        def field(name):
            return loc(f'#sheet [name="{name}"]:visible')

        def submit():
            loc('#sheet [type="submit"]').click()
            ready()

        def confirm():
            submit()
            expect(loc("#sheet-title")).to_have_text("变更预览")
            submit()

        def goto(name):
            if loc(".sidebar").is_visible():
                menu_item(page, name).click()
            elif name == "settings":
                action("page", "more")
                ready()
                menu_item(page, name, ".feature-groups").click()
            else:
                action("page", name)
            ready()

        def fit():
            assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), page.viewport_size
            assert page.evaluate("!document.querySelector('#sheet[open]') || "
                                 "document.querySelector('.sheet-body').scrollWidth <= "
                                 "document.querySelector('.sheet-body').clientWidth + 2")

        def verify(host):
            with socket.create_connection((host, entry), timeout=3) as client:
                payload = b"HopAxis loopback" * 256
                client.sendall(payload)
                with client.makefile("rb") as data:
                    assert data.read(len(payload)) == payload

        def node(name, address, pool=None):
            action("new-nodes")
            field("name").fill(name)
            field("address").fill(address)
            if pool:
                field("pool").fill(str(pool))
            loc("#sheet details").last.locator("summary").click()
            field("bind").fill(address)
            field("egress_ip").fill("127.0.0.1")
            if name == "广州 A":
                loc("#sheet details summary").filter(has_text="带宽限制").first.click()
                field("up_mbps").fill("120")
                field("down_mbps").fill("500")
                shot("node")
            confirm()
            expect(loc("#join-token")).to_have_count(0)
            expect(loc("#join-install [name=deploy]")).to_have_value("native")
            expect(loc("#join-install [name=manager]")).to_have_value("")
            loc("#join-install [name=manager]").fill(url)
            loc("#join-install [name=localTunnel]").check()
            action("join-issue")
            expect(loc("#join-token")).to_be_visible()
            token = temp / name
            token.write_text(loc("#join-token").input_value())
            token.chmod(0o600)
            command = shlex.split(loc("#join-linux").input_value())
            assert command[:2] == ["hopaxis", "node"]
            assert command[command.index("--controller")+1] == url
            assert "docker run" in loc("#join-docker").input_value()
            # Rebuild an allowlisted invocation, without executing shell output.
            identity = command[command.index("--id")+1]
            fingerprint = command[command.index("--fingerprint")+1]
            child = stack.enter_context(running(args.binary, [
                "node", "--data", temp / identity, "--id", identity,
                "--controller", url, "--fingerprint", fingerprint, "--token-file", token,
            ]))
            action("close")
            for _ in range(30):
                assert child.poll() is None
                action("refresh")
                ready()
                row = loc(f'[data-do="inspect-nodes"][data-id="{identity}"]')
                if row.count() and "在线" in row.first.inner_text():
                    break
                page.wait_for_timeout(200)
            else:
                raise AssertionError(f"{name} not enrolled")
            return identity

        for _ in range(100):
            assert ctl.poll() is None, "controller exited before listening"
            try:
                with socket.create_connection(("127.0.0.1", port), timeout=.2):
                    break
            except OSError:
                time.sleep(.05)

        page.goto(url + "/admin")
        page.wait_for_load_state("networkidle")
        shot("login")
        page.fill("#password", password)
        page.click('#login [type="submit"]')
        expect(loc(".welcome")).to_be_visible()
        shot("welcome")
        echo = stack.enter_context(socketserver.ThreadingTCPServer(("127.0.0.1", 0), Echo))
        threading.Thread(target=echo.serve_forever, daemon=True).start()
        stack.callback(echo.shutdown)
        target = f"127.0.0.1:{echo.server_address[1]}"
        entry, transit = spare_port(socket.AF_INET, socket.AF_INET6), spare_port(socket.AF_INET)
        assert entry != transit
        a = node("广州 A", "127.0.0.1")
        b = node("广州 B", "::1")
        ix = node("IX 甲", "127.0.0.1", transit)
        shot("nodes")
        goto("routes")
        action("new-services")
        field("template_name").fill("华南双入口")
        field("entry").select_option(a)
        action("add-hop")
        field("hop").select_option(ix)
        action("add-path")
        field("entry").last.select_option(b)
        loc('[data-do="add-hop"]').last.click()
        field("hop").last.select_option(ix)
        field("allow").fill("127.0.0.1, ::1")
        field("meter").select_option("transit")
        field("port").fill(str(entry))
        field("target").fill(target)
        field("name").fill("香港 01")
        loc("#sheet details summary").filter(has_text="带宽限制").first.click()
        field("up_mbps").fill("30")
        field("down_mbps").fill("90")
        shot("editor")
        submit()
        expect(loc("#sheet-title")).to_have_text("变更预览")
        expect(loc("#sheet")).to_contain_text("2 条路径共享")
        shot("preview")
        action("back")
        expect(field("target")).to_have_value(target)
        confirm()
        expect(loc(".station")).to_have_count(4, timeout=30000)
        verify("127.0.0.1")
        verify("::1")
        fit()
        expect(loc(".job-result.success")).to_contain_text("新建线路「香港 01」")
        expect(loc(".job-result")).to_contain_text("3 / 3 个节点已确认")
        shot("routes")
        action("job-details")
        expect(loc("#sheet-title")).to_have_text("变更记录")
        action("close")
        action("dismiss-result")
        expect(loc(".job-result")).to_have_count(0)
        page.fill("#search", "IX 甲")
        expect(loc(".service-item")).to_have_count(1)
        page.fill("#search", "不存在的中转")
        expect(loc(".no-matches")).to_be_visible()
        expect(loc(".service-head")).to_have_count(0)
        action("clear-search")
        action("route-filter","attention")
        expect(loc(".no-matches")).to_be_visible()
        action("route-filter","all")
        action("route-view","list")
        expect(loc(".route-table tbody tr")).to_have_count(1)
        action("route-sort","port")
        expect(loc(".route-table [aria-sort=ascending]")).to_contain_text("端口")
        shot("list")
        action("select-service")
        expect(loc(".station")).to_have_count(4)
        action("service-usage")
        expect(loc("[data-filter=serviceFilter] option:checked")).to_have_text("香港 01")
        goto("routes")
        action("duplicate")
        field("port").fill(str(entry))
        loc('#sheet [type="submit"]').click()
        expect(loc("#sheet-error")).to_be_visible()
        action("close")
        action("edit-services")
        field("name").fill('<img src=x onerror="throw 1">')
        confirm()
        expect(loc(".service-head h2")).to_have_text('<img src=x onerror="throw 1">')
        assert not loc(".service-head img").count()
        goto("activity")
        goto("history")
        loc('[data-do="rollback"]').first.click()
        ready()
        expect(loc("#sheet-title")).to_have_text("回退预览")
        submit()
        goto("routes")
        expect(loc(".service-head h2")).to_have_text("香港 01")
        goto("resources")
        goto("mappings")
        action("new-mappings")
        field("name").fill("商家 IX 乙")
        field("endpoint").fill("ix.example.org:35001")
        field("target").fill(target)
        field("confirmed").check()
        confirm()
        expect(loc(".inventory")).to_contain_text("商家 IX 乙")
        expect(loc(".job-result")).to_contain_text("商家 IX 乙")
        goto("templates")
        expect(loc(".job-result")).to_have_count(0)
        action("use-template")
        expect(field("template_id").locator("option:checked")).to_have_text("华南双入口")
        action("close")
        action("inspect-templates")
        expect(loc("#sheet")).to_contain_text("广州 A")
        loc(".fold summary").last.click()
        action("show-line")
        expect(loc(".service-head")).to_contain_text("香港 01")
        goto("activity")
        goto("jobs")
        shot("jobs")
        goto("settings")
        action("view-audit")
        expect(loc("#sheet")).to_contain_text("节点接入")
        action("close")
        action("new-key")
        field("name").fill("测试应用")
        submit()
        expect(loc("#api-key")).to_be_visible()
        action("close")
        action("delete-key")
        submit()
        expect(loc(".key-line")).to_have_count(0)
        with page.expect_download() as event:
            loc('a[download]').click()
        event.value.save_as(temp / "backup.db")
        assert (temp / "backup.db").read_bytes().startswith(b"SQLite format 3")
        expect(loc("#toast")).to_contain_text("备份已生成")
        shot("settings")
        action("theme","dark")
        goto("routes")
        shot("dark")
        for width in [1024, 820, 768, 390, 320]:
            page.set_viewport_size({"width":width,"height":830})
            for tab in ("routes","resources","activity","traffic","settings"):
                goto(tab)
                if tab == "routes" and width <= 800:
                    action("select-service")
                    if width == 390:
                        shot("mobile")
                    action("edit-services")
                    fit()
                    action("close")
                fit()
        page.set_viewport_size({"width":1440,"height":900})
        goto("settings")
        action("theme","light")
        goto("traffic")
        action("scope","entry")
        loc('[data-filter="serviceFilter"]').select_option("")
        # Metered entries report every 10 seconds. A transit-only Node may
        # still be waiting for its own 30 second batch plus one heartbeat.
        for _ in range(40):
            action("refresh")
            ready()
            if loc(".usage-row").count() == 3:
                break
            page.wait_for_timeout(1000)
        expect(loc(".usage-row")).to_have_count(3)
        shot("traffic")
        action("scope","transit")
        limit = time.monotonic() + 42
        while time.monotonic() < limit:
            if loc(".usage-row").count() == 2:
                break
            page.wait_for_timeout(600)
            action("refresh")
            ready()
        expect(loc(".usage-row")).to_have_count(2)
        goto("routes")
        # Force a real Node-side bind failure after a successful preview.
        with socket.socket() as blocker:
            blocker.bind(("127.0.0.1",0))
            blocker.listen()
            action("edit-services")
            field("port").fill(str(blocker.getsockname()[1]))
            confirm()
            expect(loc(".job-result.failure")).to_contain_text("已回退",timeout=30000)
            expect(loc(".job-result.failure")).to_contain_text(f"端口 {blocker.getsockname()[1]} 已被占用")
            expect(loc(".job-result.failure")).not_to_contain_text("start listener")
            action("job-details")
            expect(loc("#sheet")).to_contain_text("address already in use")
            action("close")
            expect(loc(".service-head")).to_contain_text("香港 01")
            verify("127.0.0.1")
            shot("failure")
            action("dismiss-result")
        action("toggle")
        ready()
        submit()
        expect(loc(".service-head")).to_contain_text("已停用",timeout=30000)
        action("delete-services")
        ready()
        submit()
        expect(loc(".welcome")).to_be_visible()
        expect(loc(".job-result.success")).to_contain_text("删除线路")
        action("logout")
        expect(loc(".job-result")).to_have_count(0)
        expect(loc("#login")).to_be_visible()
        assert not errors, errors
        print(f"PASS {engine}: HTTPS auth, 3 Nodes, shared IX, TCP echo, ACL, rates, usage, "
              "rollback, mapping, keys, backup, pause/delete, responsive UI", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True, help="locally built hopaxis executable")
    parser.add_argument("--browser", choices=["chromium","webkit","both"], default="both")
    parser.add_argument("--screenshots", type=Path, help="capture Chromium screenshots")
    args = parser.parse_args()
    args.binary = args.binary.resolve(strict=True)
    engines = ["chromium","webkit"] if args.browser == "both" else [args.browser]
    with sync_playwright() as playwright:
        for engine in engines:
            exercise(args, engine, playwright)


if __name__ == "__main__":
    main()
