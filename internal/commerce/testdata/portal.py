"""Isolated browser acceptance for the admin console and the independent user portal."""
import contextlib
import os
import secrets
import socket
import socketserver
import sys
import tempfile
import threading
import time
from pathlib import Path

from playwright.sync_api import sync_playwright, expect

sys.path.insert(0,str(Path(__file__).resolve().parents[3] / "scripts"))
from test_ui import menu_item, Echo, launch, running, spare_port


def exercise(browser_type, playwright, binary):
    with contextlib.ExitStack() as stack:
        home = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-commerce-")))
        host = "127.0.0.1"
        url = f"https://{host}:{spare_port(socket.AF_INET)}"
        password = secrets.token_urlsafe(22)
        stack.enter_context(running(binary, ["controller", "--data", home / "ctl", "--listen", url[8:]],
                                     HOPAXIS_ADMIN_PASSWORD=password))
        browser = launch(playwright,browser_type)
        stack.callback(browser.close)
        context = browser.new_context(ignore_https_errors=True,locale="zh-CN",reduced_motion="reduce")
        page = context.new_page()
        page.set_default_timeout(8000)
        errors = []
        page.on("pageerror",lambda e:errors.append(str(e)))
        for _ in range(100):
            try:
                with socket.create_connection((host,int(url.rsplit(":",1)[1])),timeout=.2):break
            except OSError:
                time.sleep(.05)
        page.goto(url + "/admin#commerce")
        page.fill("#password",password)
        page.click("#login [type=submit]")
        expect(page.locator("#commerce")).to_be_visible()
        action=lambda k:page.locator(f'[data-do="{k}"]:visible').first.click()
        submit=lambda:page.locator("#sheet [type=submit]").click()
        field=lambda name:page.locator(f'#sheet [name="{name}"]')
        email = "test@example.test"
        action("biz-new")
        field("email").fill(email)
        field("password").fill(password)
        submit()
        expect(page.locator("#commerce")).to_contain_text(email)
        action("biz-adjust")
        field("amount").fill("20")
        field("text").fill("本地验收")
        submit()
        expect(page.locator("#sheet-title")).to_have_text("确认调账")
        submit()
        expect(page.locator("#commerce")).to_contain_text("20.00")

        def call(path, payload=None):
            address = url+"/api/v2/"+path
            resp = context.request.get(address) if payload is None else context.request.post(address,data=payload)
            assert resp.status == 200,(path,resp.status)
            return resp.json()
        dest=stack.enter_context(socketserver.ThreadingTCPServer((host,0),Echo))
        threading.Thread(target=dest.serve_forever,daemon=True).start()
        stack.callback(dest.shutdown)
        port = spare_port(socket.AF_INET)
        c={"nodes":[{"id":"edge","address":host,"bind":host,"pool":str(port)}],
           "destinations":[{"id":"hk","name":"香港","target":f"{host}:{dest.server_address[1]}"}],
           "templates":[{"id":"entry","name":"华南","driver":"native","protocol":"tcp","allow":[host],"paths":[{"entry":"edge"}]}]}
        plan=call("plans",{"revision":0,"catalog":c})
        call("plans/"+plan["id"]+"/apply",{})
        join=call("nodes/edge/enroll",{})
        token=home/"token"
        token.write_text(join["token"])
        stack.enter_context(running(binary,["node","--controller",url,"--data",home/"node","--id","edge",
                                          "--token-file",token,"--fingerprint",join["fingerprint"]]))
        deadline=time.monotonic()+20
        while "limits-v1" not in (call("state")["nodes"][0]["drivers"] or []):
            assert time.monotonic()<deadline
            time.sleep(.2)
        page.reload()
        page.locator('[data-do="biz-section"][data-id="plans"]').click()
        action("biz-offer")
        field("name").fill("华南体验")
        field("price").fill("8.00")
        field("public").check()
        submit()
        expect(page.locator("#sheet-title")).to_have_text("确认发布")
        submit()
        expect(page.locator("#commerce")).to_contain_text("华南体验")

        user = browser.new_page(ignore_https_errors=True,locale="zh-CN",viewport={"width":375,"height":812})
        user.on("pageerror",lambda e:errors.append(str(e)))
        user.set_default_timeout(10000)
        user.goto(url+"/portal")
        user.fill("input[name=email]",email)
        user.fill("input[name=password]",password)
        user.click("#portal-login [type=submit]")
        user.locator('[data-do="tab"][data-id="plans"]').first.click()
        user.click('[data-do="buy"]')
        user.click('#sheet [type="submit"]')
        expect(user.locator("main")).to_contain_text("已完成",timeout=30000)
        expect(user.locator(".biz-account")).to_contain_text("12.00")
        user.click('[data-do="tab"][data-id="subs"]')
        expect(user.locator('.biz-entries')).to_contain_text(f'{host}:{port}')
        assert user.evaluate("document.documentElement.scrollWidth <= innerWidth"), "mobile overflow"
        assert str(dest.server_address[1]) not in user.locator('body').inner_text()
        with socket.create_connection((host,port),timeout=3) as conn:
            conn.sendall(b"hopaxis")
            assert conn.recv(7)==b"hopaxis"
        menu_item(user, "billing", "#portal-nav").click()
        for kind in ("ledger", "orders"):
            user.click(f'[data-do="biz-history"][data-id="{kind}"]')
            expect(user.locator("#commerce-archive")).to_contain_text("8.00")
            user.click('#sheet [data-do="close"]')
        page.goto(url+"/admin#accounting")
        expect(page.locator("#biz-report")).to_contain_text("¥8.00")
        page.click('[data-do="biz-period"][data-id="30"]')
        page.click(".biz-series summary")
        expect(page.locator(".biz-series tbody tr")).to_have_count(30)
        page.set_viewport_size({"width":360,"height":820})
        assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), "accounting overflow"
        assert not errors,errors
        print("PASS",browser_type,"portal auth, account, adjustment, product, checkout, mTLS Node and TCP")


if __name__=="__main__":
    with sync_playwright() as p:
        for b in ["chromium","webkit"]:
            exercise(b,p,Path(sys.argv[1]).resolve())

