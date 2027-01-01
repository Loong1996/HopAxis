#!/usr/bin/env python3
"""Loopback-only route diagnosis on two real Nodes. No credentials are exported."""
import argparse
import json
import secrets
import socket
import socketserver
import tempfile
import threading
import time
from contextlib import ExitStack
from pathlib import Path

from playwright.sync_api import expect, sync_playwright

from test_modules import check_layout
from test_ui import Echo, launch, running, spare_port
from isolated_next import UDP


def check_recovery(call, edge, resume, data, wait):
    def counters():
        hops = call("route-health?service=web&entry=a")["hops"]
        assert len(hops) == 2 and all(h["applied"] for h in hops)
        return [next((r for r in h.get("counters", []) if r["network"] == "tcp"), {}) for h in hops]

    start = time.monotonic()
    while time.monotonic() - start < 95:
        with socket.create_connection(("127.0.0.1", edge), timeout=3) as conn:
            conn.sendall(b"one-way-data")
            assert not conn.recv(32)
        rows = counters()
        if all(r.get("issue") == "oneway" for r in rows):
            # The controller records whole seconds.
            assert time.monotonic() - start >= 29
            assert all(r.get("ready") and r.get("up") and not r.get("down") for r in rows)
            break
        time.sleep(2)
    else:
        raise AssertionError("no sustained one-way alert")

    time.sleep(8)
    assert all(r.get("issue") == "oneway" for r in counters()), "idle misreported as recovery"
    resume.set()
    data()
    wait(lambda: all(r.get("down") and r.get("last_reply") and not r.get("issue") for r in counters()))
    print("PASS sustained one-way traffic on both hops, idle hold and recovery on real replies")


def run(args):
    resume = threading.Event()
    if not args.recovery:
        resume.set()

    class Target(Echo):
        def handle(self):
            if resume.is_set():
                return super().handle()
            self.request.settimeout(5)
            self.request.recv(4096)

    with ExitStack() as stack:
        root = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="health-path-")))
        echo = stack.enter_context(socketserver.ThreadingTCPServer(("127.0.0.1", 0), Target))
        threading.Thread(target=echo.serve_forever, daemon=True).start()
        stack.callback(echo.shutdown)
        target_udp=stack.enter_context(socketserver.ThreadingUDPServer(echo.server_address, UDP))
        threading.Thread(target=target_udp.serve_forever, daemon=True).start()
        stack.callback(target_udp.shutdown)
        target = "127.0.0.1:" + str(echo.server_address[1])
        pw = stack.enter_context(sync_playwright())
        ports = set()
        while len(ports) < 4:
            ports.add(spare_port(socket.AF_INET))
        control, edge, relay, probe = ports
        address = f"127.0.0.1:{control}"
        password = secrets.token_urlsafe(24)
        origin = "https://" + address
        base = origin + "/api/v2/"
        stack.enter_context(running(args.binary, ["controller", "--listen", address, "--data", root/"controller"],
                                    HOPAXIS_ADMIN_PASSWORD=password, HOPAXIS_ALLOW_OFFICIAL_PACKAGES="0",
                                    HOPAXIS_MIRROR_ONLY="1", HOPAXIS_AUTO_CHECK="0"))
        for _ in range(120):
            try:
                with socket.create_connection(("127.0.0.1", control), timeout=.2):
                    break
            except OSError:
                time.sleep(.1)
        api = pw.request.new_context(ignore_https_errors=True)
        stack.callback(api.dispose)

        def call(path="state", data=None):
            reply = api.fetch(base+path, data=data, method="GET" if data is None else "POST")
            assert reply.ok, (reply.status, path, reply.text()[:160])
            return reply.json()

        def apply(catalog):
            plan = call("plans", dict(catalog=catalog, revision=call()["revision"]))
            call("plans/"+plan["id"]+"/apply", {})

        call("login", {"password": password})
        nodes = [dict(id="a", name="本地入口", address="127.0.0.1", bind="127.0.0.1", pool=str(edge)),
                 dict(id="b", name="测试中转", address="127.0.0.1", bind="127.0.0.1",
                      pool=f"{relay},{probe}", ix_probe_port=probe)]
        apply({"nodes": nodes})
        for item in nodes:
            key = item["id"]
            reg = call("nodes/"+key+"/enroll", {})
            token = root / (key+".token")
            token.write_text(reg["token"])
            token.chmod(0o600)
            stack.enter_context(running(args.binary, ["node", "--id", key, "--data", root/key,
                      "--controller", origin, "--fingerprint", reg["fingerprint"], "--token-file", token]))

        def wait(cond):
            for _ in range(210):
                if cond():
                    return
                time.sleep(.15)
            raise AssertionError("timeout on protected local fixture")

        wait(lambda: all(v["online"] for v in call()["nodes"]))
        tpl = dict(id="test", name="回环", driver="native", protocol="both", allow=["127.0.0.1"],
                   paths=[dict(entry="a", hops=["b"])], meter=True)
        apply(dict(nodes=nodes, templates=[tpl], services=[dict(id="web", name="仅供测试", template_id="test",
                                                               port=edge, target=target)]))
        wait(lambda: len(call()["plan"]["routes"]) == 1)

        def data():
            with socket.create_connection(("127.0.0.1", edge), timeout=3) as sock:
                sock.sendall(b"hopaxis-check")
                assert sock.recv(13) == b"hopaxis-check"

        def udp_echo():
            with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
                sock.settimeout(3)
                body = secrets.token_bytes(64)
                sock.sendto(body, ('127.0.0.1',edge))
                assert sock.recv(256) == body

        def checked():
            response = call("route-health?service=web&entry=a")
            return any(len(row.get("checks", [])) == 2 and all(v.get("samples") for v in row["checks"])
                       for row in response.get("sources", []))

        wait(checked)
        if args.recovery:
            check_recovery(call, edge, resume, data, wait)
        data()
        wait(lambda: all(any(row.get("down") for row in h.get("counters", []))
                         for h in call("route-health?service=web&entry=a")["hops"]))
        udp_echo()
        wait(lambda: all(any(row.get('down_packets') for row in h.get('counters', []))
                         for h in call('route-health?service=web&entry=a')['hops']))
        assert all(row['resources'].get('probe_port') == 19001 for row in call()['nodes'])
        print("PASS real dual protocol IX, authenticated TCP/UDP reply, automatic port and pinned IX port")
        last_test=0
        for engine in ("chromium", "webkit") if args.browser == "both" else (args.browser,):
            browser = launch(pw, engine)
            stack.callback(browser.close)
            page = browser.new_page(ignore_https_errors=True, reduced_motion="reduce", locale="zh-CN",
                                    viewport={"width": 1280, "height": 800}, service_workers="block")
            errors = []
            page.on("pageerror", lambda e: errors.append(str(e)))
            page.route("**/*", lambda r: r.continue_() if r.request.url.startswith(origin+"/") else r.abort())
            page.set_default_timeout(10000)
            assert page.request.post(base+"login", data={"password": password}).ok
            page.goto(origin+"/admin#routes", wait_until="networkidle")
            loc = page.locator
            # Qinglan's summary also offers diagnosis, while hop ACLs live on the topology.
            if not loc('[data-do=map-access]:visible').count():
                loc('[data-do=select-service][data-id=web]').first.click()
            toggle = loc('[data-do=map-access]')
            expect(toggle).to_have_attribute("aria-pressed","false")
            toggle.click()
            relay_acl = loc('[data-ports][data-node=b]')
            expect(relay_acl).to_contain_text("127.0.0.1/32")
            expect(relay_acl).to_contain_text("已生效")
            loc('.station[data-id=b]').click()
            loc('#sheet [data-inbound] > summary').click()
            expect(loc('#sheet .acl-port')).to_contain_text(str(relay))
            expect(loc('#sheet .acl-port')).to_contain_text("本地入口")
            expect(loc('#sheet .acl-port')).to_contain_text("仅供测试")
            page.keyboard.press("Escape")
            if args.shots:
                args.shots.mkdir(exist_ok=True,parents=True)
                page.screenshot(path=args.shots/f"route-access-{engine}.png")
            toggle.click()
            loc('[data-do=route-health]').first.click()
            expect(loc(".rh-step")).to_have_count(2)
            expect(loc("#route-health")).to_contain_text("127.0.0.1/32")
            if last_test:
                page.wait_for_timeout(max(0, int((last_test+11-time.monotonic())*1000)))
            loc('[data-rh=run]').click()
            expect(loc('.rh-alert')).to_contain_text("分段检查已完成", timeout=35000)
            last_test=time.monotonic()
            expect(loc('[data-tcp-result]')).to_have_count(2)
            expect(loc('[data-udp-result=send]')).to_contain_text('8 / 8')
            expect(loc('[data-udp-result=target]')).to_contain_text('确认可达')
            expect(loc('[data-udp-result=send]')).to_contain_text('回传抖动')
            udp_echo()
            data()
            expect(loc('.rh-overview')).to_contain_text('各跳均有回传',timeout=22000)
            expect(loc('.rh-step .rh-sample[data-row-key=udp] .rh-window').first).to_contain_text('1 包',timeout=15000)
            if args.shots:
                loc('[data-udp-result=send]').scroll_into_view_if_needed()
                page.screenshot(path=args.shots/f"udp-{engine}.png")
            loc('.rh-consent summary').click()
            loc('[data-rh=capture]').click()
            expect(loc('.rh-alert')).to_contain_text("授权")
            loc('[name=rh-consent]').check()
            loc('[data-rh=capture]').click()
            expect(loc('.rh-alert')).to_contain_text("已申请")
            loc('[data-rh=stop]').click()
            expect(loc('[name=rh-consent]')).not_to_be_checked()
            with page.expect_download() as download:
                loc('[data-rh=export]').click()
            raw = download.value.path().read_text()
            assert not any(s in raw for s in [target, "127.", "本地入口", "仅供测试", "ticket", "fingerprint", "token", password])
            hops=json.loads(raw)["hops"]
            assert len(hops)==2 and hops[0]['udp']['back']['received']==8
            assert hops[1]['udp']['out']['verdict']=='reply'
            assert any(s.get('delta',{}).get('down_packets') for s in hops[0]['samples'])
            for width in [1280, 360, 320]:
                page.set_viewport_size({"width": width, "height": 810})
                check_layout(page)
                assert loc('.sheet-body').evaluate("e=>e.scrollWidth<=e.clientWidth+2")
                if args.shots:
                    args.shots.mkdir(exist_ok=True, parents=True)
                    page.screenshot(path=args.shots/f"health-{engine}-{width}.png")
            assert not errors, errors
            print("PASS", engine, "route, watch permission, report, desktop, mobile")
            page.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True)
    parser.add_argument("--recovery", action="store_true", help="verify one-way detection and recovery before UI tests")
    parser.add_argument("--browser", choices=["both", "chromium", "webkit"], default="both")
    parser.add_argument("--shots", type=Path)
    run(parser.parse_args())
