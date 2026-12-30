"""Real Controller and Node processes inside a disposable Docker internal network."""
import contextlib
import http.cookiejar
import json
from pathlib import Path
import secrets
import socketserver
import ssl
import subprocess
import threading
import time
import urllib.error
import urllib.request

from run import DEFAULT, docker


def wait(probe, timeout=45, interval=.1, why="condition"):
    until = time.monotonic() + timeout
    while time.monotonic() < until:
        result = probe()
        if result:
            return result
        time.sleep(interval)
    raise TimeoutError(why)


class Cluster:
    """Use docker exec as a byte pipe. No Docker port or external network."""
    def __init__(self, directory=DEFAULT, controller="next", profile="full", http1=False, image="alpine:3.24", upgrade=False):
        self.directory = Path(directory).resolve()
        self.stack = contextlib.ExitStack()
        self.key = "hx-m-" + secrets.token_hex(6)
        self.ctrl = self.key + "-cp"
        self.conf = profile
        self.controller_version = controller
        self.http1 = http1
        self.nodes = {}
        self.upgrade = upgrade
        self.image = docker("image", "inspect", "-f", "{{.Id}}", image).strip().decode()

    def __enter__(self):
        try:
            self.start()
            return self
        except BaseException:
            self.stack.close()
            raise

    def __exit__(self, *exc):
        self.stack.close()

    def run(self, name, version, *args):
        options = ["run", "-d", "--pull", "never", "--name", name, "--network", self.key,
                   "--label", f"hopaxis.management.lab={self.key}", "--cap-drop", "ALL",
                   "--security-opt=no-new-privileges", "-e", "GOMAXPROCS=2",
                   "--mount", f"type=bind,src={self.directory}/{version},dst=/hopaxis,readonly",
                   "--mount", f"type=bind,src={self.directory}/agent,dst=/probe,readonly"]
        if self.upgrade and name==self.ctrl:
            options.extend(["--mount", f"type=bind,src={self.directory}/old,dst=/legacy,readonly"])
            args = ("sh","-ec",'if [ -e /tmp/new ]; then exec /hopaxis "$@"; else exec /legacy "$@"; fi',
                    "run",*args[1:])
        if self.http1:
            options.extend(["-e", "GODEBUG=http2client=0,http2server=0"])
        docker(*options, self.image, *args)
        self.stack.callback(docker, "rm", "-f", name, check=False)

    def start(self):
        docker("network", "create", "--internal", "--label", f"hopaxis.management.lab={self.key}", self.key)
        self.stack.callback(docker, "network", "rm", self.key, check=False)
        assert docker("network", "inspect", "-f", "{{.Internal}}", self.key).strip() == b"true"
        ctrl = self.ctrl
        self.run(ctrl, self.controller_version, "/hopaxis", "controller", "--data", "/state", "--listen",
                 "0.0.0.0:9443", "--profile", self.conf, "--advertise", self.endpoint)
        docker("exec", ctrl, "sh", "-ec", "until [ -s /state/controller-ca.pem ]; do sleep .1; done")
        self.admin = docker("exec", ctrl, "cat", "/state/admin-password").strip().decode()
        self.ca = docker("exec", ctrl, "cat", "/state/controller-ca.pem").decode()

        class Bridge(socketserver.BaseRequestHandler):
            def handle(self):
                with subprocess.Popen(["docker", "exec", "-i", ctrl, "/probe", "bridge"],
                                      stdin=self.request, stdout=self.request, stderr=subprocess.DEVNULL) as proc:
                    try:
                        proc.wait(timeout=180)
                    except subprocess.TimeoutExpired:
                        proc.kill()

        bridge = socketserver.ThreadingTCPServer(("127.0.0.1", 0), Bridge)
        self.origin = "https://127.0.0.1:" + str(bridge.server_address[1])
        self.stack.callback(bridge.server_close)
        thread = threading.Thread(target=bridge.serve_forever, daemon=True)
        thread.start()
        self.stack.callback(bridge.shutdown)
        self.login_when_ready()
        self.pin = self.api("state")["fingerprint"]

    @property
    def endpoint(self):
        return f"https://{self.ctrl}:9443"

    def login(self):
        tls = ssl.create_default_context(cadata=self.ca)
        self.opener = urllib.request.build_opener(urllib.request.ProxyHandler({}),
            urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()), urllib.request.HTTPSHandler(context=tls))
        self.api("login", {"password": self.admin})

    def login_when_ready(self, started=None):
        # Docker can report running before the test TLS listener opens.
        # Keep this wait inside the measured recovery interval. Refuse
        # authentication failures, validation errors or unexpected replies.
        if started is None:
            started = time.monotonic()
        failures = []
        while True:
            try:
                self.login()
                return failures
            except urllib.error.URLError as exc:
                if not isinstance(exc.reason, (ssl.SSLEOFError, ConnectionResetError, ConnectionRefusedError)):
                    raise
                elapsed = round(time.monotonic() - started, 3)
                failures.append(elapsed)
                print("observer TLS not ready", elapsed, flush=True)
                if elapsed > 10:
                    raise
                time.sleep(.2)

    def api(self, path, data=None):
        body = json.dumps(data).encode() if data is not None else None
        q = urllib.request.Request(self.origin + "/api/v2/" + path, body, {"Content-Type": "application/json"})
        try:
            with self.opener.open(q, timeout=15) as response:
                return json.load(response)
        except urllib.error.HTTPError as e:
            raise RuntimeError(path, e.code) from None

    def traffic(self, name="edge"):
        return self.api("management-traffic?node=" + name)

    def apply(self, catalog, timeout=55, expect="succeeded"):
        revision = self.api("state")["revision"]
        plan = self.api("plans", {"revision": revision, "catalog": catalog})
        start = time.monotonic()
        job = self.api("plans/" + plan["id"] + "/apply", {})["job"]
        while job["status"] not in ("succeeded", "failed"):
            if time.monotonic() > start + timeout:
                raise TimeoutError("controller job")
            job = self.api("jobs/" + job["id"])
        if job["status"] != expect:
            raise AssertionError(("unexpected deployment state", job["status"]))
        return job

    def register(self, versions):
        self.catalog = {"nodes": [{"id": name, "name": "Edge " + name, "address": "127.0.0.1",
                                   "bind": "127.0.0.1", "pool": "22000-22999"} for name in versions]}
        self.apply(self.catalog)
        for name, version in versions.items():
            token = self.api(f"nodes/{name}/enroll", {})["token"]
            container = self.key + "-" + name
            self.nodes[name] = container
            self.run(container, version, "sh", "-ec", 'while [ ! -e /tmp/start ]; do sleep .1; done; '
                     f'exec /hopaxis node --controller {self.endpoint} --id {name} --fingerprint {self.pin} '
                     '--data /state --token-file /tmp/token')
            docker("exec", "-i", container, "sh", "-ec", "umask 077; cat >/tmp/token; touch /tmp/start",
                   data=token.encode())
        wait(lambda: all(x["online"] for x in self.api("state")["nodes"]), why="node registration")

    def forward(self, port=22000, entry="edge", target=23000):
        self.catalog.update(templates=[{"id": "fwd", "protocol": "tcp", "driver": "native", "allow": ["127.0.0.1"],
                                        "paths": [{"entry": entry}], "meter": True}],
                            services=[{"id": "line", "template_id": "fwd", "port": port,
                                       "target": "127.0.0.1:" + str(target)}])
        return self.apply(self.catalog)

    def echo(self, name="edge"):
        docker("exec", "-d", self.nodes[name], "/probe", "echo")

    def continuous(self, name="edge"):
        docker("exec", "-d", self.nodes[name], "/probe", "load", "1")
        wait(lambda: self.sample(name).get("echo", {}).get("roundtrips"),
             timeout=8, why="no data-plane echo")

    def sample(self, name="edge"):
        return json.loads(docker("exec", self.nodes[name], "/probe", "sample"))


if __name__ == "__main__":
    import sys
    with Cluster(sys.argv[1]) as lab:
        lab.register({"edge": "next"})
        wait(lambda: lab.traffic()["stream"], why="SSE")
        lab.echo()
        lab.forward()
        lab.continuous()
        print(json.dumps(lab.traffic(), indent=2))
