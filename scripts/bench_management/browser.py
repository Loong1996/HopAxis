#!/usr/bin/env python3
"""Playwright acceptance for management reporting in an isolated, real Node fleet."""
import argparse
import base64
from contextlib import ExitStack
import json
from pathlib import Path
import time
from playwright.sync_api import sync_playwright
from cluster import Cluster, wait
from run import DEFAULT, write


def run(args):
    out = args.out
    out.mkdir(parents=True, exist_ok=True)
    with ExitStack() as stack:
        lab = stack.enter_context(Cluster(args.bin))
        lab.register({"edge": "next", "west": "next", "east": "next"})
        wait(lambda: all(v["stream"] for v in lab.api("management-traffic")["nodes"]), why="streams")
        lab.echo()
        lab.forward()
        lab.continuous()
        trace = []
        errors = []
        pw = stack.enter_context(sync_playwright())
        spki = base64.b64encode(bytes.fromhex(lab.pin)).decode()
        browser = pw.chromium.launch(headless=True, chromium_sandbox=True,
            channel=None if Path(pw.chromium.executable_path).exists() else "chrome",
            args=["--no-proxy-server", "--disable-background-networking",
                  "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
                  "--ignore-certificate-errors-spki-list=" + spki])
        stack.callback(browser.close)

        def admin(view="management-traffic"):
            page = browser.new_page(viewport={"width": 1440, "height": 970},
                                    reduced_motion="reduce", locale="zh-CN", service_workers="block")
            page.set_default_timeout(11000)
            page.route("**/*", lambda r: r.continue_() if r.request.url.startswith(lab.origin + "/") else r.abort())
            page.on("pageerror", lambda exc: errors.append(str(exc)[:140]))
            def watch(resp):
                if resp.url.endswith("/management-traffic/live"):
                    trace.append(dict(time=time.time(), status=resp.status, ids=resp.request.post_data_json["nodes"]))
            page.on("response", watch)
            page.goto(lab.origin + "/admin#" + view, wait_until="networkidle")
            page.locator("#password").fill(lab.admin)
            page.locator("#login [type=submit]").click()
            page.locator("#shell .console main").wait_for()
            return page

        def live():
            # Dispatch Playwright network interceptions before probing the controller.
            for ctx in browser.contexts:
                if ctx.pages:
                    ctx.pages[0].wait_for_timeout(80)
                    break
            return sorted([x["id"] for x in lab.api("management-traffic")["nodes"] if x["live"]])

        def confirm(p):
            p.locator("#sheet button[type=submit]").click()
            p.locator("#sheet").wait_for(state="hidden")

        def snap(p, name):
            p.wait_for_load_state("networkidle")
            assert p.evaluate("document.documentElement.scrollWidth<=window.innerWidth+1"), name
            p.screenshot(path=str(out/(name+".png")), full_page="mobile" not in name)

        def details(p, node):
            p.locator(f'[data-do=inspect-nodes][data-id="{node}"]').click()
            p.locator("#sheet [data-traffic-card] dl").wait_for()

        def old_revision():
            return lab.api("management-traffic")["config"]["revision"]

        def config(node="edge"):
            return lab.traffic(node)["policy"]

        page = admin()
        try:
            page.locator(".mt-node").first.wait_for()
            assert not live()
            snap(page, "overview-zh")
            print("PASS browser login, live fleet, no list subscription", flush=True)
            rev = old_revision()
            page.locator("[data-do=traffic-default]").click()
            page.locator("#sheet [name=trafficMode]").select_option("balanced")
            confirm(page)
            wait(lambda: old_revision() == rev+1 and config()["mode"] == "balanced", why="fleet policy")
            page.locator("[data-mt-node][value=edge]").check()
            page.locator("[data-mt-node][value=east]").check()
            page.locator('[data-do=traffic-override][data-id=""]').click()
            page.locator("#sheet [name=trafficMode]").select_option("custom")
            page.locator("#sheet [name=heartbeat]").fill("4")
            page.locator("#sheet [name=idle]").fill("9")
            page.locator("#sheet [name=pollOnly]").check()
            snap(page, "batch-policy-zh")
            confirm(page)
            wait(lambda: config()["mode"] == "custom" and config("east")["heartbeat"] == 4 and not lab.traffic()["stream"], why="batch poll")
            assert config("west")["mode"] == "balanced" and lab.traffic("west")["stream"]
            print("PASS fleet default and two-node custom polling override", flush=True)
            page.locator("[data-mt-node][value=edge]").check()
            page.locator("[data-mt-node][value=east]").check()
            page.locator("[data-do=traffic-reset]").click()
            confirm(page)
            wait(lambda: config()["mode"] == "balanced" and lab.traffic()["stream"], why="reset")
            page.locator("[data-do=traffic-override][data-id=west]").click()
            page.locator("#sheet [name=trafficMode]").select_option("save")
            confirm(page)
            wait(lambda: config("west")["mode"]=="save", why="one node")
            print("PASS restore and individual override", flush=True)
            page.locator("[data-do=traffic-info][data-id=edge]").click()
            page.locator("#sheet [data-traffic-card] dl").wait_for()
            wait(lambda: live() == ["edge"], why="visible management detail")
            snap(page, "communication-zh")
            page.locator("#sheet [data-do=back]").click()
            page.locator('[data-do=page][data-id=settings]:visible').first.click()
            page.locator("button[data-language]:visible").first.click()
            page.locator('#language-picker input[name=language][value=en]').check()
            page.locator('#language-picker input[name=theme][value=dark]').check()
            page.locator("#language-picker [type=submit]").click()
            page.wait_for_function("document.documentElement.lang==='en'")
            page.locator('[data-do=page][data-id=management-traffic]:visible').first.click()
            page.locator(".mt-node").first.wait_for()
            page.set_viewport_size({"width":390,"height":844})
            snap(page, "overview-en-mobile")
            page.locator("[data-do=traffic-default]").click()
            snap(page, "policy-en-mobile")
            page.locator("#sheet [data-do=back]").click()
            page.close()
            wait(lambda: not live(),timeout=22,why="close lease")
            resource = admin("resources")
            details(resource,"edge")
            wait(lambda: live()==["edge"],why="node details")
            snap(resource, "node-details")
            second = admin("resources")
            details(second,"edge")
            wait(lambda: live()==["edge"],why="same node de-duplication")
            start=lab.traffic()["traffic"]["month"]["requests"]
            samples=[]
            until=time.monotonic()+12
            while time.monotonic()<until:
                row=lab.api("state")["nodes"]
                samples.append(next(v for v in row if v["id"]=="edge")["resources"]["sampled_at"])
                resource.wait_for_timeout(650)
                second.wait_for_timeout(50)
            assert 2<=len(set(samples))<=7, samples
            assert live()==["edge"]
            print("PASS two admins share one sampler",len(set(samples)), flush=True)
            second.locator("#sheet [data-do=back]").click()
            details(second,"west")
            wait(lambda: live()==["edge","west"],why="subset of visible nodes")
            assert not lab.traffic("east")["live"]
            second.close()
            resource.close()
            wait(lambda: not live(),timeout=22,why="lease expiration")
            monitor=admin("observe")
            monitor.locator("[data-observe=node]").select_option("east")
            monitor.locator("[data-live-at]").wait_for()
            wait(lambda: "east" in live(),why="monitor renewal")
            snap(monitor, "observe-single")
            monitor.close()
            close_time=time.monotonic()
            wait(lambda: not live(),timeout=25,why="last viewer stopped")
            elapsed=time.monotonic()-close_time
            assert elapsed<=15
            assert not errors,errors
            assert lab.sample()["echo"]["failed"]==0
            write(out/"result.json",dict(sampling_utc=sorted(set(samples)),first_requests=start,
                  last_viewer_expiry_s=round(elapsed,2),requests=trace,sample=lab.sample(),
                  active=live(),status="passed",errors=errors))
            print("PASS chart, expiry and data plane",round(elapsed,2),flush=True)
        except BaseException:
            print("UI errors",errors[:5],flush=True)
            for n,ctx in enumerate(browser.contexts):
                for p in ctx.pages:
                    if p.locator("#shell .console main").count():
                        p.screenshot(path=str(out/f"failed-{n}.png"))
            raise

if __name__=="__main__":
    p=argparse.ArgumentParser()
    p.add_argument("--bin",default=DEFAULT,type=Path)
    p.add_argument("--out",required=True,type=Path)
    run(p.parse_args())
