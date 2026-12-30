#!/usr/bin/env python3
"""Exercise automatic failover between two independent front VMs and one IX VM."""
import argparse
from contextlib import ExitStack
import json
import os
from pathlib import Path
import secrets
import sys
import tempfile
import threading
import time

sys.dont_write_bytecode = True
import journey as j
import lab
import relay_journey as relay
from ssh_journey import login
from ssh_hosts import _guest, ssh_hosts

A, B, IX = "front-a", "front-b", relay.IX
NAMES = {A: "前置 A", B: "前置 B", IX: "独立 IX"}


class TwoFronts(relay.Relay):
    def apply(self, action, **settings):
        if action == "create":
            route = settings["route"]
            route["front"] = A if route["mode"] == "listen" else B
        return super().apply(action, **settings)

    def record(self, name):
        return self.api("onboarding/" + name)

    def capture(self, title, active_front):
        page = self.panel.page
        if page.locator("#sheet[open]").count():
            page.locator("#sheet [data-do=close]").first.click()
            page.locator("#sheet").wait_for(state="hidden")
        page.goto(self.panel.origin + "/#management-relays")
        page.reload(wait_until="networkidle")
        legs = page.locator("#management-relays article.relay-leg")
        j.expect(legs).to_have_count(2)
        current = legs.filter(has_text="IX 当前使用")
        j.expect(current).to_have_count(1)
        j.expect(current).to_contain_text(NAMES[active_front])
        self.panel.shot(title)


class ContinuousEcho:
    """One socket for the whole test. No reconnection or dropped samples."""
    def __init__(self, port):
        self.stream = relay.Stream(port)
        self.stop = threading.Event()
        self.error = False
        self.count = 0
        self.worker = threading.Thread(target=self._run, daemon=True)
        self.worker.start()

    def _run(self):
        while not self.stop.is_set():
            try:
                self.stream.exchange()
                self.count += 1
            except Exception:
                self.error = True
                return
            self.stop.wait(.5)

    def check(self):
        old = self.count

        def received():
            j.require(not self.error, "pre-existing business TCP connection failed")
            return self.count > old
        j.wait(received, "business stream stopped making progress", 9, interval=.1)
        return self.count

    def close(self):
        self.stop.set()
        self.worker.join(timeout=8)
        self.stream.close()
        j.require(not self.worker.is_alive() and not self.error, "original business connection was interrupted")


def setup(test, password, source):
    panel = test.panel
    page = panel.page
    login(panel, password)
    cfg = panel.api("node-packages")
    j.require(any(v["digest"] == panel.digest and v["kind"] == "local" for v in cfg["releases"]),
              "missing approved release in controller catalog")
    settings = dict(cfg["settings"], public_url=source, version="dev", digest=panel.digest,
                    allow_official=False, mirror_only=True)
    test.api("node-packages/settings", {"review": cfg["review"], "settings": settings})
    panel.catalog = {"nodes": [dict(id=name, name=NAMES[name], address="127.0.0." + str(index + 1),
                                     bind=j.HOST, pool=str(j.ENTRY if name == IX else 33114 + index))
                               for index, name in enumerate((A, B, IX))]}
    panel.apply()


def install_front(test, target, node, source, tmp, evidence):
    panel = test.panel
    page = panel.page
    if page.locator("#sheet[open]").count():
        page.locator("#sheet [data-do=close]").first.click()
        page.locator("#sheet").wait_for(state="hidden")
    page.reload(wait_until="networkidle")
    panel.node_id = node
    panel.evidence = evidence / node
    panel.evidence.mkdir(exist_ok=True)
    page.locator(f'[data-do=enroll][data-id="{node}"]:visible').first.click()
    page.locator("#join-advanced > summary").click()
    field = page.locator("[name=joinRelayFront]")
    j.expect(field).not_to_be_checked()
    field.check()
    cmd = panel.copy("front", source, "")
    j.require("--allow-management-relays" in cmd and "--kernel-actions" not in cmd,
              "wrong local management permissions")
    try:
        key, heartbeat = relay.install(panel, target, cmd, tmp)
    except Exception:
        # Distinguish failures of the official OS's own tools from failures
        # of a verified payload. No user files, logs or key material are read.
        try:
            diagnostics = target.run("cd /; md5sum --quiet -c /var/lib/dpkg/info/coreutils.md5sums 2>/dev/null | head -n 8")
            test.report["coreutils_mismatches"] = diagnostics.splitlines()
        except Exception:
            test.report["coreutils_check_unavailable"] = True
        raise
    j.require("management-relay-front-v1" in heartbeat["drivers"] and heartbeat["id"] == node,
              "missing authenticated front permission")
    target.run(f"""set -eu
grep -Fxq 'HOPAXIS_NODE_ID={node}' /etc/hopaxis/node.env
grep -Fxq 'HOPAXIS_ALLOW_MANAGEMENT_RELAYS=1' /etc/hopaxis/node.env
test -d /var/lib/hopaxis/node
systemctl is-enabled --quiet hopaxis-node.service
systemctl is-active --quiet hopaxis-node.service""")
    test.mark("Front registered", node=node, key_hash=j.sha(key.encode()), heartbeat=heartbeat["last_seen"])
    return key


def business_plan(panel):
    state = panel.api("state")
    document = [state["revision"], state["plan"]["listeners"], state["plan"]["routes"]]
    return j.sha(json.dumps(document, sort_keys=True).encode())


def exercise(test, start_standby, password, source, release, tmp, evidence):
    hosts, panel = test.hosts, test.panel
    test.report["initial"] = {name: j.initial(host.vm, "native")
                              for name, host in ((A, hosts.front), (IX, hosts.ix))}
    setup(test, password, source)
    test.check_direct_blocked()

    # Keep IX powered down until the two fronts have completed their
    # separate first installs. This also keeps startup I/O serialized.
    hosts.disable_ix_to_front()
    j.guest_task("stop", hosts.ix.vm.name)
    keys = {A: install_front(test, hosts.front, A, source, tmp, evidence)}
    second = start_standby()
    test.report["initial"][B] = j.initial(second.vm, "native")
    keys[B] = install_front(test, second, B, source, tmp, evidence)
    j.guest_task("start", hosts.ix.vm.name)
    hosts.enable_ix_to_front()
    j.initial(hosts.ix.vm, "native")
    j.require(hosts.ix_via_front.run(["hostname"]) == hosts.ix.run(["hostname"]),
              "the restarted IX is not reachable through the restricted jump")
    machines = (hosts.front, second, hosts.ix)
    fingerprints = {host.fingerprint for host in machines}
    system_ids = {host.run("cat /etc/machine-id") for host in machines}
    j.require(len(fingerprints) == len(system_ids) == 3, "expected three independent Linux systems")
    test.report["independent_systems"] = len(system_ids)
    test.check_direct_blocked()
    test.primary = test.create("listen")
    test.backup = test.create("reverse_ssh")
    primary, backup = test.primary, test.backup
    j.require(primary["front"] == A and backup["front"] == B, "paths did not use separate front nodes")
    j.require(test.path()["primary"] == primary["id"] and test.path()["backup"] == backup["id"],
              "controller did not bind both management paths")
    test.report["via_jump"] = relay.stage(hosts.ix_via_front, release, panel.digest)
    panel.node_id = IX
    panel.evidence = evidence / "ix"
    panel.evidence.mkdir(exist_ok=True)
    command = relay.copy_offline(panel, primary["endpoint"])
    test.key, test.report["ix"] = relay.install(panel, hosts.ix_via_front, command, tmp)
    keys[IX] = test.key
    j.require(len(set(keys.values())) == 3, "front and IX identities must be distinct")
    panel.evidence = evidence
    test.active(primary)
    test.capture("01-primary-a", A)
    panel.route()
    relay.start_echo(hosts.ix)
    original = business_plan(panel)
    ix_pid, _ = j.local_status(hosts.ix.vm, False, False)
    with ExitStack() as traffic:
        stream = ContinuousEcho(test.published)
        traffic.callback(stream.close)
        first = stream.check()
        b_count = test.route("reverse_ssh")["accepted"]
        initial_a = test.record(A)["last_seen"]
        started = time.monotonic()
        j.guest_task("stop", hosts.front.vm.name)
        a_config = json.loads((hosts.front.vm / "instance.json").read_text())
        j.require(not lab.running(hosts.front.vm, a_config), "front A VM still running")
        shutdown_seen = test.status()["last_seen"]
        test.mark("Powered off front A VM", stream_rounds=stream.check())
        # Only read status until the IX selects the backup on its own.
        seen = test.active(backup, shutdown_seen)
        switched = round(time.monotonic() - started, 2)
        j.wait(lambda: not test.record(A)["online"], "the controller never observed front A offline", 60, interval=1)
        j.wait(lambda: test.route("reverse_ssh")["accepted"] > b_count, "B did not accept any new TLS stream", 35)
        fresh = test.active(backup, seen)
        j.require(test.record(B)["online"] and test.record(B)["node_key"] == keys[B], "backup front changed")
        test.capture("02-backup-b", B)
        extra = relay.Stream(test.published)
        traffic.callback(extra.close)
        on_backup = stream.check()
        j.require(on_backup > first and business_plan(panel) == original, "business assignment changed on failover")
        test.mark("Automatic failover to B while A is powered off", active=B, heartbeat=fresh,
                  seconds_from_shutdown_request=switched, existing_rounds=on_backup, new_bytes=extra.exchange())
        j.guest_task("start", hosts.front.vm.name)

        def reconnected():
            record = test.record(A)
            return record if record["online"] and record["last_seen"] > initial_a else None

        restored = j.wait(reconnected, "front A did not rejoin", timeout=55)
        j.require(restored["node_key"] == keys[A], "reboot replaced front A's identity")
        j.local_status(hosts.front.vm, False, False)
        test.ready("listen")
        j.wait(lambda: test.end_to_end(primary["endpoint"]), "front A health check failed", timeout=18)
        # Reaffirm the approved order explicitly. A healthy backup need not
        # detach merely because the preferred route has recovered.
        previous = test.status()["last_seen"]
        test.apply("path", path={"node": IX, "primary": primary["id"], "backup": backup["id"]})
        restored_heartbeat = test.active(primary, previous)
        test.capture("03-restored-a", A)
        j.require(test.status()["node_key"] == keys[IX] and j.local_status(hosts.ix.vm, False, False)[0] == ix_pid,
                  "the IX process or registered key changed")
        j.require(business_plan(panel) == original, "management changes modified the business assignment")
        test.mark("Restored A and reconfirmed the original order", active=A, heartbeat=restored_heartbeat,
                  existing_rounds=stream.check(), connection_from_backup_bytes=extra.exchange())
    test.report["continuity"] = {"one_uninterrupted_tcp_socket": True, "rounds": stream.count,
                                 "bytes": stream.count * 65536, "new_socket_opened_on_backup": True,
                                 "same_ix_pid_and_identity": True, "unchanged_plan_sha256": original}


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--packages", type=Path, required=True)
    parser.add_argument("--sha256", required=True)
    parser.add_argument("--binary", type=Path)
    parser.add_argument("--port", type=int, default=19457)
    parser.add_argument("--publish", type=int, default=33118)
    args = parser.parse_args()
    j.require(1024 <= args.port <= 65534 and 1024 <= args.publish <= 65535 and
              args.publish not in (args.port, args.port+1), "invalid test ports")
    j.guest_task("prepare")
    os.environ["TMPDIR"] = str(lab.TOOL / "tmp")
    evidence = lab.ROOT / "evidence/relay-dual"
    evidence.mkdir(parents=True, exist_ok=True)
    result = dict(case="relay-dual", started=relay.now(), manifest=args.sha256, downloads=[], events=[],
                  controller_port=args.port, passed=False)
    try:
        with relay.verified_release(args) as (binary, releases), \
                tempfile.TemporaryDirectory(prefix="test-relay-dual-", dir=lab.ROOT) as directory, ExitStack() as stack:
            tmp = Path(directory)
            pin = j.certificates(tmp)
            allowed = [args.port, args.port + 1]
            hosts = stack.enter_context(ssh_hosts(allow=allowed, ca=tmp / "ca.crt",
                                                  ix_to_front=[relay.INBOUND], ix_publish=[(args.publish, j.ENTRY)]))
            # The independent B has its own disk, service and key. Its own
            # forwarding table grants exactly one front-to-IX SSH endpoint.
            def start_standby():
                return stack.enter_context(_guest("standby-" + secrets.token_hex(4),
                                                 [*allowed, (2222, hosts.ix.port)], [], tmp / "ca.crt", False, False))
            password = stack.enter_context(j.controller(binary, tmp, args.port, releases, pin))
            stack.enter_context(j.mirror(tmp, args.port+1, args.port, result["downloads"]))
            origin = f"https://{j.HOST}:{args.port}"
            page = stack.enter_context(j.chrome(tmp, pin, origin))
            panel = j.Panel(page, origin, f"https://{lab.IP}:{args.port}", pin, args.sha256, evidence)
            test = TwoFronts(panel, hosts, result, args.publish)
            exercise(test, start_standby, password, f"https://{lab.IP}:{args.port+1}", releases / "dev", tmp, evidence)
            j.check_downloads(result, releases)
        result["passed"] = True
    except Exception as error:
        trace = error.__traceback__
        while trace.tb_next and trace.tb_next.tb_frame.f_code.co_filename == __file__:
            trace = trace.tb_next
        detail = str(error) if isinstance(error, (AssertionError, TimeoutError)) else type(error).__name__
        raise SystemExit(f"Dual-front check failed at line {trace.tb_lineno}: {detail[:180]}") from None
    finally:
        result["finished"] = relay.now()
        (evidence / "result.json").write_text(json.dumps(result, indent=2, ensure_ascii=False) + "\n")


if __name__ == "__main__":
    main()
