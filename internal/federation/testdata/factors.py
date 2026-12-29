"""Verify TOTP setup, duplicate-code rejection and recovery on loopback."""
import base64
import contextlib
import hmac
import secrets
import socket
import struct
import sys
import tempfile
import time
from pathlib import Path
from playwright.sync_api import sync_playwright, expect

sys.path.insert(0,str(Path(__file__).resolve().parents[3] / "scripts"))
from test_ui import launch,running,spare_port


def test(p,engine,binary):
    with contextlib.ExitStack() as stack:
        folder = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-factors-")))
        admin, password = secrets.token_urlsafe(20), secrets.token_urlsafe(20)
        email = "local@example.test"
        port=spare_port(socket.AF_INET)
        host=f"127.0.0.1:{port}"
        url="https://"+host
        stack.enter_context(running(binary,["controller","--data",folder,"--listen",host],HOPAXIS_ADMIN_PASSWORD=admin))
        browser=launch(p,engine)
        stack.callback(browser.close)
        client=p.request.new_context(base_url=url,ignore_https_errors=True)
        stack.callback(client.dispose)
        for _ in range(80):
            try:
                with socket.create_connection(("127.0.0.1",port),timeout=.1):
                    break
            except OSError:
                time.sleep(.04)
        assert client.post("/api/v2/login",data={"password":admin}).ok
        assert client.post("/api/v2/commerce/accounts",data={"email":email,"password":password}).ok
        page=browser.new_page(ignore_https_errors=True,viewport={"width":375,"height":812})
        page.set_default_timeout(5000)
        page.goto(url+"/portal")
        page.wait_for_load_state("networkidle")

        def login(code=None):
            page.fill('#portal-login [name="email"]',email)
            page.fill('#portal-login [name="password"]',password)
            if code:
                page.click("#portal-login summary")
                page.fill('#portal-login [name="code"]',code)
            page.click("#portal-login [type=submit]")

        def action(name):
            page.click('[data-do="'+name+'"]')

        login()
        action("security")
        action("otp-setup")
        page.fill('#sheet [name="password"]',password)
        page.click('#sheet [type=submit]')
        seed=page.input_value("#totp-secret")
        key=base64.b32decode(seed+"="*((-len(seed))%8))
        digest=hmac.digest(key,struct.pack(">Q",int(time.time()/30)),"sha1")
        i=digest[-1]&15
        otp=f"{(int.from_bytes(digest[i:i+4],'big')&0x7fffffff)%1000000:06}"
        page.fill('#sheet [name="code"]',otp)
        page.click("#sheet [type=submit]")
        backups=page.input_value("#recovery").split()
        assert len(backups)==8
        page.click('#sheet [data-do="close"]')
        action("logout")
        login(otp)
        expect(page.locator("#login-error")).to_contain_text("动态码")
        login(backups[0])
        action("security")
        action("otp-disable")
        page.fill('#sheet [name="password"]',password)
        page.fill('#sheet [name="code"]',backups[1])
        page.click("#sheet [type=submit]")
        expect(page.locator("#sheet")).not_to_be_visible()
        action("logout")
        login()
        expect(page.locator('[data-do="security"]')).to_be_visible()
        print("PASS",engine,"portal TOTP, replay rejection, recovery, disable",flush=True)


with sync_playwright() as playwright:
    for engine in ("chromium","webkit"):
        test(playwright,engine,str(Path(sys.argv[1]).resolve()))

