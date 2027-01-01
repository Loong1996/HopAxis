#!/usr/bin/env python3
"""Exercise target pools and quota dispatch through a local console and three mTLS Nodes."""
import argparse
import contextlib
from datetime import datetime, timezone
from pathlib import Path
import secrets
import socket
import socketserver
import sqlite3
import tempfile
import threading
import time

from playwright.sync_api import expect, sync_playwright

from test_ui import launch, menu_item, running


HOST = "127.0.0.1"


class Echo(socketserver.BaseRequestHandler):
    def handle(self):
        if isinstance(self.request, tuple):
            data, sock = self.request
            sock.sendto(self.server.tag + data, self.client_address)
        else:
            while data := self.request.recv(1):
                self.request.sendall(self.server.tag + data)


def ports(count):
    with contextlib.ExitStack() as stack:
        result = []
        while len(result) < count:
            tcp = stack.enter_context(socket.socket())
            tcp.bind((HOST, 0))
            udp = stack.enter_context(socket.socket(type=socket.SOCK_DGRAM))
            try:
                udp.bind(tcp.getsockname())
            except OSError:
                continue
            result.append(tcp.getsockname()[1])
        return result


def wait(label, test, timeout=15):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if test():
            return
        time.sleep(.2)
    raise AssertionError(f"Timed out waiting for {label}")


def ping(sock):
    sock.sendall(b"?")
    reply = sock.recv(2)
    assert reply in (b"A?", b"B?"), reply
    return reply[:1]


def sample(port, count=1, udp=False):
    tags = b""
    with contextlib.ExitStack() as stack:
        for _ in range(count):
            # Keep sockets open so each probe has a distinct source port.
            sock = stack.enter_context(socket.socket(type=socket.SOCK_DGRAM if udp else socket.SOCK_STREAM))
            sock.settimeout(12)
            sock.connect((HOST, port))
            tag = ping(sock)
            assert ping(sock) == tag
            tags += tag
    return tags


def exercise(binary, browser):
    with contextlib.ExitStack() as stack:
        root = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-targets-")))
        ctl, direct, relay, dynamic, ix, ix2, iy, first, second, refused, probing = ports(11)
        for tag, port in [(b"A", first), (b"B", second)]:
            for cls in (socketserver.ThreadingTCPServer, socketserver.UDPServer):
                srv = stack.enter_context(cls((HOST, port), Echo))
                srv.tag = tag
                threading.Thread(target=srv.serve_forever, daemon=True).start()
                stack.callback(srv.shutdown)

        bad = f"{HOST}:{refused}"
        a, b = f"{HOST}:{first}", f"{HOST}:{second}"
        origin = f"https://{HOST}:{ctl}"
        secret = secrets.token_urlsafe(22)
        server = stack.enter_context(running(binary, [
            "controller", "--listen", f"{HOST}:{ctl}", "--data", root / "ctl",
        ], HOPAXIS_ADMIN_PASSWORD=secret))

        def listening():
            assert server.poll() is None
            try:
                with socket.create_connection((HOST, ctl), timeout=.2):
                    return True
            except OSError:
                return False

        wait("controller", listening)
        page = browser.new_page(ignore_https_errors=True, locale="zh-CN", reduced_motion="reduce",
                                service_workers="block", viewport={"width": 1440, "height": 960})
        stack.callback(page.close)
        page.set_default_timeout(6500)
        errors = []

        def local(route):
            if route.request.url.startswith(origin + "/"):
                return route.continue_()
            errors.append("blocked non-local request")
            route.abort()

        page.context.route("**/*", local)
        page.on("pageerror", lambda error: errors.append(str(error)))
        loc = page.locator

        def api(path, data=None):
            url = origin + "/api/v2/" + path
            res = page.request.get(url) if data is None else page.request.post(url, data=data)
            assert res.ok, (path, res.status, res.text())
            return res.json()

        def click(selector):
            loc(selector + ":visible").first.click()
            expect(loc("body.busy")).to_have_count(0)

        def submit():
            click('#sheet [type="submit"]')
            assert not loc("#sheet-error:visible").count(), loc("#sheet-error").inner_text()

        def field(key):
            return loc(f'#sheet [name="{key}"]:visible')

        page.goto(origin + "/admin", wait_until="networkidle")
        page.fill("#password", secret)
        click('#login [type="submit"]')
        expect(loc(".welcome")).to_be_visible()
        pools = {"entry": [direct, relay, dynamic, probing], "x": [ix, ix2], "y": [iy]}
        catalog = {
            "nodes": [dict(id=n, name=n, address=HOST, bind=HOST, egress_ip=HOST,
                           pool=",".join(map(str, values))) for n, values in pools.items()],
            "templates": [
                dict(id=key, name=key, driver="native" if key == "direct" else "gost",
                     protocol="both", allow=[HOST], paths=[dict(entry="entry", hops=hops)], policy=policy)
                for key, hops, policy in [
                    ("direct", [], None), ("fixed", ["x"], None),
                    ("dynamic", [], dict(strategy="failover", exits=["x", "y"])),
                ]
            ],
        }
        catalog["templates"].append(dict(id="health", name="health", driver="native",
                                         protocol="tcp", paths=[dict(entry="entry")], allow=[HOST]))
        plan = api("plans", dict(revision=0, catalog=catalog))
        assert api("plans/" + plan["id"] + "/apply", {})["job"]["status"] == "succeeded"
        # Explicit short upload intervals keep the isolated fixture independent
        # of a production preset's one-to-five-minute idle upload schedule.
        api("management-traffic", dict(action="default", revision=1, policy=dict(
            mode="custom", heartbeat=2, idle=3, idle_after=60, reconcile=60,
            inventory=600, resources=30, meter=5, usage=5, idle_usage=5)))
        pin = api("state")["fingerprint"]
        for name in pools:
            token = root / (name + ".token")
            token.write_text(api("nodes/" + name + "/enroll", {})["token"])
            token.chmod(0o600)
            stack.enter_context(running(binary, [
                "node", "--data", root / name, "--id", name, "--controller", origin,
                "--fingerprint", pin, "--token-file", token,
            ]))
        wait("enrollment", lambda: sum(n["online"] for n in api("state")["nodes"]) == 3)
        # Loopback is intentionally unmetered. Seed only each disposable Node's
        # pending sample. Its real batching, mTLS exchange and ACK run unchanged.
        for name in ("x", "y"):
            with contextlib.closing(sqlite3.connect(root / name / "node.db")) as db, db:
                db.execute("INSERT INTO pending(day,role,service,listener,rx,tx,incomplete) "
                           "VALUES(?,'host','','fixture',?,0,0)",
                           (datetime.now(timezone.utc).date().isoformat(), 1 << 30))

        click("[data-do=refresh]")

        def configure(key, port, strategy, primary, backup="", edit=False):
            click("[data-do=edit-services]" if edit else "[data-do=new-services]")
            if not edit:
                field("template_id").select_option(key)
                field("port").fill(str(port))
                field("name").fill(key)
            field("target").fill(primary)
            if strategy or edit:
                if not field("target_strategy").count():
                    loc("#sheet summary").filter(has_text="多落地").click()
                field("target_strategy").select_option(strategy)
                field("other_targets").fill(backup)
            if key=="health":
                field("probe_seconds").fill("5")
                field("recover_seconds").fill("10")
                field("no_failback").check()
                field("keep_sessions").check()
                loc("#sheet summary").filter(has_text="监听与回源").last.click()
                field("listen_family").select_option("ipv4")
                field("target_family").select_option("ipv4")
            submit()
            expect(loc("#sheet-title")).to_have_text("变更预览")
            if backup:
                expect(loc("#sheet .route-line .chain")).to_have_count(2)
                for address in (primary, backup):
                    expect(loc("#sheet .route-line")).to_contain_text(address)
                expect(loc("#sheet")).not_to_contain_text("缺少所选驱动")
                click('#sheet [data-do=back]')
                expect(field("target_strategy")).to_have_value(strategy)
                expect(field("other_targets")).to_have_value(backup)
                submit()
            submit()
            expect(loc(".job-result.success")).to_contain_text(key, timeout=30000)
            service = next(s for s in api("state")["catalog"]["services"] if s["name"] == key)
            expect(loc(".service-heading h2")).to_have_text(key)
            assert service["target"] == primary
            if backup:
                expect(loc(".service .station.target")).to_have_count(2)
                expect(loc(".service .route-line .chain")).to_have_count(2)
                for address in (primary, backup):
                    expect(loc(f'.station.target[data-id="{address}"]')).to_be_visible()
                    expect(loc(".service .route-line")).to_contain_text(address)
                want = dict(strategy=strategy, addresses=[primary, backup])
                if key == "health":
                    assert service["listen_family"] == service["target_family"] == "ipv4"
                    want.update(probe_seconds=5, recover_seconds=10, no_failback=True, keep_sessions=True)
                assert service["targets"] == want
            else:
                assert "targets" not in service
            click("[data-do=dismiss-result]")
            return service["id"]

        configure("direct", direct, "round_robin", a, b)
        for udp in (False, True):
            assert sample(direct, 4, udp) == b"ABAB"
        loc("#search").fill(b)
        expect(loc(".service-item")).to_have_count(1)
        loc("#search").fill("")
        click("[data-do=route-view][data-id=list]")
        expect(loc(".route-table tbody")).to_contain_text("共 2 个落地")
        click("[data-do=select-service]")
        with socket.create_connection((HOST, direct), timeout=3) as held:
            tag = ping(held)
            configure("direct", direct, "ip_hash", a, b, edit=True)
            assert ping(held) == tag
            hashed = sample(direct, 6) + sample(direct, 6, udp=True)
            assert len(set(hashed)) == 1
        configure("direct", direct, "failover", bad, b, edit=True)
        assert sample(direct) == b"B"
        configure("direct", direct, "", a, edit=True)
        assert sample(direct, 3) == b"AAA"
        print("PASS native TCP/UDP rotation, IP affinity, live update, TCP fallback and removal", flush=True)

        configure("fixed", relay, "round_robin", a, b)
        for udp in (False, True):
            assert sample(relay, 4, udp) == b"ABAB"
        configure("fixed", relay, "failover", bad, b, edit=True)
        assert sample(relay) == b"B"
        print("PASS fixed GOST TCP/UDP rotation and TCP fallback", flush=True)
        sid = configure("health", probing, "failover", bad, b)
        wait("entry target report", lambda: any(v.get("failed_targets")==1 and v.get("preferred_target")==2
            for n in api("state")["nodes"] for v in n.get("exits",[]) if v.get("service_id")==sid))
        click("[data-do=refresh]")
        expect(loc(".service")).to_contain_text("暂停选择")
        assert sample(probing)==b"B"
        print("PASS target health, retained sessions and IPv4 family policy", flush=True)
        sid = configure("dynamic", dynamic, "", a)
        verify_dispatch(page, api, click, field, submit, loc, dynamic, relay, sid)
        assert not errors, errors


def verify_dispatch(page, api, click, field, submit, loc, dynamic, relay, sid):
    baseline = api("state")["revision"]

    def branch():
        entry = next(n for n in api("state")["nodes"] if n["id"] == "entry")
        return next((r["branch"] for r in entry.get("exits", []) if r["service_id"] == sid), -1)

    def reported():
        return sum(d["reported"] and d["rx"] >= 1 << 30 for d in api("dispatch-quota")
                   if d["node"] in ("x", "y")) == 2

    def set_quota(node, enabled):
        click(f"[data-do=dispatch-edit][data-id={node}]")
        field("enabled").set_checked(enabled)
        field("quota").fill("1")
        field("threshold").fill("100")
        field("direction").select_option("rx")
        submit()
        if enabled:
            expect(loc("#sheet-title")).to_have_text("确认启用调度额度")
            submit()
        report = next(r for r in api("dispatch-quota") if r["node"] == node)
        assert report["excluded"] == enabled and report["limit"] == 1 << 30, report
        row = loc("#dispatch-quota .record").filter(has=loc(f"[data-id={node}]"))
        expect(row).to_contain_text("退出调度" if enabled else "未启用")

    def closed():
        with socket.create_connection((HOST, dynamic), timeout=3) as sock:
            try:
                sock.sendall(b"?")
                return sock.recv(2) == b""
            except ConnectionResetError:
                return True

    with socket.create_connection((HOST, dynamic), timeout=3) as held:
        assert ping(held) == b"A"
        wait("primary branch", lambda: branch() == 0)
        wait("host batches", reported, 45)
        menu_item(page, "dispatch-quota").click()
        expect(loc("body.busy")).to_have_count(0)
        set_quota("x", True)
        wait("alternate branch", lambda: sample(dynamic) == b"A" and branch() == 1)
        set_quota("y", True)
        wait("all dynamic candidates blocked", closed)
        assert ping(held) == b"A" and sample(relay) == b"B"
        set_quota("x", False)
        wait("primary branch restored", lambda: not closed() and sample(dynamic) == b"A" and branch() == 0)
        assert api("state")["revision"] == baseline
    print("PASS dispatch x → y → none → x, live flow and fixed IX preserved", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("--browser", choices=("chromium", "webkit"), default="chromium")
    args = parser.parse_args()
    with sync_playwright() as pw, launch(pw, args.browser) as engine:
        exercise(args.binary.resolve(), engine)
