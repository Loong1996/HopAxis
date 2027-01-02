"""Live control-channel smoke test. Temporary controller and Nodes on loopback only."""
import argparse
import contextlib
from pathlib import Path
import secrets
import socket
import tempfile
import time

from playwright.sync_api import expect, sync_playwright
from test_ui import launch, running, spare_port

HOST = "127.0.0.1"


def free_range():
    for _ in range(50):
        # Leave the OS ephemeral range free for the browser's HTTPS requests.
        base = 20000 + secrets.randbelow(12000)
        if base > 65533:
            continue
        with contextlib.ExitStack() as stack:
            try:
                for port in range(base, base + 3):
                    s = stack.enter_context(socket.socket())
                    s.bind((HOST, port))
                return base
            except OSError:
                pass
    raise RuntimeError("need three adjacent free loopback ports")


def wait(check, reason, timeout=25):
    until = time.monotonic() + timeout
    while time.monotonic() < until:
        if check():
            return
        time.sleep(.2)
    raise AssertionError(reason)


def reachable(port):
    try:
        with socket.create_connection((HOST, port), timeout=.25):
            return True
    except OSError:
        return False


def exercise(options, engine, pw):
    with contextlib.ExitStack() as stack:
        tmp = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="hop-listeners-")))
        passwd = tmp / "admin"
        password = secrets.token_urlsafe(24)
        passwd.write_text(password)
        passwd.chmod(0o600)
        port = free_range()
        addr = f"{HOST}:{port}"
        origin = "https://" + addr
        stream = f"{HOST}:{port+1}"
        upgrade = f"{HOST}:{port+2}"

        def start():
            proc = stack.enter_context(running(options.binary, [
                "controller", "--data", tmp / "ctl", "--listen", addr, "--advertise", origin,
                "--password-file", passwd, "--unattended-setup",
            ]))
            wait(lambda: reachable(port) and proc.poll() is None, "controller did not start")
            return proc

        server = start()
        browser = launch(pw, engine)
        stack.callback(browser.close)
        errors = []
        page = browser.new_page(ignore_https_errors=True, service_workers="block", locale="zh-CN",
                                viewport={"width": 1380, "height": 900}, reduced_motion="reduce")
        page.on("pageerror", lambda e: errors.append(str(e)[:200]))
        page.route("**/*", lambda r: r.continue_() if r.request.url.startswith(origin + "/") else r.abort())
        page.set_default_timeout(10500)
        loc = page.locator

        def api(path="security/channels", body=None, expected=200):
            res = page.request.fetch(origin + "/api/v2/" + path, data=body, max_redirects=0,
                                     method="GET" if body is None else "POST")
            assert res.status == expected, (path, res.status, res.text()[:150])
            return res.json()

        def open_page():
            page.goto(origin + "/admin#secure-channels", wait_until="networkidle")
            expect(loc('[data-record-action="listeners"]')).to_be_visible()

        def open_action(action):
            loc(f'[data-record-action="{action}"]').click()
            expect(loc("#sheet")).to_be_visible()

        def save():
            assert loc('#sheet [name=password]').count() == 0
            loc('#sheet [name=confirm]').check()
            loc('#sheet button[type=submit]').click()
            expect(loc("#sheet")).not_to_be_visible()
            assert not errors, errors

        def fit(name):
            over = page.evaluate("""() => [...document.querySelectorAll(
              'html,main,.sec-records,.sec-binding,.sec-channel,.sec-strip,#sheet[open],#sheet[open] .sheet-body'
            )].filter(e=>e.clientWidth && e.scrollWidth>e.clientWidth+1).map(e=>[e.className,e.scrollWidth,e.clientWidth])""")
            assert not over, (name, over)
            if options.screenshots:
                options.screenshots.mkdir(exist_ok=True, parents=True)
                page.screenshot(path=options.screenshots / f"listeners-{engine}-{name}.png")

        api("login", {"password": password})
        open_page()
        initial = api()["listeners"]
        assert initial["panel_port"] == port and not initial["tcp"]["enabled"] and not initial["http"]["enabled"]
        assert initial["tcp"]["address"] == f"0.0.0.0:{port+1}" and initial["http"]["address"] == upgrade
        open_action("listeners")
        loc("[name=tcpEnabled]").check()
        expect(loc("[name=tcpIP]")).to_have_value("0.0.0.0")
        expect(loc("[name=tcpPort]")).to_have_value(str(port + 1))
        # Never bind a wildcard during this test.
        loc("[name=tcpIP]").fill(HOST)
        loc("[name=tcpAllow]").fill(HOST)
        expect(loc("[name=httpEnabled]")).not_to_be_visible()
        loc("#sheet details > summary").first.click()
        loc("[name=httpEnabled]").check()
        expect(loc("[name=httpIP]")).to_have_value(HOST)
        expect(loc("[name=httpPort]")).to_have_value(str(port + 2))
        fit("edit")
        save()
        assert api()["tcp"] == stream and api()["http"] == upgrade
        assert api()["listeners"]["tcp"]["allow"] == [HOST+"/32"]
        assert reachable(port+1)
        assert page.request.get("http://" + upgrade + "/api/v2/state").status == 404
        assert page.request.get(origin + "/api/v2/state").ok
        print("PASS", engine, "default off, suggested ports, CLI bootstrap, user opt-in, source list", flush=True)
        # A busy port must not replace the old listener.
        with socket.socket() as blocker:
            blocker.bind((HOST, 0))
            blocker.listen()
            query = dict(version=api()["listeners"]["version"], confirm=True, interrupt=True, password=password,
                         tcp=dict(enabled=True, address=f"{HOST}:{blocker.getsockname()[1]}"))
            api("security/listeners", query, 409)
        assert api()["tcp"] == stream and reachable(port+1)

        server.terminate()
        server.wait(timeout=12)
        start()
        page.context.clear_cookies()
        api("login", {"password": password})
        assert api()["tcp"] == stream and api()["http"] == upgrade
        assert api()["listeners"]["tcp"]["allow"] == [HOST+"/32"]
        print("PASS", engine, "busy-port rollback, restart persistence", flush=True)

        names = ["front", "standby"]
        catalog = {"nodes": [{"id": n, "name": n, "address": HOST} for n in names]}
        plan = api("plans", {"revision": api("state")["revision"], "catalog": catalog})
        result = api("plans/" + plan["id"] + "/apply", {})["job"]
        wait(lambda: api("state")["revision"] == result["revision"], "could not apply test catalog")
        for name in names:
            reg = api("nodes/" + name + "/enroll", {})
            token = tmp / (name + ".token")
            token.write_text(reg["token"])
            token.chmod(0o600)
            stack.enter_context(running(options.binary, [
                "node", "--data", tmp / name, "--id", name, "--controller", origin,
                "--fingerprint", reg["fingerprint"], "--token-file", token,
            ]))
        wait(lambda: all(n["online"] and "secure-link-v1" in n["drivers"]
                         for n in api("state")["nodes"]), "nodes not ready")
        keys = {n: api("onboarding/" + n)["node_key"] for n in names}

        def confirmed(mode, version, ids):
            live = api()["live"]
            return all(live.get(n, {}).get("version") == version and live[n]["mode"] == mode for n in ids)

        wait(lambda: confirmed("mtls", 0, names), "missing initial mTLS proof")
        open_page()
        # Reopening the same hash may keep the existing document. Allow
        # a full background refresh after the test created both Nodes.
        expect(loc('[data-record-action="bulk-links"]')).to_be_enabled(timeout=25000)
        fit("desktop")
        open_action("bulk-links")
        for name in names:
            loc(f'#sheet input[name=target][value="{name}"]').check()
        loc("#sheet button", has_text=f"TCP · {port+1}").click()
        expect(loc("#sheet [name=address]")).to_have_value("tcp://" + stream)
        fit("bulk")
        save()
        wait(lambda: confirmed("tcp", 1, names), "bulk TCP change missing")
        assert api()["listeners"]["tcp"]["connections"] >= 2
        assert api()["listeners"]["tcp"]["rx"] and api()["listeners"]["tcp"]["tx"]
        # Stale version on one selected node must not commit any other change.
        api("security/channels", {"nodes":{"front":1, "standby":0}, "address":"",
                                  "password":password, "confirm":True}, 409)
        assert all(api()["desired"][n]["version"] == 1 for n in names)
        print("PASS", engine, "bulk switch, live transport and counters, stale batch rollback", flush=True)

        page.set_viewport_size({"width": 360, "height": 820})
        open_page()
        fit("mobile")
        open_action("link-front")
        loc("#sheet button", has_text="恢复原管理路径").click()
        expect(loc("#sheet [name=address]")).to_have_value("")
        fit("single")
        save()
        wait(lambda: confirmed("mtls", 2, ["front"]), "single-node restore missing")
        assert confirmed("tcp", 1, ["standby"])
        open_action("link-standby")
        loc("#sheet button", has_text="恢复原管理路径").click()
        save()
        wait(lambda: confirmed("mtls", 2, names), "second node restore missing")
        assert all(api("onboarding/" + name)["node_key"] == keys[name] for name in names)

        open_action("listeners")
        loc("#sheet [name=tcpEnabled]").uncheck()
        loc("#sheet details > summary").first.click()
        loc("#sheet [name=httpEnabled]").uncheck()
        extra = loc('#sheet .check input[type=checkbox][required]')
        expect(extra).to_have_count(1)
        extra.check()
        fit("turn-off")
        save()
        final = api()["listeners"]
        assert not final["tcp"]["active"] and not final["http"]["active"]
        assert not reachable(port+1) and not reachable(port+2) and confirmed("mtls", 2, names)
        assert not errors, errors
        print("PASS", engine, "single-node restore, stable identities, interrupt approval and shutdown", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--browser", choices=["webkit", "chromium", "both"], default="both")
    parser.add_argument("--screenshots", type=Path)
    args = parser.parse_args()
    args.binary = args.binary.resolve()
    with sync_playwright() as pw:
        for engine in (["chromium", "webkit"] if args.browser == "both" else [args.browser]):
            exercise(args, engine, pw)
