#!/usr/bin/env python3
"""Join a real Node and controller over loopback, with an isolated service stub.

The Go executable is built for the test host. Only OS/ELF probes and systemd
are simulated. No real system service, host configuration or external network
is used. The real Linux VM journey is an independent acceptance check.
"""

import http.client
import json
import os
from pathlib import Path
import select
import shutil
import socket
import ssl
import subprocess
import tempfile
import time
import unittest

import test_join_node as host


def stop(process):
    if process.poll() is None:
        process.terminate()
        try:
            process.wait(timeout=10)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait(timeout=5)
    for file in (process.stdin, process.stdout, process.stderr):
        if file:
            file.close()


class LiveEnrollment(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        tmp = tempfile.TemporaryDirectory()
        cls.addClassCleanup(tmp.cleanup)
        cls.binary = Path(tmp.name) / "hopaxis"
        env = {k: v for k, v in os.environ.items() if not k.startswith("HOPAXIS_")}
        env.update(GOPROXY="off", GONOPROXY="none", GOVCS="*:off", GOWORK="off", GOFLAGS="")
        subprocess.run(["go", "build", "-p", "2", "-mod=readonly", "-buildvcs=false",
                        "-o", cls.binary, "./cmd/hopaxis"], cwd=host.REPO, env=env, check=True, timeout=180)

    def setUp(self):
        h = self.h = host.TestJoinNode()
        self.addCleanup(h.doCleanups)
        h.setUp()
        self.root = h.root
        self.journal = self.root / "events"
        self.process_env = dict(HOME=str(h.root), PATH=str(h.tools), TMPDIR=str(h.root / "tmp"),
                                HOPAXIS_MIRROR_ONLY="1", NO_PROXY="*")
        self.node = None
        self.cookie = ""
        self.secrets = []
        # Unix-domain paths are limited to 104 bytes on macOS. Both commands
        # use the same relative directory under the private test root.
        path = h.release / "join-node.sh"
        path.write_text(path.read_text().replace(f"data={h.root}/var/lib/hopaxis/node\n", "data=node\n"))
        shutil.copyfile(self.binary, h.release / "hopaxis-linux-amd64")
        manifest = h.release / "SHA256SUMS"
        manifest.write_text("".join(host.sha(p) + "  " + p.name + "\n"
                                    for p in sorted(h.release.iterdir()) if p != manifest))
        (h.tools / "sleep").unlink()
        (h.tools / "sleep").symlink_to(shutil.which("sleep"))
        (h.root / "fault").write_text("")
        (h.root / "version").write_text("dev")
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            self.port = sock.getsockname()[1]
        addr = f"127.0.0.1:{self.port}"
        self.origin = "https://" + addr
        ctl = self.root / "controller"
        (self.root / "packages").mkdir()
        server = self.spawn([self.binary, "controller", "--profile", "full", "--data", ctl,
                             "--listen", addr, "--package-dir", self.root / "packages"])
        ca = ctl / "controller-ca.pem"
        for _ in range(150):
            self.assertIsNone(server.poll(), "isolated controller exited")
            if ca.exists():
                try:
                    self.tls = ssl.create_default_context(cafile=str(ca))
                    with socket.create_connection(("127.0.0.1", self.port), timeout=.2):
                        break
                except (OSError, ssl.SSLError):
                    pass
            time.sleep(.05)
        else:
            self.fail("controller did not create its private CA and loopback listener")
        password = (ctl / "admin-password").read_text().strip()
        self.secrets.append(password)
        self.api("login", {"password": password})

    def spawn(self, args, config=None):
        with self.journal.open("ab") as log:
            proc = subprocess.Popen(args, cwd=self.root, env={**self.process_env, **(config or {})},
                                    stdout=log, stderr=log, stdin=subprocess.DEVNULL)
        self.addCleanup(stop, proc)
        return proc

    def api(self, route, data=None):
        connection = http.client.HTTPSConnection("127.0.0.1", self.port, timeout=5, context=self.tls)
        try:
            connection.request("GET" if data is None else "POST", "/api/v2/" + route,
                               headers={"Content-Type": "application/json", "Cookie": self.cookie},
                               body=None if data is None else json.dumps(data))
            response = connection.getresponse()
            self.assertEqual(response.status, 200, route)
            if route == "login":
                self.cookie = response.getheader("Set-Cookie").split(";", 1)[0]
            return json.loads(response.read())
        finally:
            connection.close()

    def join(self, pin, issue, extra=()):
        h = self.h
        args = ["/bin/sh", h.release / "join-node.sh", "native", "--automated", *h.offline,
                "--id", "live", "--controller", self.origin, "--fingerprint", pin, *extra]
        env = dict(self.process_env, ROOT=str(h.root), HOPAXIS_VERSION="dev",
                   HOPAXIS_SUMS_SHA256=host.sha(h.release / "SHA256SUMS"))
        with self.journal.open("ab") as log:
            process = subprocess.Popen(args, cwd=self.root, env=env, stdin=subprocess.PIPE,
                                       stdout=subprocess.PIPE, stderr=log, bufsize=0)
        self.addCleanup(stop, process)
        deadline = time.monotonic() + 32
        transcript = []
        while time.monotonic() < deadline:
            if not select.select([process.stdout], [], [], .25)[0]:
                continue
            line = process.stdout.readline().decode().strip()
            if not line:
                break
            transcript.append(line)
            if line == "HOPAXIS_INPUT fingerprint":
                process.stdin.write((pin + "\n").encode())
            elif line == "HOPAXIS_STAGE enroll" and self.node is None:
                # The only service-manager substitution: launch the installed
                # program as a child with the wizard's generated node.env.
                values = dict(item.split("=", 1) for item in (h.cfg / "node.env").read_text().splitlines())
                self.assertEqual(values["HOPAXIS_NODE_ID"], "live")
                self.assertEqual(values["HOPAXIS_CONTROLLER"], self.origin)
                self.assertEqual(values["HOPAXIS_FINGERPRINT"], pin)
                if "HOPAXIS_NODE_NAME" in values:
                    values["HOPAXIS_NODE_NAME"] = json.loads(values["HOPAXIS_NODE_NAME"])
                self.node = self.spawn([self.root / "usr/local/bin/hopaxis", "node", "--data", "node",
                                        "--token-file", h.cfg / "enrollment-token", "--proxy-file",
                                        h.cfg / "node-proxy"], values)
            elif line == "HOPAXIS_INPUT token":
                self.assertIsNotNone(self.node)
                self.assertIsNone(self.node.poll())
                self.assertIsNotNone(issue, "already enrolled Node requested another token")
                value = issue()
                self.secrets.append(value)
                process.stdin.write((value + "\n").encode())
        else:
            self.fail("timed out waiting for authenticated Node heartbeat")
        self.assertEqual(process.wait(timeout=3), 0, transcript)
        self.assertIn("HOPAXIS_STAGE online", transcript)
        self.assertEqual((h.cfg / "enrollment-token").read_bytes(), b"")
        self.assertIsNone(self.node.poll())
        state = self.api("onboarding/live")
        self.assertEqual((state["phase"], state["online"], state["version"]), ("online", True, "dev"))
        self.assertIn("native", state["drivers"])
        self.assertTrue(state["last_seen"])
        public = self.journal.read_text() + (self.root / "trace").read_text() + "\n".join(transcript + list(map(str, args)))
        for value in self.secrets:
            self.assertFalse(value in public, "sensitive data in logs or process arguments")
        return state["node_key"]

    def test_real_rejected_credential_and_replay(self):
        revision = self.api("state")["revision"]
        preview = self.api("plans", {"revision": revision, "catalog": {"nodes": [
            {"id": "live", "address": "127.0.0.1", "name": "Loopback"}
        ]}})
        self.api("plans/" + preview["id"] + "/apply", {})
        initial = self.api("onboarding/live")
        self.assertEqual(initial["phase"], "new")
        count = 0

        def issue():
            nonlocal count
            count += 1
            if count == 1:
                first = self.api("onboarding/live", {"action": "issue", "review": initial["review"]})
                self.next_token = self.api("onboarding/live", {"action": "rotate", "review": first["review"],
                                                               "confirm_id": "live", "revoke": True})["token"]
                return first["token"]
            return self.next_token

        key = self.join(initial["fingerprint"], issue)
        self.assertEqual(count, 2)
        self.assertEqual(self.join(initial["fingerprint"], None), key)
        self.assertEqual((self.root / "trace").read_text().count("systemctl --system start"), 1)
        self.verify_forwarding()

    def verify_forwarding(self):
        targets = {}
        entries = {}
        node = dict(id="live", name="Loopback", address="127.0.0.1", bind="127.0.0.1")
        catalog = dict(nodes=[node], templates=[], services=[])
        for proto, kind in (("tcp", socket.SOCK_STREAM), ("udp", socket.SOCK_DGRAM)):
            entry = entries[proto] = socket.socket(socket.AF_INET, kind)
            target = targets[proto] = socket.socket(socket.AF_INET, kind)
            for sock in (entry, target):
                self.addCleanup(sock.close)
                sock.bind(("127.0.0.1", 0))
                sock.settimeout(4)
            if proto == "tcp":
                target.listen()
            catalog["templates"].append(dict(id=proto, driver="native", protocol=proto,
                                               allow=["127.0.0.1"], paths=[dict(entry="live")]))
            catalog["services"].append(dict(id=proto, template_id=proto, port=entry.getsockname()[1],
                                            target="127.0.0.1:" + str(target.getsockname()[1])))
        node["pool"] = ",".join(sorted({str(s["port"]) for s in catalog["services"]}))
        plan = self.api("plans", dict(revision=self.api("state")["revision"], catalog=catalog))
        self.assertEqual(len(plan["plan"]["listeners"]), 2)
        for listener in plan["plan"]["listeners"]:
            self.assertEqual(listener["bind"], "127.0.0.1")
            self.assertTrue(listener["target"].startswith("127.0.0.1:"))
        endpoints = {name: sock.getsockname() for name, sock in entries.items()}
        for sock in entries.values():
            sock.close()
        job = self.api("plans/" + plan["id"] + "/apply", {})["job"]
        deadline = time.monotonic() + 20
        while job["status"] == "pending" or job["status"] == "running":
            self.assertLess(time.monotonic(), deadline, "forwarding job timed out")
            time.sleep(.1)
            job = self.api("jobs/" + job["id"])
        self.assertEqual(job["status"], "succeeded")
        payload = os.urandom(64)
        with socket.create_connection(endpoints["tcp"], timeout=4) as client:
            client.sendall(payload)
            peer, _ = targets["tcp"].accept()
            with peer:
                peer.settimeout(4)
                data = peer.recv(len(payload), socket.MSG_WAITALL)
                self.assertEqual(data, payload)
                peer.sendall(data)
                self.assertEqual(client.recv(len(payload), socket.MSG_WAITALL), payload)
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as client:
            client.settimeout(4)
            client.sendto(payload, endpoints["udp"])
            data, sender = targets["udp"].recvfrom(1024)
            self.assertEqual(data, payload)
            targets["udp"].sendto(data, sender)
            self.assertEqual(client.recv(1024), payload)

    def test_real_batch_discovery(self):
        info = self.api("discovery", {"count": 1})
        self.join(info["fingerprint"], lambda: info["token"],
                  ["--announce-address", "127.0.0.1", "--name", "Loopback", "--kernel-actions", "install",
                   "--allow-management-relays"])
        self.assertEqual(self.api("discovery")["remaining"], 0)
        state = self.api("state")
        self.assertEqual(state["catalog"]["nodes"][0]["name"], "Loopback")
        self.assertIn("management-relay-front-v1", state["nodes"][0]["drivers"])
        for _ in range(60):
            node = self.api("kernels?node=live")["nodes"][0]
            if node["supported"]:
                break
            time.sleep(.1)
        self.assertEqual(node["allowed"], ["install"])
        self.assertEqual(node["manifest"], host.sha(self.h.release / "SHA256SUMS"))


if __name__ == "__main__":
    unittest.main(verbosity=2)
