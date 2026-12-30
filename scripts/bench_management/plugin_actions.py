#!/usr/bin/env python3
"""Drive scoped plugin installation, trust, real Node receipt and business forwarding."""
import argparse
import base64
from contextlib import ExitStack
import json
from pathlib import Path
import subprocess
import time

from playwright.sync_api import sync_playwright,expect
from cluster import Cluster, wait
from transport import check
from run import DEFAULT, write


def button(page,action,identifier=None):
    q=f'[data-do="{action}"]'
    if identifier is not None:
        q+=f'[data-id="{identifier}"]'
    return page.locator(q+":visible").first


def confirm(page):
    page.locator("#sheet button[type=submit]").click()


def open_browser(stack,lab):
    pw=stack.enter_context(sync_playwright())
    spki=base64.b64encode(bytes.fromhex(lab.pin)).decode()
    browser=pw.chromium.launch(headless=True, chromium_sandbox=True,
        channel=None if Path(pw.chromium.executable_path).exists() else "chrome",
        args=["--no-proxy-server","--disable-background-networking",
              "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
              "--ignore-certificate-errors-spki-list="+spki])
    stack.callback(browser.close)
    page=browser.new_page(viewport={"width":1440,"height":980},locale="zh-CN",reduced_motion="reduce",service_workers="block")
    page.set_default_timeout(14000)
    page.route("**/*",lambda r:r.continue_() if r.request.url.startswith(lab.origin+"/") else r.abort())
    page.goto(lab.origin+"/admin#plugins",wait_until="networkidle")
    page.locator("#password").fill(lab.admin)
    page.locator("#login [type=submit]").click()
    page.locator("#plugin-center").wait_for()
    return page


def test(args):
    out=args.out
    out.mkdir(parents=True,exist_ok=True)
    with ExitStack() as stack:
        lab=stack.enter_context(Cluster(args.bin))
        lab.register({"edge":"next","other":"next"})
        lab.echo()
        lab.forward()
        check(lab)
        page=open_browser(stack,lab)
        errors=[]
        page.on("pageerror",lambda err:errors.append(str(err)[:100]))
        pid="service-operations"
        sheet=page.locator("#sheet")

        def snap(name):
            page.screenshot(path=str(out/(name+".png")))

        def grant(action):
            button(page,"plugin-permissions",pid).click()
            sheet.locator("[name=operation]").select_option(action)
            sheet.locator("[name=boundNode]").select_option("edge")
            trust=button(page,"plugin-trust")
            expect(trust).to_have_text("授权此项")
            trust.click()
            confirm(page)
            expect(button(page,"plugin-trust")).to_have_text("撤销此项")
            snap(action+"-granted")

        def done():
            button(page,"back").click()
            sheet.wait_for(state="hidden")

        try:
            button(page,"plugin-market").click()
            button(page,"plugin-acquire",pid).wait_for()
            snap("catalog")
            button(page,"plugin-acquire",pid).click()
            button(page,"plugin-manage",pid+"/install").click()
            confirm(page)
            button(page,"plugin-permissions",pid).wait_for()
            item=next(x for x in lab.api("plugins")["items"] if x["id"]==pid)
            target={"id":pid,"source":item["source"],"sha256":item["sha256"]}
            assert not lab.api("plugins/permissions",target)["granted"]
            print("PASS packaged manifest installation grants no actions",flush=True)
            grant("host.status")
            button(page,"plugin-operation").click()
            expect(sheet).to_contain_text("在线")
            snap("read")
            button(page,"back").click()
            expect(sheet.locator("#plugin-binding")).to_be_visible()
            done()
            grant("node.info")
            button(page,"plugin-operation").click()
            confirm(page)
            result=page.locator("#plugin-op-result")
            expect(result).to_contain_text("linux / arm64",timeout=23000)
            snap("platform")
            done()
            print("PASS Node plugin result",flush=True)
            for op in ["service.pause","service.resume","service.restart"]:
                grant(op)
                button(page,"plugin-operation").click()
                snap(op+"-preview")
                confirm(page)
                expect(result).to_contain_text("已确认",timeout=23000)
                snap(op+"-applied")
                done()
                rule,=lab.api("state")["catalog"]["services"]
                assert rule["disabled"]==(op=="service.pause")
                if rule["disabled"]:
                    status=subprocess.run(["docker","exec",lab.nodes["edge"],"/probe","verify","22000"],
                                          capture_output=True,timeout=6)
                    assert status.returncode!=0 and b"connection refused" in status.stderr
                else:
                    check(lab)
                print("PASS",op,flush=True)
            button(page,"plugin-permissions",pid).click()
            sheet.locator("[name=operation]").select_option("node.info")
            button(page,"plugin-trust").click()
            confirm(page)
            expect(button(page,"plugin-trust")).to_have_text("授权此项")
            assert not button(page,"plugin-operation").count()
            page.set_viewport_size({"width":390,"height":844})
            snap("permissions-mobile")
            assert page.evaluate("document.documentElement.scrollWidth<=innerWidth+1")
            done()
            button(page,"plugin-manage",pid+"/disable").click()
            confirm(page)
            button(page,"plugin-manage",pid+"/enable").wait_for()
            button(page,"plugin-manage",pid+"/uninstall").click()
            confirm(page)
            button(page,"plugin-manage",pid+"/install").wait_for()
            assert not errors,errors
            overview=lab.api("plugins")
            events=[e["action"] for e in overview["events"] if pid in e["object"]]
            assert "plugin_execute" in events and "plugin_revoke" in events and "plugin_uninstall" in events
            write(out/"result.json",dict(events=events,receipts=lab.traffic().get("delivery"),errors=errors,
                 echo_validated=["before","paused_refused","resumed","restarted"]))
            print("PASS revoke, mobile, disable and uninstall",flush=True)
        except BaseException:
            print("errors",errors,flush=True)
            if page.locator("#shell .console main").count():
                snap("failed")
                if page.locator("#sheet-error:visible").count():
                    print("sheet",page.locator("#sheet-error").inner_text()[:120],flush=True)
            raise


if __name__=="__main__":
    p=argparse.ArgumentParser()
    p.add_argument("--bin",default=DEFAULT,type=Path)
    p.add_argument("--out",required=True,type=Path)
    test(p.parse_args())
