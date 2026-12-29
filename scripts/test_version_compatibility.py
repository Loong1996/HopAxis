#!/usr/bin/env python3
"""Exercise v2.1.0 and the worktree with private SQLite data and loopback only."""
import argparse
import contextlib
import copy
import hashlib
import http.client
import json
import os
from pathlib import Path
import shutil
import socket
import socketserver
import sqlite3
import ssl
import subprocess
import tempfile
import threading
import time


ROOT = Path(__file__).resolve().parents[1]
HOST = "127.0.0.1"
TAG = "v2.1.0"
IDS = ("a", "b")


def build_pair(tmp):
    # Keep both git and go offline. A shallow checkout lacking the tag must
    # fail here rather than silently labelling another worktree build v2.1.0.
    env = dict(os.environ, GOPROXY="off", GOFLAGS="", GOWORK="off", GOMAXPROCS="2",
               CGO_ENABLED="0", GIT_NO_LAZY_FETCH="1", GOTELEMETRY="off")
    commit = subprocess.check_output(
        ["git", "rev-parse", "--verify", f"refs/tags/{TAG}^{{commit}}"],
        cwd=ROOT, env=env, text=True).strip()
    print(f"Building {TAG} ({commit}) and worktree", flush=True)
    src = tmp / "source"
    src.mkdir()
    archive = tmp / "source.tar"
    subprocess.run(["git", "archive", "--format=tar", "-o", archive, commit],
                   check=True, cwd=ROOT, env=env)
    subprocess.run(["tar", "-xf", archive], check=True, cwd=src, env=env)
    old, current = tmp / "previous", tmp / "current"
    for binary, source, version in [(old, src, TAG), (current, ROOT, "dev")]:
        subprocess.run(["go", "build", "-p", "2", "-trimpath", "-buildvcs=false", "-mod=readonly",
                        "-ldflags", f"-s -w -X main.version={version}", "-o", binary, "./cmd/hopaxis"],
                       cwd=source, env=env, check=True)
    return old, current


def spare_ports(count):
    with contextlib.ExitStack() as stack:
        ports = []
        while len(ports) < count:
            tcp = stack.enter_context(socket.socket())
            tcp.bind((HOST, 0))
            udp = stack.enter_context(socket.socket(type=socket.SOCK_DGRAM))
            try:
                udp.bind(tcp.getsockname())
            except OSError:
                continue
            ports.append(tcp.getsockname()[1])
        return ports


class Echo(socketserver.BaseRequestHandler):
    def handle(self):
        # Complementing bytes on the second target makes stale routes visible
        # even when both backends are up. Both return the exact payload length.
        if isinstance(self.request, tuple):
            data, sock = self.request
            sock.sendto(data.translate(self.server.table), self.client_address)
        else:
            while data := self.request.recv(8192):
                self.request.sendall(data.translate(self.server.table))


class Lab:
    def __init__(self, tmp, stack, old, current, profile):
        self.tmp = tmp
        self.profile = profile
        self.other = "light" if profile == "full" else "full"
        self.env = {"PATH": os.environ["PATH"], "HOME": str(tmp), "TMPDIR": str(tmp),
                    "GOMAXPROCS": "2", "NO_PROXY": "*", "no_proxy": "*"}
        self.old, self.current = old, current
        self.version = {b: self.run(b, "version").stdout.strip() for b in (old, current)}
        assert self.version[old] == TAG and self.version[current] not in ("", TAG)
        self.children = {}
        self.logs = {name: tmp / (name + ".log") for name in ("ctl", *IDS)}
        self.original = tmp / "original"
        self.password = self.original / "admin-password"
        self.secret = tmp / "passphrase"
        self.secret.write_text(os.urandom(24).hex())
        self.pin = self.cookie = self.ca = None
        self.key = self.revoked = None
        self.expected = {i: 0 for i in IDS}
        self.port, first, second, *pool = spare_ports(11)
        self.origin = f"https://{HOST}:{self.port}"
        self.targets = [f"{HOST}:{p}" for p in (first, second)]
        self.local, self.external = {}, {}
        self.catalog = {"nodes": []}
        for i, name in enumerate(IDS):
            local, free, excluded, external = sorted(pool[i*4:i*4+4])
            self.local[name], self.external[name] = local, external
            self.catalog["nodes"].append({
                "id": name, "address": HOST, "bind": HOST, "pool": f"{local},{free},{excluded}",
                "excluded": [excluded], "nat": [{"port": local, "external": external}]})
        for port, table in [(first, bytes(range(256))), (second, bytes(reversed(range(256))))]:
            for cls in [socketserver.ThreadingTCPServer, socketserver.UDPServer]:
                server = stack.enter_context(cls((HOST, port), Echo))
                server.table = table
                server.daemon_threads = True
                threading.Thread(target=server.serve_forever, args=(0.1,), daemon=True).start()
                stack.callback(server.shutdown)

    def run(self, *args, success=True):
        result = subprocess.run(args, cwd=self.tmp, env=self.env, capture_output=True,
                                text=True, timeout=50)
        assert result.returncode == (0 if success else 1), (args[1], result.returncode, result.stderr)
        return result

    def start(self, name, binary, *args):
        assert name not in self.children
        with self.logs[name].open("ab") as log:
            self.children[name] = subprocess.Popen([binary, *args], cwd=self.tmp, env=self.env,
                                                   stdout=log, stderr=log)

    def stop(self, name):
        child = self.children.pop(name)
        child.terminate()
        try:
            assert child.wait(timeout=16) == 0, f"{name} exited unexpectedly"
        except subprocess.TimeoutExpired:
            child.kill()
            child.wait()
            raise

    def wait(self, label, test, timeout=45):
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            for name, child in self.children.items():
                assert child.poll() is None, f"{name} exited while waiting for {label}"
            try:
                if value := test():
                    return value
            except (ConnectionRefusedError, ConnectionResetError, FileNotFoundError):
                pass
            time.sleep(0.2)
        errors = sum(p.read_text().count("HTTP 400") for p in self.logs.values() if p.exists())
        raise TimeoutError(f"{self.profile}: {label}, {errors} HTTP 400 responses")

    def api(self, path, body=None, *, expected=200, key=None, method=None):
        headers = {"Content-Type": "application/json"}
        if key is not None:
            headers["Authorization"] = "Bearer " + key
        elif self.cookie:
            headers["Cookie"] = self.cookie
        with contextlib.closing(http.client.HTTPSConnection(HOST, self.port, timeout=8,
                                                            context=self.tls)) as conn:
            endpoint = "/healthz" if path == "healthz" else "/api/v2/" + path
            conn.request(method or ("POST" if body is not None else "GET"), endpoint,
                         None if body is None else json.dumps(body).encode(), headers)
            response = conn.getresponse()
            payload = response.read()
            assert response.status == expected, (path, response.status, expected)
            if path == "login":
                self.cookie = response.getheader("Set-Cookie").split(";", 1)[0]
            return json.loads(payload)

    def controller(self, binary, directory, revision):
        first = self.ca is None
        self.controller_binary = binary
        self.start("ctl", binary, "controller", "--listen", f"{HOST}:{self.port}",
                   "--data", directory, "--profile", self.profile if first else self.other)
        cert = directory / "controller-ca.pem"
        if first:
            self.ca = self.wait("initial CA", lambda: cert.read_text())
            self.tls = ssl.create_default_context(cadata=self.ca)
        else:
            # A new process invalidates browser sessions even with the same DB.
            self.wait("expired session", lambda: self.api("state", expected=401) or True)
            self.cookie = None
        self.wait("administrator login", lambda: self.api(
            "login", {"password": self.password.read_text().strip()}) or True)
        assert cert.read_text() == self.ca
        self.api("healthz")
        state = self.api("state")
        assert state["revision"] == revision and state["version"] == self.version[binary]
        if first:
            self.pin = state["fingerprint"]
            self.apps = self.api("apps", {"action": "menu", "revision": 1, "hidden": ["themes"]})
            assert (self.apps["status"].get("observe") == "enabled") == (self.profile == "full")
        else:
            assert state["fingerprint"] == self.pin
            apps = self.api("apps")
            for field in ("status", "hidden", "revision"):
                assert apps[field] == self.apps[field], field
            assert self.api("state", key=self.key)["revision"] == revision
            self.api("state", key=self.revoked, expected=200 if revision == 2 else 401)
        return state

    def node(self, name, binary, enroll=False):
        args = ["node", "--id", name, "--data", self.tmp / name,
                "--controller", self.origin, "--fingerprint", self.pin]
        if enroll:
            token = self.tmp / (name + ".token")
            token.write_text(self.api(f"nodes/{name}/enroll", {})["token"])
            args.extend(["--token-file", token])
        self.start(name, binary, *args)

    def fresh(self, a, b, *, diverged=False):
        def seen():
            return {n["id"]: n for n in self.api("state")["nodes"]}

        previous = seen()

        def advanced():
            nodes = seen()
            for name, binary in zip(IDS, [a, b]):
                node = nodes[name]
                if not (node["enrolled"] and node["online"] and node["version"] == self.version[binary]
                        and node["last_seen"] != previous[name]["last_seen"]):
                    return False
                if node.get("diverged", False) != diverged or bool(node["error"]) != diverged:
                    return False
                if self.profile == "full" and not diverged:
                    resources = node.get("resources")
                    supports_speed = binary == self.controller_binary == self.current
                    if not resources or bool(resources.get("speed_v2")) != supports_speed:
                        return False
            return nodes

        versions = [self.version[p] for p in (self.controller_binary, a, b)]
        return self.wait(f"fresh mTLS heartbeats {versions}, diverged={diverged}", advanced)

    def apply(self, revision, catalog, *, conflict=False):
        plan = self.api("plans", {"revision": revision, "catalog": catalog})
        self.apply_preview(plan, revision, conflict=conflict)

    def apply_preview(self, plan, revision, *, conflict=False):
        response = self.api(f"plans/{plan['id']}/apply", {}, expected=409 if conflict else 200)
        if conflict:
            assert self.api("state")["revision"] == revision
            return

        def complete():
            job = self.api("jobs/" + response["job"]["id"])
            assert job["status"] in ("pending", "succeeded"), job["status"]
            return job["status"] == "succeeded"

        self.wait("catalog commit", complete)
        assert self.api("state")["revision"] == revision + 1

    def check_ports(self):
        for name in IDS:
            pools = self.api(f"nodes/{name}/ports?protocol=both")
            assert [pools[k] for k in ("total", "used", "excluded", "free")] == [3, 1, 1, 1]
            assert pools["ranges"][0]["start"] == self.local[name] and pools["ranges"][0]["state"] == "used"
            routes = self.api(f"services/{name}/endpoints")["endpoints"]
            assert routes == [{"entry": name, "endpoint": f"{HOST}:{self.external[name]}"}]

    def exchange(self, name, sock, target):
        data = os.urandom(777 if name == "a" else 883)
        sock.sendall(data)
        got = bytearray(sock.recv(2048))
        while sock.type == socket.SOCK_STREAM and len(got) < len(data):
            chunk = sock.recv(len(data) - len(got))
            assert chunk, "early EOF"
            got.extend(chunk)
        assert got == (bytes(x ^ 255 for x in data) if target else data)
        self.expected[name] += len(data)

    def traffic(self, target):
        for name in IDS:
            for proto in (socket.SOCK_STREAM, socket.SOCK_DGRAM):
                with socket.socket(type=proto) as sock:
                    sock.settimeout(5)
                    sock.connect((HOST, self.local[name]))
                    self.exchange(name, sock, target)

    def usage(self):
        totals = {i: [0, 0] for i in IDS}
        for entry in self.api("state").get("usage") or []:
            if entry["role"] == "entry":
                name = entry["node_id"]
                assert entry["service_id"] == name
                totals[name][0] += entry["rx"]
                totals[name][1] += entry["tx"]
        return totals

    def synced(self):
        goal = {i: [n, n] for i, n in self.expected.items()}

        def done():
            actual = self.usage()
            assert all(max(actual[i]) <= self.expected[i] for i in IDS), (actual, goal)
            return actual == goal

        self.wait(f"exact upload/download usage {goal}", done)

    def backup(self, binary, name):
        source = self.tmp / (name + ".age")
        self.run(binary, "admin", "--controller", self.origin, "--fingerprint", self.pin,
                 "--password-file", self.password, "--action", "backup",
                 "--passphrase-file", self.secret, "--out", source)
        assert source.read_bytes().startswith(b"age-encryption.org/v1")
        dest = self.tmp / "transfer" / source.name
        dest.parent.mkdir(exist_ok=True)
        shutil.copyfile(source, dest)
        assert hashlib.sha256(source.read_bytes()).digest() == hashlib.sha256(dest.read_bytes()).digest()
        return dest

    def restore(self, binary, source, dest, *, key=None, success=True):
        self.run(binary, "restore", "--from", source, "--data", dest,
                 "--passphrase-file", key or self.secret, success=success)
        assert (dest / "controller.db").exists() == success
        if success:
            assert not (dest / "admin-password").exists()

    def reject_bad_restores(self, source):
        dest = self.tmp / "rejected"
        wrong = self.tmp / "wrong-passphrase"
        wrong.write_text(os.urandom(24).hex())
        self.restore(self.current, source, dest, key=wrong, success=False)
        broken = self.tmp / "incomplete.age"
        broken.write_bytes(source.read_bytes()[:-17])
        self.restore(self.current, broken, dest, success=False)
        assert not list(dest.iterdir())
        marker = dest / "keep"
        marker.write_text("unrelated")
        self.restore(self.current, source, dest, success=False)
        assert marker.read_text() == "unrelated" and list(dest.iterdir()) == [marker]

    def identity(self, name, *, queued=None):
        # Only inspect a stopped Node. No secret bytes leave the temporary lab.
        assert name not in self.children
        uri = (self.tmp / name / "node.db").as_uri() + "?mode=ro"
        with contextlib.closing(sqlite3.connect(uri, uri=True)) as db:
            assert db.execute("PRAGMA integrity_check").fetchone() == ("ok",)
            if queued is not None:
                row = db.execute("SELECT payload FROM outbox WHERE seq=1").fetchone()
                assert row, f"{name}: stale controller consumed unacknowledged usage"
                entries = [u for u in json.loads(row[0])["usage"] if u["role"] == "entry"]
                assert entries and all(u["service_id"] == name for u in entries)
                assert [sum(u[k] for u in entries) for k in ("rx", "tx")] == [queued, queued]
            data = db.execute("SELECT v FROM kv WHERE k='identity'").fetchone()[0]
            return hashlib.sha256(data).digest()

    def passed(self, checks):
        print(f"PASS [{self.profile}] {checks}", flush=True)

    def exercise(self):
        old, new = self.old, self.current
        self.controller(old, self.original, 0)
        self.key = self.api("keys", {"name": "stable", "scope": "read"})["token"]
        other = self.api("keys", {"name": "temporary", "scope": "read"})
        self.revoked = other["token"]
        self.api("plans", {}, key=self.key, expected=403)
        self.apply(0, self.catalog)
        for name in IDS:
            self.node(name, old, enroll=True)
        self.fresh(old, old)
        for name in IDS:
            (self.tmp / (name + ".token")).unlink()
        self.catalog["templates"] = [
            {"id": i, "protocol": "both", "driver": "native", "meter": True,
             "allow": [HOST], "paths": [{"entry": i}]} for i in IDS]
        self.catalog["services"] = [
            {"id": i, "template_id": i, "target": self.targets[0],
             "port": self.local[i] if i == "b" else 0} for i in IDS]
        self.apply(1, self.catalog)
        self.check_ports()
        self.traffic(0)
        self.synced()
        baseline = self.usage()
        before = self.backup(old, "before")
        self.passed(f"{TAG} mTLS, fixed/automatic ports, NAT metadata, TCP/UDP bytes {baseline}")

        with socket.create_connection((HOST, self.local["a"]), timeout=5) as stream:
            self.stop("ctl")
            self.exchange("a", stream, 0)
            self.traffic(0)
            self.stop("b")
            identity = self.identity("b")
            self.run(new, "node", "--data", self.tmp / "b", "--controller", self.origin,
                     "--fingerprint", "0"*64, "--id", "b", success=False)
            assert self.identity("b") == identity
            self.node("b", new)
            self.controller(new, self.original, 2)
            self.fresh(old, new)
            self.exchange("a", stream, 0)
        self.check_ports()
        self.synced()
        self.passed("in-place upgrade, persistent TCP, offline usage, original pin, credentials and app settings")

        for service in self.catalog["services"]:
            service["target"] = self.targets[1]
        self.apply(2, self.catalog)
        self.api("keys/" + other["key"]["id"], method="DELETE")
        self.api("state", key=self.revoked, expected=401)
        self.traffic(1)
        self.synced()
        self.stop("ctl")
        # In full mode the running new Node was sending resources.speed_v2.
        # v2.1.0 rejects unknown keys. It must reconnect without a Node restart.
        self.controller(old, self.original, 3)
        self.fresh(old, new)
        self.check_ports()
        self.traffic(1)
        self.stop("b")
        assert self.identity("b") == identity
        self.node("b", old)
        self.fresh(old, old)
        self.synced()
        self.traffic(1)
        self.stop("b")
        assert self.identity("b") == identity
        self.node("b", new)
        self.fresh(old, new)
        self.synced()
        self.passed("controller downgrade with live mixed Nodes and bidirectional Node restart without tokens")

        self.stop("ctl")
        self.controller(new, self.original, 3)
        self.fresh(old, new)
        metadata_before = self.backup(new, "before-preferences")
        self.catalog["nodes"][0].update(primary_ipv4="192.0.2.9", primary_ipv6="2001:db8::9")
        bad = copy.deepcopy(self.catalog)
        bad["nodes"][0]["primary_ipv4"] = "::1"
        self.api("plans", {"revision": 3, "catalog": bad}, expected=422)
        self.apply(3, self.catalog)
        self.check_ports()
        after_state = self.api("state")
        assert not after_state["jobs"][0]["nodes"]
        assert all(n["revision"] == 3 for n in after_state["nodes"])
        assert after_state["catalog"]["nodes"][0]["primary_ipv6"] == "2001:db8::9"
        self.synced()
        latest = self.usage()
        after = self.backup(new, "after")
        self.stop("ctl")

        # A metadata-only edit never reached the Nodes. Both assignments
        # match an older backup even though its catalog is out of date.
        missing = self.tmp / "missing-preferences"
        self.restore(new, metadata_before, missing)
        previous = self.controller(new, missing, 3)
        assert "primary_ipv4" not in previous["catalog"]["nodes"][0]
        self.fresh(old, new)
        self.stop("ctl")
        self.passed("matching assignments cannot detect missing catalog-only preferences")

        # Both Node versions will have something to report on their very
        # first heartbeat to the obsolete controller.
        self.traffic(1)
        for name in IDS:
            self.stop(name)
        self.reject_bad_restores(before)
        self.passed("metadata-only commit, encrypted transfer, wrong key, truncation and nonempty destination guards")

        # Only use throwaway copies for historical recovery. Never let two
        # controllers poll the same Nodes, even when the databases differ.
        stale = self.tmp / "stale"
        self.restore(new, before, stale)
        self.controller(new, stale, 2)
        assert self.usage() == baseline != latest
        self.node("a", old)
        self.node("b", new)
        self.fresh(old, new, diverged=True)
        # Only the new Node knows how to hold policy on a successful reply.
        # The legacy Node must receive a conflict before applying any reply.
        self.wait("legacy conflict", lambda: "HTTP 409" in self.logs["a"].read_text())
        assert "HTTP 409" not in self.logs["b"].read_text()
        self.apply(2, self.catalog, conflict=True)
        assert self.usage() == baseline, "stale controller recorded a diverged Node's batch"
        self.stop("ctl")
        for name in IDS:
            self.stop(name)
            self.identity(name, queued=self.expected[name] - latest[name][0])
        self.passed("stale backup revives revoked API key, omits later usage, flags divergence and blocks overwrite")
        self.passed("diverged v2.1.0 and current Nodes retain unacknowledged usage in their local outboxes")

        # An older decoder silently hides unrecognised fields. Demonstrate the
        # loss on a second disposable clone, never on the recovery candidate.
        clone = self.tmp / "disposable"
        self.restore(old, after, clone)
        old_view = self.controller(old, clone, 4)["catalog"]
        for field in ("primary_ipv4", "primary_ipv6"):
            assert field not in old_view["nodes"][0]
        self.api("plans", {"revision": 4, "catalog": self.catalog}, expected=400)
        old_view["nodes"][0]["name"] = "legacy-edit"
        self.apply(4, old_view)
        self.stop("ctl")
        rewritten = self.controller(new, clone, 5)["catalog"]["nodes"][0]
        assert rewritten["name"] == "legacy-edit" and "primary_ipv4" not in rewritten and "primary_ipv6" not in rewritten
        self.apply_preview(self.api("history/4/preview", {}), 5)
        assert self.api("state")["catalog"] == after_state["catalog"]
        self.stop("ctl")
        self.passed("legacy full-catalog write loses new fields on an isolated copy, current history restores them")

        fresh = self.tmp / "recovered"
        self.restore(new, after, fresh)
        state = self.controller(new, fresh, 4)
        for field in ("catalog", "plan", "history", "keys", "jobs"):
            assert state[field] == after_state[field], field
        assert self.usage() == latest
        self.check_ports()
        self.node("a", old)
        self.node("b", new)
        self.fresh(old, new)
        self.synced()
        self.traffic(1)
        self.synced()
        self.stop("a")
        self.stop("b")
        assert self.identity("b") == identity
        self.stop("ctl")
        self.passed(f"current restore, exact catalog and identity, reconnected mTLS and total bytes per direction {self.expected}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--profile", choices=["both", "full", "light"], default="both")
    parser.add_argument("--binaries", nargs=2, type=Path, metavar=("PREVIOUS", "CURRENT"),
                        help="use two trusted local binaries instead of compiling from source")
    args = parser.parse_args()
    if not __debug__:
        parser.error("run without -O because the test uses assertions")
    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix="hopaxis-compat-") as folder:
        tmp = Path(folder).resolve()
        old, current = [p.resolve(strict=True) for p in args.binaries] if args.binaries else build_pair(tmp)
        for profile in (["full", "light"] if args.profile == "both" else [args.profile]):
            with contextlib.ExitStack() as stack:
                work = tmp / profile
                work.mkdir()
                lab = Lab(work, stack, old, current, profile)
                try:
                    lab.exercise()
                finally:
                    for name in list(lab.children):
                        stack.callback(lab.stop, name)


if __name__ == "__main__":
    main()
