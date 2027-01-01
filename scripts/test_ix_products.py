#!/usr/bin/env python3
"""Exercise IX-only sales and enforcement in an isolated, local Docker network."""
import argparse
from pathlib import Path
import secrets
import time
import subprocess

from playwright.sync_api import expect, sync_playwright

import test_selfservice_next as lab
from test_portal_plan_v24 import submit
from test_ui import launch, menu_item


def run(args, browser, engine):
    with lab.isolated(args) as (ctl, block, admin, client, port, password):
        (uid, customer, creds), (_, other, _) = lab.prepare(ctl, admin, client)
        admin("commerce/action", dict(action="adjust", account=uid, amount=500,
                                     key=secrets.token_hex(14), text="本地测试"))
        st = admin("state")
        c = st["catalog"]
        c["nodes"][0].update(address=block+"2", bind=block+"2")
        c["templates"][0]["allow"] = [block+"0/28"]
        draft = admin("plans", {"catalog": c, "revision": st["revision"]})
        assert admin("plans/"+draft["id"]+"/apply", {})["job"]["status"] == "succeeded"
        if args.audit:
            admin("security/records",dict(action="install",reason="isolated IX test",confirm=True,password=password))
            admin("security/records",dict(action="policy",reason="isolated IX test",password=password,
                confirm=True,policy=dict(enabled=True,months=6,version=0,nodes=["front"])))
            lab.wait(lambda: admin("security/records")["sources"].get("front"),"IX collection lease")
        origin = f"https://127.0.0.1:{port}"
        errors = []

        def tab(width):
            page = browser.new_page(ignore_https_errors=True, locale="zh-CN", service_workers="block",
                                    reduced_motion="reduce", viewport={"width": width, "height": 860})
            page.set_default_timeout(10000)
            page.on("pageerror", lambda e: errors.append(str(e)))
            page.route("**/*", lambda r: r.continue_() if r.request.url.startswith(origin+"/") else r.abort())
            return page

        def capture(page, key):
            assert not errors, errors
            overflow = page.evaluate("""() => [...document.querySelectorAll(
              'html,.sheet-body,.self-source,.self-product,.ix-binding,.self-grant,.self-rule'
            )].filter(e=>e.clientWidth && e.scrollWidth>e.clientWidth+1).map(e=>e.className)""")
            assert not overflow, (key, overflow)
            page.screenshot(path=args.work / f"{engine}-ix-{key}.png")

        page = tab(1380)
        loc = page.locator
        page.goto(origin + "/admin#commerce", wait_until="networkidle")
        loc("#password").fill(password)
        loc("#login [type=submit]").click()
        loc("[data-do=biz-section][data-id=plans]").click()
        loc("[data-do=biz-offer]").first.click()

        def field(name):
            return loc(f"#sheet [name={name}]")

        field("name").fill("纯 IX 套餐")
        field("self_product_type").select_option("ix")
        for hidden in ("template", "destination", "sp_destination_mode", "sp_allow_proxy", "cycle"):
            expect(field(hidden)).to_be_hidden()
        expect(field("sp_templates").nth(1)).to_be_hidden()
        field("sp_templates").first.check()
        field("public").check()
        for k, v in dict(sp_templates0="IX A", sp_first="20001", sp_last="20003", sp_limit="2",
                         sp_target_ports="8443", sp_addresses=block+"3", price="1.50", quota="1",
                         ix_max_ips="1", ix_change_seconds="0", self_product_reserve="2").items():
            field(k).fill(v)
        expect(field("cycle")).to_be_visible()
        field("ix_max_ips").scroll_into_view_if_needed()
        capture(page, "publish")
        submit(page, close=False)
        expect(loc("#sheet-title")).to_have_text("确认发布")
        expect(loc("#sheet")).to_contain_text("纯 IX 转发")
        submit(page)
        offer, = customer("portal/state")["plans"]
        assert offer["selfservice"]["ix"]["max_ips"] == 1
        page.close()
        page = tab(360)
        loc = page.locator
        page.goto(origin + "/portal", wait_until="networkidle")
        for key in ("email", "password"):
            loc(f"#portal-login [name={key}]").fill(creds[key])
        loc("#portal-login [type=submit]").click()
        expect(loc(".portal-identity")).to_contain_text(creds["email"])
        menu_item(page, "plans", "#portal-nav").click()
        expect(loc("#portal-plans")).to_contain_text("纯 IX 转发")
        loc(f'[data-do=buy][data-id="{offer["id"]}"]').click()
        submit(page)
        menu_item(page, "selfservice", "#portal-nav").click()
        btn = loc("[data-do=self-fronts]")
        expect(btn).to_be_visible()
        expect(loc("[data-do=self-create]")).to_have_count(0)

        def bind(ip):
            btn.click()
            field("fronts").fill(ip)
            submit(page)
            expect(loc(".ix-binding code")).to_have_text(ip, timeout=30000)

        bind(block+"4")
        capture(page, "binding")
        loc("[data-do=self-create]").click()
        field("name").fill("自备落地")
        loc("#sheet [name=protocol]").select_option("both")
        loc("#sheet [name=target_host]:visible").fill(block+"3")
        loc("#sheet [name=target_port]:visible").fill("8443")
        submit(page, close=False)
        if loc("[data-self-proposed]:visible").count():
            submit(page)
        expect(loc(".self-rule .status")).to_have_text("已确认", timeout=30000)
        info = customer("portal/selfservice")
        rule, = info["rules"]
        endpoint = block+"2:"+str(rule["port"])
        assert rule["endpoints"] == [endpoint]
        assert "private-template" not in str(info)
        assert block+"4" not in str(other("portal/selfservice"))
        capture(page, "active")

        def access(container, protocol, allowed):
            probe = lab.TRAFFIC.replace("127.0.0.1", block+"2").replace("5000)", "2000)")
            nonce = secrets.token_hex(10)
            result = subprocess.run(["docker","exec",container,"node","-e",probe,str(rule["port"]),protocol,nonce],
                                    capture_output=True,timeout=12,text=True)
            if allowed:
                assert result.returncode == 0 and nonce in result.stdout, (protocol,result.returncode)
            else:
                assert result.returncode in (0,3,5) and not result.stdout.strip(), (protocol,result.returncode)

        for network in ("tcp", "udp"):
            access(args.echo_b, network, True)
            access(args.echo_a, network, False)
        bind(block+"3")
        for network in ("tcp", "udp"):
            access(args.echo_a, network, True)
            access(args.echo_b, network, False)
        assert customer("portal/selfservice")["rules"][0]["endpoints"] == [endpoint]
        if args.audit:
            def records(kind):
                now = int(time.time()*1000)
                return admin("security/records", dict(action="search",reason="test port ownership",
                    filter={"from":now-600000,"until":now+3000,"kind":kind,"account":uid,"port":rule["port"]}))["rows"]
            leases=records("lease")
            assert any(r.get("until_ms") and r["paths"][0]["fronts"]==[block+"4"] for r in leases),leases
            assert any(not r.get("until_ms") and r["paths"][0]["fronts"]==[block+"3"] for r in leases),leases
            def observed():
                rows=records("connection")
                paths={(e["connection"]["protocol"],e["connection"]["peer"].split(":")[0],e["connection"]["phase"]) for e in rows}
                return all((p,block+i,stage) in paths for p in ("tcp","udp") for i in ("3","4") for stage in ("open","denied"))
            lab.wait(observed,"actual client accepted and denied by owner at event time")
            other("security/records",None,401)
            print("PASS", engine,"historical per-account whitelist and TCP/UDP denial evidence",flush=True)
        assert not errors, errors
        print("PASS", engine, "publish, buy, bind, restrict, rebind, TCP+UDP, one stable IX endpoint", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--audit",action="store_true")
    parser.add_argument("--browser", choices=("chromium", "webkit", "both"), default="both")
    parser.add_argument("--work", type=Path, default=lab.ROOT / "bin/ix-products")
    options = parser.parse_args()
    options.work = options.work.resolve()
    options.work.mkdir(parents=True, exist_ok=True)
    with sync_playwright() as pw:
        for name in ("chromium", "webkit") if options.browser == "both" else (options.browser,):
            with launch(pw, name) as b:
                run(options, b, name)
