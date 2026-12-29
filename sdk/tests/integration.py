"""Run all three clients against a temporary TLS controller and independent Node."""
import contextlib
import http.cookiejar
import json
import os
from pathlib import Path
import socket
import ssl
import subprocess
import sys
import tempfile
import time
import urllib.request

SDK = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(SDK / "python"))
from hopaxis import APIError, Client


def wait(fn):
    end = time.monotonic() + 20
    while not fn():
        if time.monotonic() > end:
            raise TimeoutError("controller or Node")
        time.sleep(0.1)


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


@contextlib.contextmanager
def run(*args):
    proc = subprocess.Popen([binary, *args])
    try:
        yield
    finally:
        proc.terminate()
        proc.wait(timeout=15)


def integration(tmp):
    ca, key = tmp / "cert.pem", tmp / "key.pem"
    subprocess.run(["openssl", "req", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256",
                    "-x509", "-nodes", "-days", "1", "-keyout", key, "-out", ca, "-subj", "/CN=localhost",
                    "-addext", "subjectAltName=IP:127.0.0.1"], check=True)
    addr = f"127.0.0.1:{free_port()}"
    origin = "https://" + addr
    password = tmp / "password"
    password.write_text(os.urandom(20).hex())
    admin = urllib.request.build_opener(
        urllib.request.ProxyHandler({}), urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()),
        urllib.request.HTTPSHandler(context=ssl.create_default_context(cafile=str(ca))),
    )

    def ready():
        try:
            return admin.open(origin + "/healthz", timeout=2).status == 200
        except urllib.error.URLError:
            return False

    def post(path, payload):
        req = urllib.request.Request(origin + "/api/v2/" + path, json.dumps(payload).encode(),
                                     {"Content-Type": "application/json"})
        with admin.open(req, timeout=5) as response:
            return json.load(response)

    with run("controller", "--listen", addr, "--data", tmp / "ctl", "--password-file", password,
             "--tls-cert", ca, "--tls-key", key):
        wait(ready)
        post("login", {"password": password.read_text()})
        read, write = [post("keys", {"name": scope, "scope": scope})["token"] for scope in ("read", "write")]
        reader, writer = [Client(origin, k, ca_file=str(ca)) for k in (read, write)]
        state = reader.state()
        assert not state["keys"]
        catalog = state["catalog"]
        port = free_port()
        catalog["nodes"] = [{"id": "edge", "address": "127.0.0.1", "bind": "127.0.0.1"}]
        try:
            reader.preview(state["revision"], catalog)
            raise AssertionError("read-only accepted")
        except APIError as e:
            assert e.status == 403
        plan = writer.preview(state["revision"], catalog)
        job = writer.apply(plan["id"])
        assert reader.job(job["id"])["status"] == "succeeded"
        assert writer.apply(plan["id"])["revision"] == job["revision"]
        registration = post("nodes/edge/enroll", {})
        token = tmp / "token"
        token.write_text(registration["token"])
        with run("node", "--controller", origin, "--fingerprint", registration["fingerprint"],
                 "--data", tmp / "node", "--id", "edge", "--token-file", token):
            wait(lambda: reader.state()["nodes"][0]["online"])
            catalog["templates"] = [{"id": "test", "driver": "native", "protocol": "tcp",
                                    "paths": [{"entry": "edge"}], "allow": ["127.0.0.1"]}]
            catalog["services"] = [{"id": "app", "template_id": "test", "port": port, "target": "127.0.0.1:1234"}]
            plan = writer.preview(job["revision"], catalog)
            created = writer.apply(plan["id"])
            wait(lambda: reader.job(created["id"])["status"] == "succeeded")
            entry = f"127.0.0.1:{port}"
            assert reader.endpoints("app")["endpoints"] == [{"entry": "edge", "endpoint": entry}]
            env = dict(os.environ, SDK_ORIGIN=origin, SDK_READ=read, SDK_WRITE=write, SDK_ENTRY=entry,
                       SDK_CA=str(ca), NODE_EXTRA_CA_CERTS=str(ca), NO_PROXY="127.0.0.1", no_proxy="127.0.0.1")
            for exe, name in [("php", "sdk.php"), ("node", "sdk.ts")]:
                subprocess.run([exe, SDK / "tests" / name], env=env, check=True, timeout=30)
            print("PASS Python, PHP, TypeScript: TLS, scopes, preview, apply, retry, job, published endpoints")


if __name__ == "__main__":
    binary = str(Path(sys.argv[1]).resolve())
    with tempfile.TemporaryDirectory() as directory:
        integration(Path(directory))
