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
    with subprocess.Popen(
        [binary, *args],
        env={**clean, **env},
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
                page.screenshot(path=args.screenshots / f"{engine}-{label}.png", full_page=True, caret="initial")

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
                loc("#sheet details").first.locator("summary").click()
                field("up_mbps").fill("120")
                field("down_mbps").fill("500")
                shot("node")
            confirm()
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

        page.goto(url)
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
        loc("#sheet details").first.locator("summary").click()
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
        shot("routes")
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
        action("activity", "history")
        loc('[data-do="rollback"]').first.click()
        ready()
        expect(loc("#sheet-title")).to_have_text("回退预览")
        submit()
        goto("routes")
        expect(loc(".service-head h2")).to_have_text("香港 01")
        goto("resources")
        action("select-resource", "mappings")
        action("new-mappings")
        field("name").fill("商家 IX 乙")
        field("endpoint").fill("ix.example.org:35001")
        field("target").fill(target)
        field("confirmed").check()
        confirm()
        expect(loc(".inventory")).to_contain_text("商家 IX 乙")
        action("select-resource", "templates")
        action("inspect-templates")
        expect(loc("#sheet")).to_contain_text("广州 A")
        action("close")
        goto("activity")
        action("activity","jobs")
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
        # Usage is sampled on Nodes and sent to the controller every 30s.
        for _ in range(40):
            action("refresh")
            ready()
            if loc(".usage-row").count() == 3:
                break
            page.wait_for_timeout(1000)
        expect(loc(".usage-row")).to_have_count(3)
        shot("traffic")
        action("scope","transit")
        for _ in range(12):
            if loc(".usage-row").count() == 2:
                break
            page.wait_for_timeout(600)
            action("refresh")
            ready()
        expect(loc(".usage-row")).to_have_count(2)
        goto("routes")
        action("toggle")
        ready()
        submit()
        expect(loc(".service-head")).to_contain_text("已停用",timeout=30000)
        action("delete-services")
        ready()
        submit()
        expect(loc(".welcome")).to_be_visible()
        action("logout")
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
