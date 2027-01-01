#!/usr/bin/env python3
"""Use a temporary HTTPS controller, a real Node and local-only TCP echo."""
import argparse
import contextlib
import json
from pathlib import Path
import secrets
import socket
import socketserver
import tempfile
import threading
import time

from playwright.sync_api import expect, sync_playwright
from test_ui import Echo, launch, running, spare_port


def unused_range(n):
    # Bind all ports at the same time to avoid choosing a range containing
    # the test controller, echo server or an unrelated process.
    for _ in range(100):
        first = secrets.randbelow(30000) + 12000
        with contextlib.ExitStack() as stack:
            try:
                for p in range(first, first+n):
                    s = stack.enter_context(socket.socket())
                    s.bind(("127.0.0.1", p))
                return first
            except OSError:
                pass
    raise RuntimeError("No spare loopback test range")


def run(args, engine, playwright):
    with contextlib.ExitStack() as stack:
        root = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-batch-")))
        address = f"127.0.0.1:{spare_port(socket.AF_INET)}"
        url = "https://" + address
        password = secrets.token_urlsafe(20)
        server = stack.enter_context(running(args.binary, [
            "controller", "--listen", address, "--data", root/"controller",
        ], HOPAXIS_ADMIN_PASSWORD=password))
        browser = launch(playwright, engine)
        stack.callback(browser.close)
        page = browser.new_page(ignore_https_errors=True, locale="zh-CN", reduced_motion="reduce",
                                viewport={"width":1280,"height":900})
        page.set_default_timeout(7500)
        errors = []
        page.on("pageerror",lambda err:errors.append(str(err)))
        page.on("console",lambda m:errors.append(m.text) if "Content Security Policy" in m.text else None)
        page.on("request",lambda r:errors.append(r.url) if not r.url.startswith(url+"/") else None)
        echo = stack.enter_context(socketserver.ThreadingTCPServer(("127.0.0.1",0),Echo))
        threading.Thread(target=echo.serve_forever,daemon=True).start()
        stack.callback(echo.shutdown)
        target = f"127.0.0.1:{echo.server_address[1]}"
        p = unused_range(16)
        loc = page.locator

        def api(path, body=None):
            r = page.request.fetch(url+"/api/v2/"+path,method="GET" if body is None else "POST",data=body)
            assert r.ok, (path, r.status, r.text())
            return r.json()

        def ready():
            expect(loc("body.busy")).to_have_count(0)

        def step(action):
            loc(f'#batch [data-batch="{action}"]').click()
            ready()

        def field(k):
            return loc(f'#batch [name="{k}"]:visible')

        def choose(op):
            field("operation").select_option(op)

        def act(k):
            loc(f'[data-do="{k}"]:visible').first.click()
            ready()

        def shot(name):
            if args.screenshots and engine=="chromium":
                args.screenshots.mkdir(exist_ok=True,parents=True)
                page.screenshot(path=args.screenshots/(name+".png"),caret="initial")

        def submit():
            loc("#sheet button[type=submit]").click()
            ready()

        def preview():
            submit()
            if loc("#sheet-error:visible").count():
                raise AssertionError(loc("#sheet-error").inner_text())
            expect(loc("#sheet-title")).to_have_text("变更预览")

        def apply(failed=False):
            preview()
            submit()
            expect(loc("#sheet[open]")).to_have_count(0)
            kind = "failure" if failed else "success"
            expect(loc(".job-result."+kind)).to_be_visible(timeout=30000)

        def fit(width):
            page.set_viewport_size({"width":width,"height":810})
            assert page.evaluate("document.documentElement.scrollWidth<=innerWidth"),width
            assert page.evaluate("""() => {
              let el=document.querySelector('#sheet .sheet-body')
              return el.scrollWidth<=el.clientWidth+2
            }"""),width

        def verify(port):
            with socket.create_connection(("127.0.0.1",port),timeout=3) as s:
                data=b"hopaxis batch"
                s.sendall(data)
                assert s.makefile("rb").read(len(data))==data

        for _ in range(100):
            assert server.poll() is None
            try:
                with socket.create_connection(("127.0.0.1",int(address.split(":")[1])),timeout=.2):
                    break
            except OSError:
                time.sleep(.05)
        api("login",{"password":password})
        draft={"nodes":[{"id":"a","name":"测试前置","address":"127.0.0.1","bind":"127.0.0.1",
                        "pool":f"{p}-{p+15}"}],
               "templates":[{"id":k,"name":title,"driver":"native","protocol":"tcp","paths":[{"entry":"a"}],
                             "allow":["127.0.0.1"]} for k,title in (("first","华南"),("second","华东"))],
               "destinations":[{"id":"hk","name":"香港","target":target}]}
        plan=api("plans",{"revision":0,"catalog":draft})
        assert api("plans/"+plan["id"]+"/apply",{})["job"]["status"]=="succeeded"
        req=api("nodes/a/enroll",{})
        token=root/"join"
        token.write_text(req["token"])
        stack.enter_context(running(args.binary,[
            "node","--data",root/"node","--id","a","--controller",url,
            "--fingerprint",req["fingerprint"],"--token-file",token,
        ]))
        for _ in range(100):
            if api("state")["nodes"][0]["online"]:
                break
            time.sleep(.1)
        else: raise AssertionError("Node offline")

        page.goto(url + "/admin")
        page.wait_for_load_state("networkidle")
        act("batch")
        field("addTemplate").select_option("first")
        raw=f"{p}-{p+5} -> {target} 香港\n{p+6} → {target} 东京"
        field("text").fill(raw+f"\n{p} -> {target} 重复")
        submit()
        expect(loc("#sheet-error")).to_contain_text("第 3 行")
        assert not api("state")["catalog"]["services"]
        field("text").fill(raw)
        shot("add")
        preview()
        expect(loc(".batch-review>div")).to_have_count(7)
        act("back")
        expect(field("text")).to_have_value(raw)
        apply()
        verify(p)
        verify(p+6)
        act("batch")
        loc("#batch-page").check()
        step("next")
        loc("#batch-page").check()
        expect(loc("#batch-count")).to_contain_text("7 条")
        choose("group")
        field("groups").fill("常用，跨区")
        apply()
        items=api("state")["catalog"]["services"]
        assert len(items)==7 and all(i["groups"]==["常用","跨区"] for i in items)

        act("batch")
        field("filterGroup").select_option("g常用")
        field("q").fill("香港")
        step("all")
        expect(loc("#batch-count")).to_contain_text("6 条")
        field("q").fill("东京")
        expect(loc("#batch-count")).to_contain_text("筛选外 6 条")
        step("clear")
        step("all")
        field("q").fill("")
        field("template").select_option("second")
        field("targetMode").select_option("ref")
        field("destination").select_option("hk")
        shot("select")
        for w in [390,320,800,1280]:
            fit(w)
            if w==390: shot("phone")
        apply()
        item=next(s for s in api("state")["catalog"]["services"] if s["name"]=="东京")
        assert item["template_id"]=="second" and item["destination_id"]=="hk"
        act("batch")
        field("q").fill("华东")
        step("all")
        choose("restart")
        apply()
        verify(p+6)
        item=next(s for s in api("state")["catalog"]["services"] if s["name"]=="东京")
        assert item["restart_token"]
        act("batch")
        field("q").fill("东京")
        step("all")
        choose("copy")
        field("copyMode").select_option("list")
        field("copyPorts").fill(str(p+7))
        apply()
        verify(p+7)
        copied=next(s for s in api("state")["catalog"]["services"] if s["port"]==p+7)
        assert "restart_token" not in copied and copied["destination_id"]=="hk"

        for op in ("pause","enable"):
            act("batch")
            field("q").fill("东京")
            step("all")
            choose(op)
            apply()
            selected=[s for s in api("state")["catalog"]["services"] if s["name"].startswith("东京")]
            assert len(selected)==2 and all(s["disabled"]==(op=="pause") for s in selected)
        verify(p+7)

        act("batch")
        field("q").fill("东京")
        step("all")
        choose("export")
        for fmt in ("txt","json"):
            field("format").select_option(fmt)
            with page.expect_download() as dl:
                submit()
            dl.value.save_as(root/("export."+fmt))
        payload=json.loads((root/"export.json").read_text())
        assert len(payload["services"])==2
        assert all("restart_token" not in s and "id" not in s for s in payload["services"])
        assert len((root/"export.txt").read_text().splitlines())==2
        choose("delete")
        apply()
        assert len(api("state")["catalog"]["services"])==6
        act("batch")
        step("add")
        loc("#batch-file").set_input_files(root/"export.json")
        expect(field("text")).to_have_value((root/"export.json").read_text())
        apply()
        verify(p+7)
        act("batch")
        field("q").fill("东京")
        step("all")
        field("targetMode").select_option("port")
        field("target").fill(str(echo.server_address[1]))
        apply()
        assert all(not s.get("destination_id") for s in api("state")["catalog"]["services"])
        act("batch")
        step("add")
        field("addTemplate").select_option("first")
        field("state").select_option("disabled")
        field("text").fill("14401-14404 → [2001:db8::1]:443-446 备用")
        preview()
        expect(loc(".batch-review")).to_contain_text("[2001:db8::1]:446")
        expect(loc(".batch-review")).to_contain_text("已停用")
        act("close")
        assert len(api("state")["catalog"]["services"])==8

        # A data-plane race after planning must trigger rollback, retain the
        # first batch, and require a new preview plus confirmation to retry.
        with socket.socket() as held:
            held.bind(("127.0.0.1",p+8))
            held.listen()
            act("batch")
            step("add")
            field("addTemplate").select_option("first")
            field("text").fill(f"{p+8} → {target} 上海")
            apply(failed=True)
            assert len(api("state")["catalog"]["services"])==8
        act("batch")
        step("retry")
        expect(field("text")).to_have_value(f"{p+8} → {target} 上海")
        apply()
        verify(p+8)
        assert len(api("state")["catalog"]["services"])==9
        assert not errors,errors
        print(f"PASS {engine}: range, conflicts, selection, groups, copy, target, restart, export/import, rollback + retry")


if __name__=="__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary",type=Path,required=True)
    parser.add_argument("--browser",choices=["chromium","webkit","both"],default="both")
    parser.add_argument("--screenshots",type=Path)
    args=parser.parse_args()
    args.binary=args.binary.resolve(strict=True)
    with sync_playwright() as pw:
        for engine in (["chromium","webkit"] if args.browser=="both" else [args.browser]):
            run(args,engine,pw)
