#!/usr/bin/env python3
"""Run the management-relay UI on loopback. --tcp exercises the dedicated SSH transport and recovery."""
import argparse
import contextlib
from pathlib import Path
import secrets
import socket
import tempfile
import time

from playwright.sync_api import expect, sync_playwright
from test_ui import launch, menu_item, running, spare_port

ROOT = Path(__file__).resolve().parents[1]


def run(options, engine, pw):
    with contextlib.ExitStack() as stack:
        work = Path(stack.enter_context(tempfile.TemporaryDirectory(dir=options.work)))
        password = secrets.token_urlsafe(25)
        port = spare_port(socket.AF_INET)
        addr = f"127.0.0.1:{port}"
        origin = f"https://{addr}"
        passwd = work / "admin"
        passwd.write_text(password)
        passwd.chmod(0o600)
        ctrl = ["controller", "--profile", "light", "--listen", addr, "--unattended-setup",
                "--password-file", passwd, "--data", work / "ctl", "--advertise", origin]
        if options.tcp:
            ctrl += ["--node-tcp-listen", "127.0.0.1:" + str(spare_port(socket.AF_INET))]
        server = stack.enter_context(running(options.binary, ctrl))
        nodes = {}
        for _ in range(150):
            if server.poll() is not None:
                raise RuntimeError("isolated controller stopped")
            try:
                with socket.create_connection(("127.0.0.1", port), timeout=.1):
                    break
            except OSError:
                time.sleep(.05)
        browser = launch(pw, engine)
        stack.callback(browser.close)
        page = browser.new_page(ignore_https_errors=True, locale="zh-CN",
                                viewport={"width": 1420, "height": 1000}, reduced_motion="reduce")
        page.set_default_timeout(11000)
        loc = page.locator
        errors = []
        page.on("pageerror", lambda exc: errors.append(str(exc)))
        page.on("response", lambda reply: errors.append((reply.url, reply.status))
                if "/assets/" in reply.url and reply.status >= 400 else None)
        page.route("**/*", lambda r: r.continue_() if r.request.url.startswith(origin + "/") else r.abort())

        def snapshot(label):
            if options.screenshots and engine == "chromium":
                options.screenshots.mkdir(exist_ok=True, parents=True)
                page.screenshot(path=options.screenshots / f"management-relays-{label}.png",
                                full_page=label=="desktop", caret="initial")

        def api(path="management-relays", payload=None):
            url = origin + "/api/v2/" + path
            response = page.request.get(url) if payload is None else page.request.post(url, data=payload)
            assert response.ok, (path, response.status, response.json().get("error"))
            return response.json()

        def fit():
            overflow = page.evaluate("""Array.from(document.querySelectorAll(
              'html,main,#management-relays,.relay-leg,dialog[open],dialog[open] .sheet-body'))
              .filter(x=>x.scrollWidth>x.clientWidth+1).map(x=>[x.tagName,x.className,x.scrollWidth,x.clientWidth])""")
            assert not overflow, overflow

        def wait_for(test, timeout=25):
            for _ in range(timeout * 5):
                out = test()
                if out:
                    return out
                page.wait_for_timeout(200)
            raise AssertionError((api(), errors))

        def click(action, key=""):
            if action == "page":
                menu_item(page, key).click()
                return
            attr = f'[data-id="{key}"]' if key else ""
            loc(f'[data-do="{action}"]{attr}:visible').first.click()

        def submit():
            loc('#sheet [type="submit"]').click()
            page.wait_for_selector("body:not(.busy)", state="attached")
            if loc("#sheet-error:visible").count():
                raise AssertionError(loc("#sheet-error").inner_text())

        def accept(preview=True):
            if preview:
                submit()
            fit()
            loc("#sheet [name=confirm]").check()
            submit()
            expect(loc("#sheet")).not_to_be_visible()

        def node(node_id, endpoint, allow=False):
            reg = api(f"nodes/{node_id}/enroll", {})
            token = work / (node_id + ".token")
            token.write_text(reg["token"])
            token.chmod(0o600)
            args = ["node", "--data", work / node_id, "--id", node_id, "--controller", endpoint,
                    "--fingerprint", reg["fingerprint"], "--token-file", token]
            if allow:
                args.append("--allow-management-relays")
            process = stack.enter_context(running(options.binary, args))
            nodes[node_id] = (process,args)
            wait_for(lambda: api("onboarding/" + node_id)["online"])
            assert process.poll() is None
            return api("onboarding/" + node_id)["node_key"]

        def create(front="front"):
            port = spare_port(socket.AF_INET)
            bind = "127.0.0.1:" + str(port)
            route = ("tcp://" if options.tcp else "https://") + bind
            click("relay-create")
            loc("[name=relayNode]").select_option("ix")
            loc("[name=relayFront]").select_option(front)
            if options.tcp:
                loc("[name=relayTransport]").select_option("tcp")
            expect(loc("[name=relayEndpoint]")).to_have_value("")
            loc("[name=relayListen]").fill(bind)
            loc("[name=relaySource]").fill("127.0.0.1")
            loc("[name=relayEndpoint]").fill(route)
            expect(loc("#relay-loop")).to_contain_text("回环地址指向 IX 本机")
            fit()
            accept()
            return wait_for(lambda: next((r for r in api()["routes"] if r["endpoint"]==route and r["ready"]), None))

        page.goto(origin + "/admin#management-relays", wait_until="networkidle")
        loc("#password").fill(password)
        loc('#login [type="submit"]').click()
        page.wait_for_selector("#management-relays, .startup [role=alert]")
        if loc(".startup [role=alert]").count():
            cause = page.evaluate("""async()=>{try{await import('/assets/console.js');return 'Check linked stylesheets'}catch(e){return String(e)}}""")
            raise AssertionError((cause, errors))
        expect(loc("#management-relays")).to_contain_text("尚未授权")
        guide = loc("main .relay-guide")
        guide.locator("summary").click()
        expect(guide).to_contain_text("能直接访问面板的节点无需配置")
        expect(guide).to_contain_text("不改变客户的业务线路")
        expect(guide).to_contain_text("SSH")
        guide.locator("summary").click()
        catalog = {"nodes":[{"id":"front","name":"内网前置","address":"127.0.0.1"},
                            {"id":"ix","name":"独立 IX","address":"127.0.0.1"}]}
        if options.tcp:
            catalog["nodes"].append({"id":"standby", "name":"备用前置","address":"127.0.0.1"})
        preview = api("plans", {"revision":0, "catalog":catalog})
        api("plans/" + preview["id"] + "/apply", {})
        node("front", origin, allow=True)
        if options.tcp:
            node("standby",origin,allow=True)
            wait_for(lambda: all(n["tcp"] for n in api()["fronts"] if n["id"] != "ix" and n["online"]))
        click("refresh")
        expect(loc("#management-relays")).to_contain_text("内网前置")
        main = create()
        click("page", "resources")
        click("enroll", "ix")
        expect(loc("[name=manager]")).to_have_value(main["endpoint"])
        expect(loc("[name=manager]")).not_to_be_editable()
        expect(loc("[name=viaProxy]")).to_be_disabled()
        if loc("#join-files:not([open]) > summary").is_visible():
            loc("#join-files > summary").click()
        loc("[name=source]").select_option("offline")
        loc("[name=manifest]").fill("c" * 64)
        loc("[name=joinOffline]").fill("/srv/approved package")
        expect(loc("#join-relay-status")).to_contain_text("中继地址指向 IX 本机")
        loc("[name=localTunnel]").check()
        expect(loc("#join-relay-status")).not_to_contain_text("中继地址指向 IX 本机")
        command = loc("#join-recipe").input_value()
        assert main["endpoint"] in command and "HOPAXIS_INSTALL_TRACE=''" in command
        fit()
        snapshot("wizard")
        loc("#sheet .sheet-body").evaluate("el=>el.scrollTop=0")
        expect(loc("#join-relays")).to_contain_text("自动选择已就绪的主备中继")
        snapshot("wizard-path")
        click("node-relays", "ix")
        # Stay in the nested editor for longer than one scheduled poll.
        # Cancel should resume the same form without changing its command.
        page.wait_for_timeout(3100)
        with page.expect_request(lambda r: r.url.endswith("/api/v2/onboarding/ix"),timeout=6500):
            loc('#sheet [data-do="back"]').click()
        expect(loc("#join-recipe")).to_have_value(command)
        click("node-relays", "ix")
        loc("[name=primary]").select_option("")
        loc("[name=backup]").select_option("")
        submit()
        loc("#sheet [name=confirm]").check()
        submit()
        expect(loc("[name=manager]")).to_be_editable()
        expect(loc("[name=viaProxy]")).to_be_enabled()
        expect(loc("[name=joinOffline]")).to_have_value("/srv/approved package")
        loc("[name=viaProxy]").check()
        click("node-relays", "ix")
        loc("[name=primary]").select_option(main["id"])
        submit()
        loc("#sheet [name=confirm]").check()
        submit()
        expect(loc("[name=manager]")).to_have_value(main["endpoint"])
        expect(loc("[name=viaProxy]")).not_to_be_checked()
        expect(loc("[name=viaProxy]")).to_be_disabled()
        expect(loc("[name=joinOffline]")).to_have_value("/srv/approved package")
        click("close")
        click("page", "management-relays")
        ix_key = node("ix", main["endpoint"])
        wait_for(lambda: api()["paths"][0].get("active")==main["id"])
        if options.tcp:
            wait_for(lambda: api("security/channels")["live"]["ix"]["mode"]=="tcp")
        backup = create("standby" if options.tcp else "front")
        wait_for(lambda: api()["paths"][0].get("active")==main["id"])
        click("refresh")
        expect(loc("#management-relays .status").filter(has_text="前置已就绪")).to_have_count(2)
        expect(loc("#management-relays")).to_contain_text("IX 当前使用")
        expect(loc(".side-base .fleet")).to_contain_text("3 / 3" if options.tcp else "2 / 2")
        page.wait_for_selector("body:not(.busy)", state="attached")
        fit()
        snapshot("desktop")
        page.set_viewport_size({"width":360, "height":820})
        page.emulate_media(color_scheme="dark")
        fit()
        snapshot("mobile")
        click("relay-path", "ix")
        loc("[name=primary]").select_option(backup["id"])
        loc("[name=backup]").select_option(main["id"])
        if options.tcp:
            loc("[name=failback]").check()
        accept()
        wait_for(lambda: api()["paths"][0].get("active")==backup["id"])
        assert api("onboarding/ix")["node_key"]==ix_key
        click("relay-test", backup["id"])
        accept(False)
        wait_for(lambda: api()["paths"][0].get("active")==backup["id"])
        click("relay-create", "ix")
        loc("[name=relayMode]").select_option("reverse_ssh")
        expect(loc("#relay-fields")).to_contain_text("SSH 主机指纹")
        fit()
        snapshot("reverse")
        click("close")
        page.evaluate("localStorage.setItem('hopaxis-language','en')")
        page.reload(wait_until="networkidle")
        expect(loc("#management-relays")).to_contain_text("Available fronts")
        expect(loc("#management-relays")).to_contain_text("Active on IX")
        fit()
        snapshot("mobile-en")
        assert not errors, errors
        print("PASS", engine, "TCP" if options.tcp else "mTLS", "relay, enrollment, manual switch, identity, desktop/mobile and English", flush=True)
        if options.tcp:
            assert api()["paths"][0]["failback"]
            # Stop only the newly spawned test front. The IX must retain
            # its own certificate while reaching the second authorized front.
            proc, args = nodes["standby"]
            proc.terminate()
            proc.wait(timeout=8)
            wait_for(lambda: api()["paths"][0].get("active") == main["id"], 45)
            assert api("security/channels")["live"]["ix"]["mode"] == "tcp"
            print("PASS",engine,"TCP automatic failover",flush=True)
            restored = stack.enter_context(running(options.binary,args))
            wait_for(lambda: api()["paths"][0].get("active") == backup["id"], 95)
            assert restored.poll() is None and api("onboarding/ix")["node_key"] == ix_key
            assert api("security/channels")["live"]["ix"]["mode"] == "tcp"
            print("PASS",engine,"TCP verified automatic failback and stable identity",flush=True)
            def set_path(**changes):
                preview = api("management-relays/preview", {"action":"path", "review":api()["review"],
                                                          "path":{"node":"ix", **changes}})
                api("management-relays/apply", {"approval":preview["approval"]})
            def direct(mode):
                p = api()["paths"][0]
                return not p.get("active") and not p.get("error") and api(
                    "security/channels")["live"]["ix"]["mode"] == mode
            page.reload(wait_until="networkidle")
            expect(loc("#management-relays")).to_contain_text("Active on IX")
            click("relay-path", "ix")
            loc("[name=primary]").select_option("direct-tcp")
            expect(loc("[name=backup]")).to_have_value("")
            expect(loc("[name=failback]")).to_be_hidden()
            fit()
            snapshot("direct-tcp")
            accept()
            wait_for(lambda: direct("tcp"))
            # Stop the active relay frontend explicitly. Registration and
            # updates on the approved direct address must keep working.
            tick = api("security/channels")["live"]["ix"]["seen"]
            restored.terminate()
            restored.wait(timeout=8)
            wait_for(lambda: api("security/channels")["live"]["ix"]["seen"] > tick)
            assert api("onboarding/ix")["node_key"] == ix_key
            set_path(primary=main["id"])
            wait_for(lambda: api()["paths"][0].get("active")==main["id"])
            set_path()
            wait_for(lambda: direct("mtls"))
            print("PASS",engine,"direct TCP and explicit return to mTLS",flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--tcp", action="store_true", help="Use the dedicated TCP relay with two real fronts")
    parser.add_argument("--work", type=Path, default=ROOT/"bin/node-packages-qa")
    parser.add_argument("--screenshots", type=Path)
    parser.add_argument("--browser", choices=["webkit","chromium","both"], default="both")
    opts = parser.parse_args()
    opts.binary = opts.binary.resolve()
    opts.work.mkdir(parents=True, exist_ok=True)
    with sync_playwright() as playwright:
        for browser in (["chromium","webkit"] if opts.browser=="both" else [opts.browser]):
            run(opts, browser, playwright)
