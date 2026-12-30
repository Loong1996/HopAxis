#!/usr/bin/env python3
"""Exercise actual curl and GNU wget over private loopback TLS, never the Internet.

Only the package fixture, service manager and Docker are synthetic. The
downloaders, TLS stack, checksums, shell, retries and Range semantics are real.
"""

import hashlib
import http.server
import re
import shutil
import socket
import ssl
import subprocess
import tempfile
import threading
import unittest
from pathlib import Path

import test_china_install as china
import test_join_node as host


class HTTPSInstall(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.requests = []
        self.files = {}
        key = self.root / "server.key"
        self.cert = self.root / "private ca.pem"
        config = self.root / "openssl.cnf"
        config.write_text("[req]\nprompt=no\ndistinguished_name=dn\nx509_extensions=ext\n"
                          "[dn]\nCN=127.0.0.1\n[ext]\nsubjectAltName=IP:127.0.0.1\n")
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                        "-config", config, "-out", self.cert, "-keyout", key],
                       check=True, capture_output=True, timeout=15)
        context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        context.load_cert_chain(self.cert, key)
        fixture = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *_):
                pass

            def do_GET(self):
                path = self.path
                requested = self.headers.get("Range", "")
                fixture.requests.append((path, requested))
                parts = path.split("/")
                if len(parts) != 4 or parts[2] != host.VERSION or parts[3] not in fixture.files:
                    self.send_error(404)
                    return
                _, source, _, name = parts
                body = fixture.files[name]
                if source == "primary":
                    if name in ("install.sh", "load-image.sh"):
                        # Even a same-server redirect must not reach a URL that
                        # was never listed by the deployment administrator.
                        self.send_response(302)
                        self.send_header("Location", fixture.origin + "/forbidden")
                        self.end_headers()
                        return
                    if name == "hopaxis-node.service":
                        self.send_error(404)
                        return
                    if name.startswith("hopaxis-drivers"):
                        # The broken transfer must restart at byte zero on
                        # backup, not contaminate a different source.
                        self.send_response(200)
                        self.send_header("Content-Length", str(len(body)))
                        self.end_headers()
                        self.wfile.write(b"bad" * 4)
                        self.connection.shutdown(socket.SHUT_RDWR)
                        return
                    body = b"untrusted bytes"
                if source == "backup" and name.startswith(("hopaxis-linux-", "hopaxis-docker-")):
                    if not requested:
                        self.send_response(200)
                        self.send_header("Content-Length", str(len(body)))
                        self.end_headers()
                        self.wfile.write(body[:5])
                        self.connection.shutdown(socket.SHUT_RDWR)
                        return
                    if requested != "bytes=5-":
                        self.send_error(416)
                        return
                    self.send_response(206)
                    self.send_header("Content-Range", f"bytes 5-{len(body)-1}/{len(body)}")
                    body = body[5:]
                else:
                    self.send_response(200)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        server.socket = context.wrap_socket(server.socket, server_side=True)
        self.origin = "https://127.0.0.1:" + str(server.server_port)
        self.mirrors = self.origin + "/primary/ , " + self.origin + "/backup"
        self.addCleanup(server.server_close)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(thread.join, 2)
        self.addCleanup(server.shutdown)

    def fixture(self, client):
        executable = shutil.which(client)
        if not executable:
            self.skipTest(client + " unavailable")
        if client == "wget":
            version = subprocess.run([executable, "--version"], capture_output=True, timeout=5)
            if b"GNU Wget" not in version.stdout:
                self.skipTest("GNU wget unavailable")
        self.requests.clear()
        h = host.TestJoinNode()
        self.addCleanup(h.doCleanups)
        h.setUp()
        (h.tools / "curl").unlink()
        (h.tools / client).symlink_to(executable)
        self.files = {p.name: p.read_bytes() for p in h.release.iterdir() if p.name != "SHA256SUMS"}
        self.files["hopaxis-drivers-linux-amd64.tar.gz"] = china.archive(
            {Path(name).name: data for name, data in china.WORKERS.items()})
        self.files["SHA256SUMS"] = china.manifest(self.files)
        env = dict(HOPAXIS_MIRRORS=self.mirrors, HOPAXIS_MIRROR_ONLY="1", HOPAXIS_CA_FILE=str(self.cert),
                   HOPAXIS_SUMS_SHA256=hashlib.sha256(self.files["SHA256SUMS"]).hexdigest())
        return h, env

    def test_native_and_docker(self):
        for client in ("curl", "wget"):
            for mode in ("native", "docker"):
                with self.subTest(client=client, mode=mode):
                    h, env = self.fixture(client)
                    args = [mode, *host.PUBLIC] + (["--drivers"] if mode == "native" else [])
                    log = h.invoke(args, [host.CHOOSE, host.SECRET], **env)
                    self.assertTrue(all(path.startswith(("/primary/", "/backup/")) for path, _ in self.requests))
                    main = "hopaxis-linux-amd64" if mode == "native" else "hopaxis-docker-linux-amd64.tar.gz"
                    self.assertEqual([r for path, r in self.requests if path.endswith("/" + main)], ["", "", "bytes=5-"])
                    self.assertIn("--drivers", log)
                    self.assertIn("续传", h.out)
                    self.assertNotIn("github.com", h.out)
                    if mode == "native":
                        for artifact, value in china.WORKERS.items():
                            local = h.root / "usr/local/lib/hopaxis" / Path(artifact).name
                            self.assertEqual(local.read_bytes(), value)
                        small = "hopaxis-drivers-linux-amd64.tar.gz"
                        self.assertIn((f"/backup/{host.VERSION}/{small}", ""), self.requests)
                    else:
                        self.assertIn("docker load -i", log)

    def test_untrusted_ca_and_wrong_digest(self):
        for client in ("curl", "wget"):
            with self.subTest(client=client):
                h, env = self.fixture(client)
                h.invoke(["native", *host.PUBLIC], [host.CHOOSE], ok=False, **{**env, "HOPAXIS_CA_FILE": ""})
                self.assertIn("TLS", h.out)
                self.assertEqual(self.requests, [])
                h.invoke(["native", *host.PUBLIC], [host.CHOOSE], ok=False,
                         **{**env, "HOPAXIS_SUMS_SHA256": "0"*64})
                self.assertEqual(self.requests, [(f"/{src}/{host.VERSION}/SHA256SUMS", "")
                                                 for src in ("primary", "backup")])
                self.assertFalse(h.cfg.exists())

    def test_wget_only_external_driver_helper(self):
        h, env = self.fixture("wget")
        source = china.DRIVERS.read_text()
        self.files = {}
        for name, path in (("realm", china.REALM), ("gost", china.GOST)):
            bundle = china.archive({name: name.encode(), "LICENSE": b"fixture license"})
            self.files[Path(path).name] = bundle
            source = re.sub(name + "_sha=[0-9a-f]{64}", name + "_sha=" + china.digest(bundle), source, count=1)
        helper = self.root / "fetch-drivers.sh"
        helper.write_text(source)
        out = self.root / "staged"
        subprocess.run(["/bin/sh", helper, "amd64", out, "--mirror-only"], check=True, cwd=h.root,
                       env=dict(PATH=str(h.tools), ROOT=str(h.root), HOPAXIS_VERSION=host.VERSION,
                                HOME=str(h.root), **env), capture_output=True, timeout=20)
        self.assertEqual((out / "realm").read_text(), "realm")
        self.assertEqual((out / "gost").read_text(), "gost")
        self.assertTrue(self.requests)
        self.assertTrue(all(path.startswith(("/primary/", "/backup/")) for path, _ in self.requests))


if __name__ == "__main__":
    unittest.main(verbosity=2)
