#!/usr/bin/env python3
"""Admin factor smoke check on ephemeral loopback TLS and temporary files only."""
import argparse
import base64
import contextlib
import hashlib
import hmac
import json
import os
from pathlib import Path
import secrets
import socket
import struct
import subprocess
import tempfile
import time

from playwright.sync_api import expect, sync_playwright
from test_ui import launch, running, spare_port


def totp(secret):
    timestamp = struct.pack(">Q", int(time.time()) // 30)
    mac = hmac.digest(base64.b32decode(secret), timestamp, hashlib.sha1)
    start = mac[-1] & 15
    return "%06d" % ((int.from_bytes(mac[start:start+4], "big") & 0x7fffffff) % 1000000)


def exercise(binary, engine, pw):
    with contextlib.ExitStack() as stack:
        work = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-otp-")))
        password = secrets.token_urlsafe(20)
        origin = "https://127.0.0.1:" + str(spare_port(socket.AF_INET))
        server = stack.enter_context(running(
            binary, ["controller", "--listen", origin[8:], "--data", work / "ctl"],
            HOPAXIS_ADMIN_PASSWORD=password,
        ))
        browser = launch(pw, engine)
        stack.callback(browser.close)
        page = browser.new_page(ignore_https_errors=True, locale="zh-CN",
                                viewport={"width": 390 if engine == "webkit" else 1280, "height": 840})
        page.set_default_timeout(6000)
        errors = []
        page.on("pageerror", lambda exc: errors.append(str(exc)))
        page.on("request", lambda req: errors.append("unexpected origin") if not req.url.startswith(origin + "/") else None)
        loc = page.locator

        def ready():
            page.wait_for_selector("body:not(.busy)", state="attached")
            assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")
            assert page.evaluate("!document.querySelector('#sheet[open]') || "
                                 "document.querySelector('.sheet-body').scrollWidth <= "
                                 "document.querySelector('.sheet-body').clientWidth + 2")

        def click(selector):
            loc(selector+":visible").first.click()
            ready()

        def action(name):
            if name in {"refresh","logout"} and loc(".ql-quick:not([open]) summary:visible").count():
                loc(".ql-quick summary").click()
            click('[data-do="'+name+'"]')

        def submit():
            click('#sheet [type=submit]')

        def login():
            page.goto(origin + "/admin#settings")
            loc("#password").fill(password)
            click("#login [type=submit]")

        deadline = time.monotonic() + 12
        while True:
            try:
                with socket.create_connection(("127.0.0.1", int(origin.rsplit(":", 1)[1])), timeout=1):
                    break
            except OSError:
                if server.poll() is not None or time.monotonic() > deadline:
                    raise
                time.sleep(.05)
        login()
        details = page.request.get(origin + "/api/v2/state").json()
        action("admin-factor")
        action("admin-setup")
        assert loc('#sheet [name=password]').count() == 0
        submit()
        secret = loc('#admin-secret').input_value()
        loc('#sheet [name=otp]').fill(totp(secret))
        submit()
        codes = loc('#admin-recovery').input_value().splitlines()
        assert len(set(codes)) == 8
        action("close")
        assert not loc("#admin-recovery").count()
        action("logout")
        login()
        expect(loc("#admin-otp")).to_be_focused()
        loc("#admin-otp").fill(codes[0])
        click("#login [type=submit]")
        action("admin-factor")

        for key, value in (("password", password), ("otp", codes[1])):
            (work/key).write_text(value)
            (work/key).chmod(0o600)
        argv = [binary, "admin", "--controller", origin, "--fingerprint", details["fingerprint"],
                "--password-file", work/"password", "--otp-file", work/"otp", "--action", "state"]
        env = {k: v for k, v in os.environ.items() if not k.startswith("HOPAXIS_")}
        assert json.loads(subprocess.check_output(argv, env=env, timeout=10))["fingerprint"] == details["fingerprint"]
        replay = subprocess.run(argv, capture_output=True, env=env, timeout=10)
        assert replay.returncode and b"403" in replay.stderr and codes[1].encode() not in replay.stderr
        action("admin-rotate")
        assert loc('#sheet [name=password]').count() == 0
        submit()
        fresh = loc('#admin-recovery').input_value().splitlines()
        assert len(set(fresh)) == 8 and not set(fresh).intersection(codes)
        action("close")
        action("admin-factor")
        action("admin-disable")
        loc('#sheet [type=submit]').click()
        loc('#verify-admin [name=password]').fill(password)
        loc('#verify-admin [name=otp]').fill(fresh[0])
        loc('#verify-admin [type=submit]').click()
        expect(loc('#verify-admin')).to_have_count(0)
        expect(loc('#sheet')).not_to_be_visible()
        action("logout")
        login()
        expect(loc('[data-do=admin-factor]')).to_be_visible()

        # Simulated native DB state on the same disposable server. Never
        # connect this smoke check to a real MySQL/PostgreSQL installation.
        page.route('**/api/v2/state', lambda route: route.fulfill(json={**details, "external_database": True}))
        page.reload()
        expect(loc('.settings')).to_contain_text("外部主库")
        expect(loc('[data-backup],[data-do=backup-encrypted]')).to_have_count(0)
        assert not errors, errors
        print(f"PASS {engine}: setup, challenge, CLI, replay rejection, rotation, disable, native DB notice")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--binary", type=Path, default=Path("bin/hopaxis"))
    parser.add_argument("--browser", default="both", choices=("chromium", "webkit", "both"))
    args = parser.parse_args()
    with sync_playwright() as pw:
        for engine in (("chromium", "webkit") if args.browser == "both" else (args.browser,)):
            exercise(args.binary.resolve(strict=True), engine, pw)

