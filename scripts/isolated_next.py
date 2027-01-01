"""Disposable, loopback-only HopAxis browser and process fixtures."""
from contextlib import ExitStack
from pathlib import Path
from tempfile import TemporaryDirectory
import errno
import json
import secrets
import socket
import socketserver
import threading
import time
import argparse

from playwright.sync_api import expect, sync_playwright
from test_ui import Echo, launch, running, spare_port

LOOP = "127.0.0.1"


def port():
    # The ephemeral TCP port may already be in use by an unrelated UDP
    # socket. Choose another free pair without changing either process.
    for attempt in range(12):
        try:
            return spare_port(socket.AF_INET)
        except OSError as ex:
            if ex.errno != errno.EADDRINUSE or attempt == 11:
                raise


def eventually(func, label, timeout=28):
    deadline = time.monotonic()+timeout
    while time.monotonic() < deadline:
        if (r := func()):
            return r
        time.sleep(.12)
    raise AssertionError("Timed out waiting for "+label)


class UDP(socketserver.BaseRequestHandler):
    def handle(self):
        data, server = self.request
        server.sendto(data, self.client_address)


class TCP(socketserver.ThreadingTCPServer):
    daemon_threads = True


class Lab(ExitStack):
    def __init__(self, browser, binary, engine, out, controller_env=None):
        super().__init__()
        self.browser = browser
        self.binary = binary
        self.engine = engine
        self.out = Path(out) if out else None
        self.controller_env = controller_env or {}
        self.children = {}
        self.errors = []
        self.secret = secrets.token_urlsafe(25)
        self.origin = f"https://{LOOP}:{port()}"
        self.api = self.origin+"/api/v2/"

    def __enter__(self):
        super().__enter__()
        try:
            self.root = Path(self.enter_context(TemporaryDirectory(prefix="hopaxis-check-")))
            self.controller = self.enter_context(running(
                self.binary, ["controller", "--data", self.root/"controller",
                              "--listen", self.origin.split("//")[1]],
                HOPAXIS_ADMIN_PASSWORD=self.secret, **self.controller_env))
            self.page = self.new_page()
            self.loc = self.page.locator
            def started():
                assert self.controller.poll() is None, "Controller exited"
                try:
                    with socket.create_connection((LOOP, int(self.origin.rsplit(":", 1)[1])), .2):
                        return True
                except OSError:
                    return False
            eventually(started, "startup")
            self.call("login", {"password": self.secret})
            return self
        except BaseException:
            self.close()
            raise

    def new_page(self, width=1340, *, sandboxed_frame=False):
        page = self.browser.new_page(ignore_https_errors=True, locale="zh-CN",
                                     # Playwright injects a serviceWorker shim on block. An opaque
                                     # sandbox rejects the shim itself before the document runs.
                                     service_workers="allow" if sandboxed_frame else "block",
                                     reduced_motion="reduce", viewport={"width": width, "height": 900})
        self.callback(page.close)
        page.set_default_timeout(8500)
        def intercept(r):
            if r.request.url.startswith(self.origin+"/"):
                return r.continue_()
            self.errors.append("non-local request blocked")
            return r.abort()
        page.route("**/*", intercept)
        page.on("pageerror", lambda e: self.errors.append(str(e)))
        return page

    def call(self, path="state", data=None, code=200, page=None):
        response = (page or self.page).request.fetch(
            self.api+path, method="GET" if data is None else "POST", data=data, max_redirects=0)
        assert response.status == code, (path, response.status, response.text()[:350])
        return response.json()

    def commit(self, catalog, expected="succeeded", timeout=40):
        p = self.call("plans", {"revision": self.call()["revision"], "catalog": catalog})
        job = self.call("plans/"+p["id"]+"/apply", {})["job"]
        def done():
            data = self.call()
            j = next(j for j in data["jobs"] if j["id"] == job["id"])
            if j["status"] in ("rolling_back", "pending"):
                return False
            assert j["status"] == expected, j
            return data
        return eventually(done, "commit", timeout)

    def restart_controller(self):
        """Reopen this fixture's existing database; never affect other processes."""
        assert self.controller.poll() is not None, "fixture controller is still running"
        addr = self.origin.split("//")[1]
        self.controller = self.enter_context(running(self.binary, [
            "controller", "--data", self.root/"controller", "--listen", addr],
            HOPAXIS_ADMIN_PASSWORD=self.secret, **self.controller_env))

        def up():
            assert self.controller.poll() is None, "fixture controller restart failed"
            try:
                with socket.create_connection((LOOP, int(addr.rsplit(":", 1)[1])), .25):
                    return True
            except OSError:
                return False
        eventually(up, "controller restart")
        self.call("login", {"password": self.secret})

    def node(self, name, **env):
        file = self.root/(name+".join")
        if name not in self.children:
            info = self.call("nodes/"+name+"/enroll", {})
            file.write_text(info["token"])
            file.chmod(0o600)
            fp = info["fingerprint"]
        else:
            old, fp = self.children[name]
            if old.poll() is None:
                old.terminate()
                old.wait(10)
        child = self.enter_context(running(self.binary, [
            "node", "--id", name, "--data", self.root/name, "--controller", self.origin,
            "--fingerprint", fp, "--token-file", file], **env))
        self.children[name] = child, fp
        return child

    def ready(self, feature=None):
        def check():
            assert all(x[0].poll() is None for x in self.children.values()), "Node exit"
            current = self.call()["nodes"]
            return {n["id"] for n in current if n["online"] and
                    (not feature or feature in n["drivers"])} >= self.children.keys()
        eventually(check, feature or "online")

    def echo(self):
        server = self.enter_context(TCP((LOOP, 0), Echo))
        udp = self.enter_context(socketserver.UDPServer(server.server_address, UDP))
        for s in [server, udp]:
            threading.Thread(target=s.serve_forever, daemon=True).start()
            self.callback(s.shutdown)
        return f"{LOOP}:{server.server_address[1]}"

    def visit(self, ident):
        self.page.goto(self.origin+"/admin#"+ident)
        self.page.wait_for_selector("body:not(.busy)")

    def button(self, action, key=None):
        selector = f'[data-do="{action}"]' + (f'[data-id="{key}"]' if key is not None else '')
        self.loc(selector + ":visible").first.click()
        expect(self.loc("body.busy")).to_have_count(0)

    def submit(self):
        self.loc("#sheet [type=submit]").click()
        expect(self.loc("body.busy")).to_have_count(0)

    def field(self, n):
        return self.loc(f'#sheet [name="{n}"]')

    def shot(self, name):
        if self.out and self.engine == "chromium":
            self.out.mkdir(parents=True, exist_ok=True)
            self.page.screenshot(path=self.out/(name+".png"), full_page=True, caret="initial")

    def evidence(self, name, payload):
        print(self.engine, name, json.dumps(payload, ensure_ascii=False), flush=True)
        if self.out:
            self.out.mkdir(parents=True, exist_ok=True)
            (self.out/(name+"-"+self.engine+".json")).write_text(
                json.dumps(payload, ensure_ascii=False, indent=2)+"\n")


def run(test, controller_env=None):
    p = argparse.ArgumentParser()
    p.add_argument("--binary", type=Path, default=Path("bin/hopaxis"))
    p.add_argument("--browser", choices=["chromium", "webkit", "both"], default="both")
    p.add_argument("--out", type=Path)
    args = p.parse_args()
    with sync_playwright() as pw:
        for engine in (["chromium", "webkit"] if args.browser == "both" else [args.browser]):
            browser = launch(pw, engine)
            try:
                with Lab(browser, args.binary.resolve(), engine, args.out, controller_env) as lab:
                    test(lab)
                    assert not lab.errors, lab.errors
            finally:
                browser.close()


def roundtrip(addr, typ, n=1024):
    family = socket.AF_INET6 if ":" in addr[0] else socket.AF_INET
    with socket.socket(family, typ) as s:
        s.settimeout(7)
        s.connect(addr)
        payload = secrets.token_bytes(n)
        s.sendall(payload)
        got = s.recv(n) if typ == socket.SOCK_DGRAM else s.makefile("rb").read(n)
        assert got == payload, "echo mismatch"
        return True
