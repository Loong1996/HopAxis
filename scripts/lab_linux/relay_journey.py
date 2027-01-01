#!/usr/bin/env python3
"""Check IX registration, mTLS, relay failover and live data streams on two real Debian VMs."""
import argparse
from contextlib import ExitStack, contextmanager
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import shutil
import socket
import subprocess as sp
import sys
import tempfile

sys.dont_write_bytecode = True
import journey as j
import lab
from ssh_hosts import ssh_hosts

FRONT = j.ID
IX = "isolated-ix"
INBOUND = 19181
REVERSE = 19183
UNIT = "hopaxis-node.service"
BUNDLE = "/var/tmp/approved-release"
FILES = ("SHA256SUMS", "join-node.sh", "install.sh", "hopaxis-node.service", "hopaxis-linux-arm64")


def now():
    return datetime.now(timezone.utc).isoformat()


def stage(target, release, digest):
    """Send only the explicitly selected, verified files through the restricted jump account."""
    manifest = (release / "SHA256SUMS").read_bytes()
    j.require(j.sha(manifest) == digest, "unexpected offline manifest")
    expected = {name.removeprefix("*").removeprefix("./"): checksum
                for checksum, name in (line.split() for line in manifest.decode().splitlines() if line.strip())}
    expected["SHA256SUMS"] = digest
    target.run(["mkdir", "-m", "0700", BUNDLE])
    transferred = []
    runtime = ("setup-bbr.sh", "hopaxis-tools-linux-arm64.tar.gz")
    for name in (*FILES, *(n for n in runtime if n in expected)):
        source = release / name
        j.require(not source.is_symlink() and source.is_file(), "nonregular deployment file")
        raw = source.read_bytes()
        j.require(j.sha(raw) == expected[name], "offline package checksum mismatch")
        dest = f"{BUNDLE}/{name}"
        target.put(raw, dest)
        j.require(target.run(["sha256sum", dest]).split()[0] == expected[name], "SSH transfer checksum mismatch")
        transferred.append({"name": name, "bytes": len(raw), "sha256": expected[name]})
    return transferred


def install(panel, target, command, tmp):
    term = j.Terminal(target.vm, command, "native", target=target)
    try:
        j.require(term.confirm(panel.pin) == term.token_prompt, "missing hidden credential prompt")
        term.hidden(panel.issue())
        j.require(term.read(term.prompt, term.token_prompt) == term.prompt, "controller rejected credentials")
        j.require(term.finish() == 0, "systemd installation failed")
        term.clean(command.encode())
        j.inspect_logs(target.vm, term, False, tmp)
        (panel.evidence / "command.txt").write_bytes(command.encode())
        key, heartbeat = panel.online(False)
        j.local_status(target.vm, False, False)
        return key, heartbeat
    except Exception:
        print("  Installer status", term.safe_tail(), flush=True)
        raise
    finally:
        term.close()


def front_permissions(host, panel):
    """Independently check the service file, the running process, and the authenticated report."""
    output = host.run(r"""set -eu
pid=$(systemctl show hopaxis-node.service -p MainPID --value)
test "$pid" -gt 1
test "$(stat -c %a /etc/hopaxis/node.env)" = 600
grep -Fxq 'HOPAXIS_ALLOW_MANAGEMENT_RELAYS=1' /etc/hopaxis/node.env
if test -f /etc/hopaxis/.node-install/features; then
    grep -Fxq 'HOPAXIS_ALLOW_MANAGEMENT_RELAYS=1' /etc/hopaxis/.node-install/features
    grep -Fxq 'HOPAXIS_ALLOW_KERNELS=0' /etc/hopaxis/.node-install/features
else
    grep -Fxq 'allow-management-relays=1' /etc/hopaxis/.node-install/request
fi
tr '\000' '\n' <"/proc/$pid/environ" | grep -Fxq 'HOPAXIS_ALLOW_MANAGEMENT_RELAYS=1'
if tr '\000' '\n' <"/proc/$pid/environ" | grep -Eq '^HOPAXIS_(KERNEL_ACTIONS=.+|ALLOW_KERNELS=1)$'; then exit 1; fi
printf '%s\n' "$pid"
sha256sum /etc/hopaxis/node.env | cut -d' ' -f1""").splitlines()
    state = panel.api("onboarding/" + FRONT)
    j.require(state["online"] and "management-relay-front-v1" in state["drivers"], "front capability missing")
    kernels = j.wait(lambda: next((row for row in panel.api("kernels")["nodes"]
                                   if row["id"] == FRONT and row["supported"]), None),
                     "front kernel inventory missing", 45)
    j.require(not kernels["allowed"], "relay permission accidentally granted kernel actions")
    return output[0], output[1], state["node_key"]


def scope_permissions(page, install=False):
    modern = page.locator("#join-grants").count() == 1
    page.locator(("#join-grants" if modern else "#join-advanced") + " > summary").click()
    for name in ("joinKernelInstall", "joinKernelUpgrade", "joinKernelRemove", "joinRelayFront"):
        field = page.locator(f"[name={name}]")
        j.expect(field).to_be_enabled()
        if modern:
            j.expect(field).to_be_checked()
        else:
            j.expect(field).not_to_be_checked()
        field.set_checked(name == "joinRelayFront" or install and name == "joinKernelInstall")
    return modern


def verify_front_command(command, modern):
    if modern:
        j.require("HOPAXIS_ALLOW_KERNELS=0 " in command and "HOPAXIS_ALLOW_MANAGEMENT_RELAYS=0" not in command,
                  "front clipboard command lost the local opt-out or disabled the relay")
    else:
        j.require("--allow-management-relays" in command, "front clipboard grant missing")
    j.require("--kernel-actions" not in command, "relay permission unexpectedly allowed kernel actions")


def install_front(test, tmp, release, download):
    panel, front = test.panel, test.hosts.front
    field = panel.page.locator("[name=joinRelayFront]")
    offered = field.count() == 1
    if offered:
        modern = scope_permissions(panel.page)
        panel.shot("relay-permission")
    command = panel.copy("front", download, "")
    if offered:
        verify_front_command(command, modern)
    key, test.report["front"] = install(panel, front, command, tmp)
    if offered:
        old_pid, old_hash, old_key = front_permissions(front, panel)
        j.require(old_key == key, "front identity changed immediately after installation")
        test.mark("Relay permission applied by the initial clipboard command",
                  service_environment=True, running_process=True, no_kernel_actions=True)
        # Exercise the real, operator-confirmed upgrade path with independently
        # approved bytes. No edited service file or extra authorization flags.
        stage(front, release, panel.digest)
        before = panel.api("onboarding/" + FRONT)["last_seen"]
        front.run(["systemctl", "stop", UNIT], timeout=55)
        update = (f"HOPAXIS_VERSION=dev HOPAXIS_SUMS_SHA256={panel.digest} "
                  f"sh {BUNDLE}/join-node.sh upgrade --offline {BUNDLE}")
        term = j.Terminal(front.vm, update, "upgrade")
        try:
            approval = "upgrade " + UNIT
            j.require(term.read("请输入 " + approval, term.prompt) != term.prompt,
                      "missing upgrade approval prompt on the test front")
            term.send(approval)
            j.require(term.read(term.prompt, term.token_prompt) == term.prompt and term.finish() == 0,
                      "the maintenance command failed or requested re-enrollment")
        except BaseException:
            print("  Upgrade status", term.safe_tail(), flush=True)
            raise
        finally:
            term.close()
        j.wait(lambda: panel.api("onboarding/" + FRONT)["last_seen"] > before,
               "front did not report after upgrade", 50)
        new_pid, new_hash, new_key = front_permissions(front, panel)
        j.require(old_pid != new_pid and old_key == new_key and old_hash == new_hash,
                  "upgrade did not preserve the front identity or local grant")
        test.mark("Front permission and identity preserved through the same-release upgrade path",
                  restarted=True, config_sha256=new_hash, version="dev")
    else:
        # Older test builds require separate authorization on the front.
        front.run(["mkdir", "-p", "/etc/systemd/system/hopaxis-node.service.d"])
        front.put(b"[Service]\nEnvironment=HOPAXIS_ALLOW_MANAGEMENT_RELAYS=1\n",
                  "/etc/systemd/system/hopaxis-node.service.d/90-test-relay.conf", 0o644)
        front.run("systemctl daemon-reload && systemctl restart " + UNIT, timeout=60)
        test.mark("Older build required explicit local relay authorization")
    j.wait(lambda: any(n["id"] == FRONT and n["enabled"] and n["online"] for n in test.view()["fronts"]),
           "front did not acknowledge relay permission", 45)


def copy_offline(panel, endpoint):
    page = panel.page
    page.goto(panel.origin + "/admin#resources", wait_until="networkidle")
    page.reload(wait_until="networkidle")
    page.locator(f'[data-do="enroll"][data-id="{IX}"]:visible').first.click()
    page.locator("[name=source]").select_option("offline")
    manager = page.locator("[name=manager]")
    # Older dev builds required manually selecting a trusted management
    # endpoint. A route-bound wizard must get that endpoint from the policy.
    if page.locator("#join-relays").count():
        j.expect(manager).not_to_be_editable()
        j.expect(page.locator("[name=joinRelay]")).to_have_value("auto")
        j.expect(page.locator("[name=viaProxy]")).to_be_disabled()
        j.expect(page.locator("[name=localTunnel]")).not_to_be_checked()
    else:
        manager.fill(endpoint)
        if endpoint.startswith("https://127.0.0.1:"):
            page.locator("[name=localTunnel]").check()
    j.expect(manager).to_have_value(endpoint)
    page.locator("[name=joinOffline]").fill(BUNDLE)
    button = page.locator('[data-do="copy"][data-id="join-recipe"]')
    j.expect(button).to_be_enabled()
    button.scroll_into_view_if_needed()
    panel.shot("offline-wizard")
    shown = page.locator("#join-recipe").input_value()
    button.click()
    j.wait(lambda: page.evaluate("navigator.clipboard.readText()") == shown, "offline clipboard mismatch", 6)
    command = page.evaluate("navigator.clipboard.readText()")
    j.require(command == shown and all(s in command for s in (panel.pin, panel.digest, BUNDLE, endpoint, "--offline")),
              "the IX recipe omitted a trusted offline parameter")
    j.require(not re.search(r"HOPAXIS_INSTALL_TRACE='[0-9a-f]{32}'", command),
              "the offline IX recipe must not report stage hints directly")
    return command


class Stream:
    def __init__(self, port):
        self.port = port
        self.conn = socket.create_connection((j.HOST, port), timeout=6)

    def close(self):
        self.conn.close()

    def exchange(self):
        payload = os.urandom(65536)
        self.conn.sendall(payload)
        received = bytearray()
        while len(received) < len(payload):
            block = self.conn.recv(len(payload) - len(received))
            if not block:
                break
            received.extend(block)
        j.require(received == payload, "the in-flight TCP stream did not survive the management change")
        return len(payload)


def start_echo(ix):
    ix.run(["systemd-run", "--unit=lab-loopback-echo", "--collect", "--service-type=exec",
            "--property=User=lab", "/usr/bin/socat",
            f"TCP4-LISTEN:{j.ECHO},bind=127.0.0.1,reuseaddr,fork", "EXEC:/bin/cat"])
    j.wait(lambda: ix.run(f"ss -H -lnt 'sport = :{j.ECHO}'"), "IX loopback target did not start", 8)


def route_for(mode, jump):
    route = {"mode": mode, "node": IX, "front": FRONT}
    if mode == "listen":
        route.update(listen=f"{j.HOST}:{INBOUND}", source=j.HOST, endpoint=f"https://{lab.IP}:{INBOUND}")
    else:
        route.update(listen=f"{j.HOST}:{REVERSE}", ssh_address=f"{jump.host}:{jump.port}",
                     host_fingerprint=jump.fingerprint)
    return route


class Relay:
    def __init__(self, panel, hosts, report, published):
        self.panel = panel
        self.hosts = hosts
        self.report = report
        self.published = published
        self.api = panel.api
        self.key = ""
        self.primary = None
        self.backup = None

    def mark(self, label, **values):
        print("  " + label, flush=True)
        self.report["events"].append({"at": now(), "step": label, **values})

    def view(self):
        return self.api("management-relays")

    def apply(self, action, **settings):
        payload = dict(review=self.view()["review"], action=action, **settings)
        preview = self.api("management-relays/preview", payload)
        return self.api("management-relays/apply", {"approval": preview["approval"]})

    def route(self, mode):
        return next((r for r in self.view()["routes"] if r["mode"] == mode and r["node"] == IX), None)

    def path(self):
        return next((p for p in self.view()["paths"] if p["node"] == IX), {})

    def ready(self, mode):
        def probe():
            r = self.route(mode)
            return r if r and r.get("ready") else None
        try:
            return j.wait(probe, f"{mode} management relay did not become ready", timeout=90, interval=1)
        except TimeoutError:
            print("  Status", (self.route(mode) or {}).get("error", "not configured"), flush=True)
            raise

    def status(self):
        return self.api("onboarding/" + IX)

    def active(self, route, since=None):
        allowed = [route] if route else [self.primary, self.backup]
        identifiers = {r["id"] for r in allowed if r}

        def current():
            path = self.path()
            record = self.status()
            if path.get("active") not in identifiers or not record.get("online"):
                return False
            if since and record["last_seen"] <= since:
                return False
            return record
        try:
            record = j.wait(current, "expected active route and authenticated heartbeat", 100, interval=1)
        except TimeoutError:
            path = self.path()
            print("  Relay report", path.get("error"), "expected active", path.get("active") in identifiers,
                  "IX phase", self.status()["phase"], flush=True)
            raise
        j.require(record["node_key"] == self.key, "IX identity changed while switching management paths")
        return record["last_seen"]

    def end_to_end(self, endpoint):
        location = endpoint.removeprefix("https://")
        addr = location.rsplit(":", 1)[0]
        command = f"""set -eu
curl -q -fsS --connect-timeout 3 --max-time 5 {endpoint}/healthz >/dev/null
openssl s_client -verify_return_error -verify_ip {addr} -connect {location} </dev/null 2>/dev/null |
    openssl x509 -noout -pubkey | openssl pkey -pubin -outform DER | sha256sum"""
        return self.hosts.ix.run(command).split()[0] == self.panel.pin

    def create(self, mode):
        self.apply("create", route=route_for(mode, self.hosts.ix_via_front))
        if mode == "reverse_ssh":
            def with_key():
                current = self.route(mode)
                return current if current and current.get("authorized_key") else None
            route = j.wait(with_key,
                           "no dedicated reverse SSH public key", timeout=50, interval=1)
            auth = self.api("management-relays/" + route["id"] + "/authorization")
            prepare = auth["prepare"]
            j.require(prepare.startswith("# HopAxis restricted relay enrollment v1\n"), "unexpected authorization type")
            account = route["ssh_user"]
            j.require(re.fullmatch(r"ha_r_[a-z2-7]{20}", account) and account in prepare
                      and "PRIVATE KEY" not in prepare, "unrecognized dedicated reverse SSH credentials")
            self.hosts.ix_via_front.run(["sh", "-se"], input=(prepare + "\n").encode())
            effective = self.hosts.ix.run(["sshd", "-T", "-C",
                                            f"user={account},host=localhost,addr=127.0.0.1"]).splitlines()
            restrictions = {"allowtcpforwarding remote", "permittty no", "permitopen none",
                            "maxsessions 0", "allowagentforwarding no", "allowstreamlocalforwarding no",
                            "authenticationmethods publickey", "forcecommand /bin/false", "gatewayports no",
                            f"permitlisten {j.HOST}:{REVERSE}"}
            j.require(restrictions.issubset(effective),
                      "the reverse SSH account is not constrained to the approved listener")
            self.mark("Limited reverse SSH account provisioned", address=f"{j.HOST}:{REVERSE}")
        route = self.ready(mode)
        j.require(self.end_to_end(route["endpoint"]), "controller SPKI failed end-to-end verification")
        self.mark(mode + " relay ready", endpoint=route["endpoint"], controller_pin_matches=True)
        return route

    def check_direct_blocked(self):
        for endpoint in (self.panel.manager, f"https://{lab.IP}:{self.report['controller_port']+1}"):
            self.hosts.ix.run(f"if curl -q -sS --max-time 2 {endpoint}/healthz >/dev/null 2>&1; then exit 1; fi")
        self.mark("IX has no direct controller or download path")

    def switch(self, primary, backup, stream):
        since = self.status()["last_seen"]
        self.apply("path", path=dict(node=IX, primary=primary["id"], backup=backup["id"]))
        seen = self.active(primary, since)
        self.mark("Selected primary route", mode=primary["mode"], heartbeat=seen, bytes=stream.exchange())

    def outage(self, stream):
        # The Node and data-plane listener on IX remain up for the entire outage.
        front = self.hosts.front
        front.run(["systemctl", "stop", UNIT], timeout=60)
        j.wait(lambda: self.status()["phase"] == "offline", "IX did not report offline", 70, interval=1)
        before = self.status()["last_seen"]
        self.hosts.ix.run(["systemctl", "is-active", "--quiet", UNIT])
        extra = Stream(self.published)
        try:
            self.mark("Management offline, data plane active", existing_bytes=stream.exchange(),
                      new_bytes=extra.exchange())
        finally:
            extra.close()
        front.run(["systemctl", "start", UNIT])
        self.ready(self.primary["mode"])
        # Either approved route can win the race to recover when the front
        # returns. The originally chosen primary is tested separately above.
        seen = self.active(None, before)
        recovered = self.path()["active"]
        path = self.primary if recovered == self.primary["id"] else self.backup
        self.mark("Front restarted and IX reconnected", mode=path["mode"],
                  heartbeat=seen, bytes=stream.exchange())
        if path != self.primary:
            self.switch(self.primary, self.backup, stream)

    def switch_and_recover(self, stream):
        self.backup = self.create("reverse_ssh")
        j.wait(lambda: self.path().get("backup") == self.backup["id"], "missing backup path")
        self.active(self.primary)
        since = self.status()["last_seen"]
        self.hosts.disable_ix_to_front()
        self.hosts.ix.run(f"if curl -q -fsS --max-time 2 {self.primary['endpoint']}/healthz >/dev/null 2>&1; then exit 1; fi")
        seen = self.active(self.backup, since)
        self.mark("Automatic failover to reverse SSH", heartbeat=seen, bytes=stream.exchange())
        self.hosts.enable_ix_to_front()
        j.require(self.end_to_end(self.primary["endpoint"]), "restored inbound relay is unavailable")
        self.switch(self.backup, self.primary, stream)
        self.switch(self.primary, self.backup, stream)

    def ssh_interruption(self, stream):
        # Withdraw exactly one forward on the fixture's private control socket.
        front, ix = self.hosts.front, self.hosts.ix
        args = [lab.SSH, "-F", front.ssh_config, "-S", "./tunnel.sock", "-O"]
        spec = ["-R", f"{lab.IP}:2222:127.0.0.1:{ix.port}", "vm"]
        sp.run([*args, "cancel", *spec], cwd=front.vm, capture_output=True, check=True)
        try:
            front.run(["systemctl", "restart", UNIT], timeout=60)
            j.wait(lambda: (self.route("reverse_ssh") or {}).get("error") == "ssh_connect",
                   "SSH outage not identified", 50, interval=1)
            j.wait(lambda: not self.status()["online"], "IX still reachable with SSH path removed", 65, interval=1)
            before = self.status()["last_seen"]
            self.mark("Blocked reverse SSH reconnect", bytes=stream.exchange())
        finally:
            sp.run([*args, "forward", *spec], cwd=front.vm, capture_output=True, check=True)
        self.ready("reverse_ssh")
        seen = self.active(self.primary, before)
        self.mark("SSH path restored automatically", heartbeat=seen, bytes=stream.exchange())

    def restart(self):
        self.hosts.disable_ix_to_front()
        j.guest_task("stop", self.hosts.ix.vm.name)
        last = self.status()["last_seen"]
        j.guest_task("start", self.hosts.ix.vm.name)
        self.hosts.enable_ix_to_front()
        j.local_status(self.hosts.ix.vm, False, False)
        seen = self.active(None, last)
        start_echo(self.hosts.ix)
        stream = Stream(self.published)
        try:
            self.mark("IX guest reboot preserved identity and forwarding", heartbeat=seen, bytes=stream.exchange())
        finally:
            stream.close()


@contextmanager
def verified_release(args):
    j.require(re.fullmatch("[0-9a-f]{64}", args.sha256)
              and j.sha((args.packages / "SHA256SUMS").read_bytes()) == args.sha256, "unapproved dev package")
    with tempfile.TemporaryDirectory(prefix="release-relay-", dir=lab.ROOT) as work:
        binary = Path(work) / "controller"
        if args.binary:
            shutil.copy2(args.binary, binary)
        else:
            sp.run(["go", "build", "-o", binary, "./cmd/hopaxis"], cwd=j.REPO, check=True)
        releases = Path(work) / "releases"
        sp.run([binary, "mirror", "prepare", "--from", args.packages.resolve(), "--to", releases,
                "--version", "dev", "--sha256", args.sha256], check=True)
        yield binary, releases


def exercise(args, binary, releases, mode, evidence, report):
    port = args.port
    origin = f"https://{j.HOST}:{port}"
    manager = f"https://{lab.IP}:{port}"
    download = f"https://{lab.IP}:{port+1}"
    with tempfile.TemporaryDirectory(prefix="test-relay-", dir=lab.ROOT) as work, ExitStack() as stack:
        tmp = Path(work)
        pin = j.certificates(tmp)
        hosts = stack.enter_context(ssh_hosts(allow=[port, port+1], ca=tmp / "ca.crt",
                                             ix_to_front=[INBOUND] if mode == "listen" else [],
                                             ix_publish=[(args.publish, j.ENTRY)]))
        report["initial"] = {"front": j.initial(hosts.front.vm, "native"), "ix": j.initial(hosts.ix.vm, "native")}
        password = stack.enter_context(j.controller(binary, tmp, port, releases, pin))
        stack.enter_context(j.mirror(tmp, port+1, port, report["downloads"]))
        page = stack.enter_context(j.chrome(tmp, pin, origin))
        panel = j.Panel(page, origin, manager, pin, args.sha256, evidence / "front")
        panel.evidence.mkdir(exist_ok=True)
        panel.catalog["nodes"][0].update(pool="33114", name="隔离前置")
        panel.catalog["nodes"].append(dict(id=IX, name="隔离 IX", bind=j.HOST, address=j.HOST, pool=str(j.ENTRY)))
        panel.login(password, download)
        test = Relay(panel, hosts, report, args.publish)
        test.check_direct_blocked()
        install_front(test, tmp, releases / "dev", download)
        test.primary = test.create(mode)
        report["via_jump"] = stage(hosts.ix_via_front, releases / "dev", args.sha256)
        test.mark("Approved offline package verified on IX through restricted ProxyJump")
        panel.node_id = IX
        panel.evidence = evidence / "ix"
        panel.evidence.mkdir(exist_ok=True)
        command = copy_offline(panel, test.primary["endpoint"])
        test.key, report["ix"] = install(panel, hosts.ix_via_front, command, tmp)
        test.active(test.primary)
        test.mark("IX registered via " + mode)
        panel.route()
        start_echo(hosts.ix)
        with ExitStack() as session:
            stream = Stream(args.publish)
            session.callback(stream.close)
            test.mark("IX forwarding online", bytes=stream.exchange())
            if mode == "listen":
                test.switch_and_recover(stream)
                test.outage(stream)
            else:
                test.ssh_interruption(stream)
        test.restart()


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--packages", type=Path, required=True)
    parser.add_argument("--sha256", required=True)
    parser.add_argument("--binary", type=Path)
    parser.add_argument("--port", type=int, default=19460)
    parser.add_argument("--publish", type=int, default=33119)
    parser.add_argument("--mode", choices=("listen", "reverse_ssh"), action="append")
    parser.add_argument("--out", type=Path, default=lab.ROOT / "evidence", help="root for isolated test evidence")
    args = parser.parse_args()
    j.require(1024 <= args.port <= 65534 and 1024 <= args.publish <= 65535, "invalid loopback ports")
    j.guest_task("prepare")
    os.environ["TMPDIR"] = str(lab.TOOL / "tmp")
    failed = []
    with verified_release(args) as (binary, releases):
        for mode in args.mode or ("listen", "reverse_ssh"):
            print("Testing " + mode, flush=True)
            evidence = args.out.resolve() / ("relay-" + mode)
            evidence.mkdir(parents=True, exist_ok=True)
            report = dict(case="relay-" + mode, started=now(), passed=False, controller_port=args.port,
                          manifest=args.sha256, events=[], downloads=[])
            try:
                exercise(args, binary, releases, mode, evidence, report)
                j.check_downloads(report, releases)
                report["passed"] = True
            except Exception as e:
                location = e.__traceback__
                while location.tb_next and location.tb_next.tb_frame.f_code.co_filename == __file__:
                    location = location.tb_next
                detail = str(e) if isinstance(e, (AssertionError, TimeoutError)) else type(e).__name__
                print(f"[{mode}] FAIL at relay_journey.py:{location.tb_lineno} {detail[:180]}", flush=True)
                failed.append(mode)
            finally:
                report["finished"] = now()
                (evidence / "result.json").write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n")
    if failed:
        raise SystemExit("Failed relay modes: " + ", ".join(failed))


if __name__ == "__main__":
    main()
