#!/usr/bin/env python3
"""Drive grouped native and GOST paths from the packaged panel through five loopback Nodes."""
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

from test_ui import Echo, launch, menu_item, running, spare_port

V4, V6 = "127.0.0.1", "::1"
ENTRIES = {"a": V4, "b": V6}


def node_pools():
    # Probe all pools together. The entry pools have exactly two common ports.
    for _ in range(100):
        p = secrets.randbelow(26000) + 12000
        with contextlib.ExitStack() as sockets:
            try:
                for family, host, ports in [(socket.AF_INET, V4, range(p-1, p+12)),
                                            (socket.AF_INET6, V6, range(p, p+3))]:
                    for port in ports:
                        sock = sockets.enter_context(socket.socket(family))
                        sock.bind((host, port))
            except OSError:
                continue
        pools = {"a": p-1, "b": p, "m": p+3, "x": p+6, "y": p+9}
        return p, [dict(id=k, name="节点"+k, address=ENTRIES.get(k, V4), bind=ENTRIES.get(k, V4),
                        egress_ip=V4, pool=f"{start}-{start+2}") for k, start in pools.items()]
    raise RuntimeError("Need IPv4 and IPv6 loopback with spare TCP ports")


def closed(host, port):
    try:
        with socket.create_connection((host, port), timeout=2):
            raise AssertionError(f"unexpected listener on {host} port {port}")
    except ConnectionRefusedError:
        pass


def echo(host, port):
    with socket.create_connection((host, port), timeout=4) as sock:
        payload = secrets.token_bytes(4096)
        sock.sendall(payload)
        with sock.makefile("rb") as stream:
            assert stream.read(len(payload)) == payload, (host, port)


def exercise(binary, browser, engine):
    with contextlib.ExitStack() as stack:
        root = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-group-paths-")))
        target = stack.enter_context(socketserver.ThreadingTCPServer((V4, 0), Echo))
        threading.Thread(target=target.serve_forever, daemon=True).start()
        stack.callback(target.shutdown)
        endpoint = f"{V4}:{target.server_address[1]}"
        port = spare_port(socket.AF_INET)
        origin = f"https://{V4}:{port}"
        api = origin + "/api/v2/"
        password = secrets.token_urlsafe(24)
        ctl = stack.enter_context(running(binary, [
            "controller", "--listen", f"{V4}:{port}", "--data", root/"controller",
        ], HOPAXIS_ADMIN_PASSWORD=password))
        page = browser.new_page(ignore_https_errors=True, locale="zh-CN", reduced_motion="reduce",
                                service_workers="block", viewport={"width": 1440, "height": 900})
        stack.callback(page.close)
        page.set_default_timeout(8000)
        errors = []
        page.on("pageerror", lambda err: errors.append(str(err)))

        def local_only(route):
            if route.request.url.startswith(origin + "/"):
                return route.continue_()
            errors.append("non-local request blocked")
            route.abort()

        page.route("**/*", local_only)

        def request(path="state", body=None):
            result = page.request.fetch(api + path, method="GET" if body is None else "POST",
                                        data=body, max_redirects=0)
            assert result.ok, (path, result.status, result.text())
            return result.json()

        for _ in range(150):
            assert ctl.poll() is None, "controller exited"
            try:
                with socket.create_connection((V4, port), timeout=.2):
                    break
            except OSError:
                time.sleep(.05)
        else:
            raise AssertionError("controller did not start")

        # Bootstrap just the local identities. Every subsequent mutation comes from the UI.
        request("login", {"password": password})
        p, nodes = node_pools()
        seed = request("plans", {"revision": 0, "catalog": {"nodes": nodes}})
        setup = request("plans/"+seed["id"]+"/apply", {})
        assert setup["job"]["status"] == "succeeded"
        children = {}
        for n in nodes:
            key = n["id"]
            join = request(f"nodes/{key}/enroll", {})
            token = root/(key+".token")
            token.write_text(join["token"])
            token.chmod(0o600)
            children[key] = stack.enter_context(running(binary, [
                "node", "--data", root/key, "--id", key, "--controller", origin,
                "--fingerprint", join["fingerprint"], "--token-file", token,
            ]))
        for _ in range(150):
            assert all(proc.poll() is None for proc in children.values()), "Node exited"
            baseline = request()
            if {n["id"] for n in baseline["nodes"] if n["online"]} == set(children):
                break
            time.sleep(.1)
        else:
            raise AssertionError("not all Nodes joined")

        loc = page.locator
        submit = loc("#sheet [type=submit]")

        def action(name, key=None):
            if name in {"page", "activity"}:
                menu_item(page, key).click()
                expect(loc("body.busy")).to_have_count(0)
                return
            selector = f'[data-do="{name}"]'
            if key is not None:
                selector += f'[data-id="{key}"]'
            loc(selector + ":visible").first.click()
            expect(loc("body.busy")).to_have_count(0)

        def field(name):
            return loc(f'#sheet [name="{name}"]:visible')

        def preview():
            with page.expect_response(api+"plans") as response:
                submit.click()
            assert response.value.ok, response.value.text()
            expect(loc("#sheet-title")).to_have_text("变更预览")
            return response.value.json()

        used_sockets = set()

        def apply(draft):
            for listener in draft["plan"]["listeners"] or []:
                assert listener["bind"] in (V4, V6)
                used_sockets.add((listener["bind"], listener["port"]))
            with page.expect_response(api+"plans/"+draft["id"]+"/apply") as response:
                submit.click()
            assert response.value.ok, response.value.text()
            job = response.value.json()["job"]
            expect(loc("#sheet[open],body.busy")).to_have_count(0)
            result = loc(".job-result").filter(has=loc(f'[data-id="{job["id"]}"]'))
            expect(result).to_have_attribute("data-state", "succeeded", timeout=30000)
            state = request()
            done = next(j for j in state["jobs"] if j["id"] == job["id"])
            assert done["status"] == "succeeded" and done["revision"] == state["revision"], done
            assert (done["nodes"] or []) == (draft["plan"]["order"] or []), done
            assert done["completed"] == len(done["nodes"] or []), done
            assert state["plan"]["routes"] == draft["plan"]["routes"]
            return state

        def unchanged(before):
            current = request()
            for key in ("revision", "catalog", "plan", "jobs"):
                assert current[key] == before[key], key

        page.goto(origin+"/admin#groups")
        groups = {}
        for kind, title, members in [("entry_groups", "双栈入口", "ab"), ("exit_groups", "主备出口", "xy")]:
            action("group-kind", kind)
            action("group-new")
            field("name").fill(title)
            for member in members:
                field("group_node").select_option(member)
            group, = apply(preview())["catalog"][kind]
            assert group["nodes"] == list(members)
            groups[kind] = group["id"]

        group_revision = request()["revision"]
        # Native exits use the same group and do not require an extra TLS carrier.
        action("group-kind", "entry_groups")
        action("group-reuse")
        field("name").fill("内置 IX")
        field("driver").select_option("native")
        field("protocol").select_option("both")
        field("allow").fill(f"{V4}, {V6}")
        field("group_default").select_option("path")
        loc("#sheet summary:has-text('多出口与反向隧道')").click()
        field("policy_strategy").select_option("failover")
        field("exit_group").select_option(groups["exit_groups"])
        field("native_probe").fill("30")
        field("native_probe").press("Tab")
        field("native_failures").fill("4")
        field("native_successes").fill("3")
        field("native_retry").fill("17")
        field("native_timeout").fill("1200")
        field("native_failback").uncheck()
        tpl, = apply(preview())["catalog"]["templates"]
        assert tpl["policy"] == {"strategy":"failover", "exits":["x","y"], "retry_seconds":17, "probe_seconds":30, "probe_failures":4, "probe_successes":3,
                                 "dial_timeout_ms":1200, "no_failback":True}
        action("page", "routes")
        action("batch")
        field("text").fill(json.dumps([dict(name="Native", template_id=tpl["id"], target=endpoint, port=0)]))
        state = apply(preview())
        for route in state["plan"]["routes"]:
            echo(ENTRIES[route["entry"]], route["port"])
        action("page", "dispatch-quota")
        action("dispatch-edit", "x")
        field("enabled").check()
        field("warn_threshold").fill("80")
        field("threshold").fill("92")
        field("stop_threshold").fill("91")
        submit.click()
        expect(loc("#sheet-error")).to_contain_text("强制断开阈值")
        field("stop_threshold").fill("98")
        submit.click()
        expect(loc("#sheet")).to_contain_text("98%")
        with page.expect_response(lambda r: r.url == api+"dispatch-quota" and r.request.method=="POST") as save:
            submit.click()
        row = save.value.json()
        assert (row["warn_threshold"],row["threshold"],row["stop_threshold"]) == (80,92,98)
        expect(loc("#sheet[open],body.busy")).to_have_count(0)
        print(f"PASS {engine} Native IX, 2 entries, 2 exits, timeout, failback and three quota thresholds",flush=True)
        action("activity", "history")
        with page.expect_response(api+f"history/{group_revision}/preview") as rollback:
            action("rollback", group_revision)
        expect(loc("#sheet-title")).to_have_text("回退预览")
        assert not apply(rollback.value.json())["catalog"].get("templates")
        action("page","groups")
        action("group-kind","entry_groups")
        templates = {}
        for name, hops in [("固定多跳", "mx"), ("主备线路", "m")]:
            action("group-reuse")
            field("name").fill(name)
            field("driver").select_option("gost")
            field("protocol").select_option("tcp")
            field("allow").fill(f"{V4}, {V6}")
            field("group_default").select_option("path")
            if name == "主备线路":
                loc("#sheet summary:has-text('多出口与反向隧道')").click()
                field("policy_strategy").select_option("failover")
                field("exit_group").select_option(groups["exit_groups"])
            for hop in hops:
                loc(".group-default [data-do=add-hop]").click()
                field("hop").last.select_option(hop)
            catalog = apply(preview())["catalog"]
            templates[name] = next(t["id"] for t in catalog["templates"] if t["name"] == name)

        action("page", "routes")
        action("batch")
        field("text").fill(json.dumps([dict(name=name, template_id=key, target=endpoint, port=0)
                                       for name, key in templates.items()], ensure_ascii=False))
        draft = preview()
        expect(loc(".batch-review>div")).to_have_count(2)
        assert set(draft["plan"]["order"]) == set(children)
        assert len(draft["plan"]["routes"]) == 4
        for host in ENTRIES.values():
            for number in (p, p+1):
                closed(host, number)
        state = apply(draft)
        leases = {r["service_id"]: r["port"] for r in state["plan"]["routes"]}
        assert len(leases) == 2 and set(leases.values()) == {p, p+1}, leases

        def verify(state, entries="ab", exits="xy"):
            c, plan = state["catalog"], state["plan"]
            assert c["entry_groups"][0]["nodes"] == list(entries)
            assert c["exit_groups"][0]["nodes"] == list(exits)
            assert {t["name"]: t["id"] for t in c["templates"]} == templates
            for t in c["templates"]:
                assert t["entry_group"] == groups["entry_groups"]
                if t["name"] == "固定多跳":
                    assert not t.get("policy") and not t.get("exit_group")
                    hops = ["m", "x"]
                else:
                    assert t["exit_group"] == groups["exit_groups"]
                    assert t["policy"] == {"strategy": "failover", "exits": list(exits)}
                    hops = ["m"]
                assert t["group_path"]["hops"] == hops
                assert [(path["entry"], path["hops"]) for path in t["paths"]] == [(i, hops) for i in entries]
            listeners = {item["id"]: item for item in plan["listeners"]}
            services = {s["id"]: s for s in c["services"]}
            assert set(services) == set(leases)
            assert {s["name"] for s in services.values()} == set(templates)
            expected = {(sid, entry) for sid in leases for entry in entries}
            for r in plan["routes"]:
                sid, entry = r["service_id"], r["entry"]
                expected.remove((sid, entry))
                service = services[sid]
                assert service["port"] == 0 and service["template_id"] == templates[service["name"]]
                assert r["port"] == leases[sid] and r["target"] == endpoint
                fixed = service["name"] == "固定多跳"
                chain = [listeners[key] for key in r["listener_ids"]]
                assert [item["node_id"] for item in chain] == [entry, "m", "x" if fixed else exits[0]]
                assert chain[0]["strategy"] == ("chain-fixed" if fixed else "chain-failover")
                assert [e["node_id"] for e in r.get("exits", [])] == ([] if fixed else list(exits))
                assert not r.get("relay_paths")
                echo(ENTRIES[entry], leases[sid])
            assert not expected
            for entry in ENTRIES.keys() - set(entries):
                for number in leases.values():
                    closed(ENTRIES[entry], number)

        verify(state)
        print(f"PASS {engine} 5 Nodes, 2 templates, 4 TCP routes, auto ports {p} and {p+1}", flush=True)
        action("page", "groups")
        action("group-delete")
        expect(loc("#sheet-title")).to_contain_text("请先解除模板引用")
        expect(submit).to_have_count(0)
        action("close")
        unchanged(state)
        action("group-edit")
        action("group-drop", "1")
        verify(apply(preview()), "a")
        action("group-edit")
        field("group_node").select_option("b")
        expect(field("member_mode")).to_have_count(2)
        verify(apply(preview()))
        action("group-kind", "exit_groups")
        action("group-edit")
        action("group-down")
        state = apply(preview())
        verify(state, exits="yx")
        print(f"PASS {engine} remove/rejoin, lease retention, reordered exits, fixed path unchanged", flush=True)

        # A static request must not steal a committed automatic lease.
        action("page", "routes")
        if loc('[data-do=route-view][data-id=map][aria-pressed=false]').count():
            action("route-view", "map")
        action("duplicate")
        field("port").fill(str(p))
        with page.expect_response(api+"plans") as conflict:
            submit.click()
        assert conflict.value.status == 422, conflict.value.status
        rejection = conflict.value.json()
        assert "占用" in rejection["error"] and not rejection.get("id")
        expect(loc("#sheet-error")).to_contain_text(str(p))
        expect(loc("#sheet-error")).to_contain_text("占用")
        action("close")
        unchanged(state)
        verify(state, exits="yx")

        # Roll back this disposable controller only, keeping every enrolled identity.
        action("activity", "history")
        revision = baseline["revision"]
        with page.expect_response(api+f"history/{revision}/preview") as rollback:
            action("rollback", revision)
        expect(loc("#sheet-title")).to_have_text("回退预览")
        restore = rollback.value.json()
        assert not restore["plan"]["routes"] and not restore["plan"]["listeners"]
        unchanged(state)
        verify(state, exits="yx")
        restored = apply(restore)
        assert restored["catalog"] == baseline["catalog"]
        assert not restored["plan"]["listeners"]
        assert {n["id"] for n in restored["nodes"] if n["online"] and n["enrolled"]} == set(children)
        for host, number in used_sockets:
            closed(host, number)
        assert not errors, errors
        print(f"PASS {engine} conflict 422, rollback to node-only catalog, all listeners closed", flush=True)

        # Add two raw provider ports in one edit. Each bare TCP server
        # forwards to the original fixture without any HopAxis registration.
        class Forward(socketserver.BaseRequestHandler):
            def handle(self):
                with socket.create_connection(target.server_address, timeout=3) as peer:
                    while data := self.request.recv(4096):
                        peer.sendall(data)
                        self.request.sendall(peer.recv(len(data), socket.MSG_WAITALL))

        raw = []
        for _ in range(2):
            relay = stack.enter_context(socketserver.ThreadingTCPServer((V4, 0), Forward))
            threading.Thread(target=relay.serve_forever, daemon=True).start()
            stack.callback(relay.shutdown)
            raw.append(f"{V4}:{relay.server_address[1]}")
        action("page", "resources")
        action("page", "mappings")
        action("new-mappings")
        field("name").fill("供应商端口")
        field("protocol").select_option("tcp")
        field("vendor_pool").fill("east-ix")
        field("endpoint").fill(raw[0])
        field("target").fill(endpoint)
        loc("#sheet summary:has-text('批量登记池内端口')").click()
        field("vendor_extra").fill(raw[1])
        field("confirmed").check()
        state = apply(preview())
        assert {m["endpoint"] for m in state["catalog"]["mappings"] if m["pool"] == "east-ix"} == set(raw)
        action("page", "groups")
        action("group-kind", "exit_groups")
        action("group-new")
        field("name").fill("混合 IX 出口")
        for member in ("@east-ix", "x"):
            field("group_node").select_option(member)
        group, = apply(preview())["catalog"]["exit_groups"]
        assert group["nodes"] == ["@east-ix", "x"]
        action("group-kind", "entry_groups")
        action("group-new")
        field("name").fill("固定前置")
        field("group_node").select_option("a")
        apply(preview())
        action("group-reuse")
        field("name").fill("混合出口直连")
        field("driver").select_option("native")
        field("protocol").select_option("tcp")
        field("allow").fill(V4)
        field("group_default").select_option("path")
        loc("#sheet summary:has-text('多出口与反向隧道')").click()
        field("policy_strategy").select_option("failover")
        field("exit_group").select_option(group["id"])
        tpl, = apply(preview())["catalog"]["templates"]
        action("page", "routes")
        action("batch")
        field("text").fill(json.dumps([dict(name="Bridge"+str(i), template_id=tpl["id"],
                                            target=endpoint, port=0) for i in range(2)]))
        state = apply(preview())
        routes = state["plan"]["routes"]
        assert {r["exits"][0]["endpoint"] for r in routes} == set(raw)
        for r in routes:
            echo(V4, r["port"])
        action("page", "dispatch-quota")
        action("dispatch-edit", "@east-ix")
        expect(loc("#sheet")).to_contain_text("应用字节估算")
        expect(field("interface")).to_have_count(0)
        action("close")
        assert not errors, errors
        print(f"PASS {engine} bulk provider ports, mixed group, separate allocations, TCP echo, quota scope", flush=True)



if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("This test needs assertions. Disable Python optimization.")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="chromium")
    args = parser.parse_args()
    with sync_playwright() as pw:
        for engine in (["chromium", "webkit"] if args.browser == "both" else [args.browser]):
            with launch(pw, engine) as browser:
                exercise(args.binary.resolve(strict=True), browser, engine)
