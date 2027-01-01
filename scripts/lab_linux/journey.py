#!/usr/bin/env python3
"""Copy a public recipe from the real panel into a fresh Linux SSH PTY."""
import argparse
import base64
from contextlib import ExitStack, contextmanager
from datetime import datetime, timezone
import hashlib
import http.client
import http.server
import json
import os
from pathlib import Path
import re
import secrets
import select
import shutil
import socket
import ssl
import subprocess as sp
import sys
import tempfile
import threading
import time

from playwright.sync_api import expect, sync_playwright

sys.dont_write_bytecode = True
import lab

HOST = "127.0.0.1"
REPO = lab.SOURCE.parents[1]
BLOCKED = ("github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com",
           "github-releases.githubusercontent.com", "ghcr.io", "docker.io", "registry-1.docker.io",
           "hub.docker.com", "auth.docker.io")
CASES = ("native", "add", "maintenance", "discovery", "tunnel", "jump", "drivers", "compose", "docker", "wget", "curl", "fallback", "expired",
         "missing", "tamper", "untrusted", "nonroot", "nosystemd", "no-tools", "no-ca", "interrupted")
NEGATIVE = ("missing", "tamper", "untrusted", "nonroot", "nosystemd", "no-tools", "no-ca")
ENTRY = 33112
ECHO = 33113
ID = "debian-arm64"


def require(test, detail):
    if not test:
        raise AssertionError(detail)


def wait(fn, detail, timeout=30, interval=.25):
    deadline = time.monotonic() + timeout
    while True:
        answer = fn()
        if answer:
            return answer
        if time.monotonic() > deadline:
            raise TimeoutError(detail)
        time.sleep(interval)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def certificates(folder):
    # Short-lived CA and two distinct server keys. Trust in the download CA
    # does not establish the controller's independent enrollment SPKI pin.
    def openssl(*args):
        return sp.run(["openssl", *args], cwd=folder, capture_output=True, check=True).stdout
    key = ["-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1", "-nodes"]
    openssl("req", "-x509", *key, "-days", "1", "-subj", "/CN=Temporary Debian lab CA",
            "-keyout", "ca.key", "-out", "ca.crt", "-addext", "basicConstraints=critical,CA:TRUE",
            "-addext", "keyUsage=critical,keyCertSign,cRLSign")
    (folder / "leaf.ext").write_text(
        "subjectAltName=DNS:localhost,IP:127.0.0.1,IP:192.0.2.1\n"
        "extendedKeyUsage=serverAuth\nkeyUsage=digitalSignature\nbasicConstraints=critical,CA:FALSE\n")
    for name in ("controller", "mirror"):
        openssl("req", "-new", *key, "-subj", "/CN=localhost", "-keyout", name + ".key",
                "-out", name + ".csr")
        openssl("x509", "-req", "-in", name + ".csr", "-CA", "ca.crt", "-CAkey", "ca.key",
                "-CAcreateserial", "-days", "1", "-extfile", "leaf.ext", "-out", name + ".crt")
    return sha(openssl("pkey", "-in", "controller.key", "-pubout", "-outform", "DER"))


@contextmanager
def controller(binary, tmp, port, packages, pin, *, advertise=True, ssh_targets=None):
    args = [binary, "controller", "--profile", "full", "--listen", f"{HOST}:{port}",
            "--advertise", f"https://{lab.IP}:{port}", "--release-dir", packages,
            "--data", tmp / "data", "--tls-cert", tmp / "controller.crt", "--tls-key", tmp / "controller.key"]
    if ssh_targets:
        args.extend(["--ssh-targets", ssh_targets])
    if not advertise:
        del args[args.index("--advertise"):args.index("--advertise") + 2]
    env = {k: v for k, v in os.environ.items() if not k.startswith("HOPAXIS_")}
    log = tmp / "controller.log"
    with log.open("wb") as out, sp.Popen(args, cwd=tmp, env=env, stdout=out, stderr=out) as proc:
        try:
            def ready():
                require(proc.poll() is None, "temporary controller exited")
                return pin.encode() in log.read_bytes()
            wait(ready, "controller did not announce the independently computed fingerprint")
            yield (tmp / "data/admin-password").read_text().strip()
        finally:
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=12)
                except sp.TimeoutExpired:
                    proc.kill()
                    proc.wait()


@contextmanager
def mirror(tmp, port, upstream, events, fault=None):
    """Only proxy anonymous, whitelisted artifact names to the real release handler."""
    client = ssl.create_default_context(cafile=tmp / "ca.crt")

    class Handler(http.server.BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def do_GET(self):
            if not re.fullmatch(r"/releases/dev/[a-zA-Z0-9._-]{1,100}", self.path):
                events.append({"status": 403, "rejected": True})
                self.send_error(403)
                return
            agent = self.headers.get("User-Agent", "").split("/")[0]
            event = {"port": port, "path": self.path, "status": 0,
                     "client": agent if agent in ("curl", "Wget") else "other"}
            events.append(event)
            if self.headers.get("Authorization") or self.headers.get("Cookie"):
                event.update(status=403, rejected=True)
                self.send_error(403)
                return
            if fault == "missing":
                event["status"] = 404
                self.send_error(404)
                return
            source = http.client.HTTPSConnection(HOST, upstream, timeout=30, context=client)
            try:
                headers = {}
                part = self.headers.get("Range", "")
                if re.fullmatch(r"bytes=[0-9]+-", part):
                    headers["Range"] = part
                    event["range"] = part
                source.request("GET", self.path, headers=headers)
                res = source.getresponse()
                event["status"] = res.status
                self.send_response(res.status)
                for key in ("Content-Length", "Content-Range", "Content-Type", "Accept-Ranges"):
                    if value := res.getheader(key):
                        self.send_header(key, value)
                self.end_headers()
                digest = hashlib.sha256()
                sent = 0
                while block := res.read(128 * 1024):
                    if not sent and fault == "tamper" and self.path.endswith("/join-node.sh"):
                        block = b"!" + block[1:]
                        event["modified"] = True
                    self.wfile.write(block)
                    digest.update(block)
                    sent += len(block)
                event.update(bytes=sent, sha256=digest.hexdigest())
            except (BrokenPipeError, ConnectionResetError, ssl.SSLEOFError):
                event["incomplete"] = True
            finally:
                source.close()

    with http.server.ThreadingHTTPServer((HOST, port), Handler) as srv:
        tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        tls.load_cert_chain(tmp / "mirror.crt", tmp / "mirror.key")
        srv.socket = tls.wrap_socket(srv.socket, server_side=True)
        thread = threading.Thread(target=srv.serve_forever, daemon=True)
        thread.start()
        try:
            yield
        finally:
            srv.shutdown()
            thread.join(timeout=3)


@contextmanager
def chrome(tmp, pin, origin, *, headless=True):
    # The Playwright API client validates the private CA. This isolated Chrome
    # profile trusts only the exact test SPKI for its one allowed HTTPS origin.
    os.environ["NODE_EXTRA_CA_CERTS"] = str(tmp / "ca.crt")
    with sync_playwright() as pw:
        spki = base64.b64encode(bytes.fromhex(pin)).decode()
        args = ["--no-proxy-server", "--disable-background-networking",
                "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
                "--ignore-certificate-errors-spki-list=" + spki]
        browser = pw.chromium.launch(headless=headless, chromium_sandbox=True, args=args,
                                     channel=None if Path(pw.chromium.executable_path).exists() else "chrome")
        try:
            page = browser.new_page(viewport={"width": 1440, "height": 1000}, reduced_motion="reduce",
                                    locale="zh-CN", permissions=["clipboard-read", "clipboard-write"])
            page.set_default_timeout(14000)
            page.route("**/*", lambda route: route.continue_() if route.request.url.startswith(origin + "/")
                       else route.abort())
            yield page
        finally:
            browser.close()


class Panel:
    def __init__(self, page, origin, manager, pin, digest, evidence):
        self.page = page
        self.node_id = ID
        self.discovery = False
        self.origin = origin
        self.manager = manager
        self.pin = pin
        self.digest = digest
        self.evidence = evidence
        self.catalog = {"nodes": [{"id": ID, "name": "隔离测试节点", "address": HOST,
                                   "bind": HOST, "pool": str(ENTRY)}]}

    def api(self, path, body=None):
        response = self.page.request.fetch(self.origin + "/api/v2/" + path,
                                           method="GET" if body is None else "POST", data=body)
        require(response.ok, f"panel API {path} HTTP {response.status}")
        return response.json()

    def apply(self):
        preview = self.api("plans", {"revision": self.api("state")["revision"], "catalog": self.catalog})
        job = self.api("plans/" + preview["id"] + "/apply", {})["job"]

        def finished():
            current = self.api("jobs/" + job["id"])
            require(current["status"] != "failed", "controller failed to apply test plan")
            return current["status"] == "succeeded"
        wait(finished, "test plan did not finish", timeout=60)

    def login(self, password, download, case="native"):
        page = self.page
        self.discovery = case == "discovery"
        section = "maintenance" if case in ("maintenance", "discovery") else "resources"
        if case == "add":
            page.emulate_media(color_scheme="dark")
            page.set_viewport_size({"width": 390, "height": 844})
        page.goto(self.origin + "/admin#" + section, wait_until="networkidle")
        page.locator("#password").fill(password)
        page.locator("#login [type=submit]").click()
        page.locator("#shell .console main").wait_for()
        state = self.api("state")
        require(state["fingerprint"] == self.pin, "controller key differs from TLS certificate")
        if case != "tunnel":
            require(state["controller"] == self.manager, "incorrect advertised management address")
        config = self.api("node-packages")
        require(any(r["version"] == "dev" and r["digest"] == self.digest for r in config["releases"]),
                "dev package is not verified in the controller inventory")
        settings = dict(config["settings"], public_url=download, version="dev",
                        digest=self.digest, allow_official=False, mirror_only=True)
        self.api("node-packages/settings", {"review": config["review"], "settings": settings})
        if self.discovery:
            require(not state["catalog"]["nodes"], "batch discovery requires an unallocated node ID")
            page.locator('[data-do="discovery-open"]:visible').first.click()
            page.locator('[name=discoverID]').fill(ID)
            page.locator('[name=announce]').fill(HOST)
            page.locator('[name=count]').fill("1")
            page.locator('[name=discoverName]').fill("测试 A's $5")
        elif case in ("maintenance", "add"):
            page.locator('[data-do="new-nodes"]:visible').first.click()
            page.locator('#sheet [name=name]').fill("维护入口测试" if case == "maintenance" else "新机安装测试")
            page.locator('#sheet [name=address]').fill(HOST)
            page.locator('#sheet [name=pool]').fill(str(ENTRY))
            page.locator('#sheet details').last.locator("summary").click()
            page.locator('#sheet [name=bind]').fill(HOST)
            page.locator('#sheet button[type=submit]').click()
            expect(page.locator("#sheet-title")).to_have_text("变更预览")
            page.locator('#sheet button[type=submit]').click()
            page.locator("#join-install").wait_for()
            self.catalog = self.api("state")["catalog"]
            require(len(self.catalog["nodes"]) == 1, "the wizard did not create exactly one node")
            self.node_id = self.catalog["nodes"][0]["id"]
        else:
            self.apply()
            page.reload(wait_until="networkidle")
            page.locator(f'[data-do="enroll"][data-id="{ID}"]:visible').first.click()
        if case == "tunnel":
            expect(page.locator("[name=manager]")).to_have_value("")
            expect(page.locator("#join-recipe")).to_have_count(0)
            expect(page.locator('[data-do=copy][data-id=join-recipe]')).to_be_disabled()
            page.locator("[name=manager]").fill(self.manager)
        expect(page.locator("[name=deploy]")).to_have_value("native")
        expect(page.locator("[name=source]")).to_have_value("auto")
        expect(page.locator("[name=manager]")).to_have_value(self.manager)
        expect(page.locator("#join-token")).to_have_count(0)

    def shot(self, name):
        require(self.page.locator("#join-token, #discover-key").count() == 0, "declined screenshot containing token field")
        self.page.screenshot(path=self.evidence / (name + ".png"), caret="initial")

    def copy(self, case, download, alternate):
        page = self.page
        if case in ("compose", "docker"):
            page.locator("[name=deploy]").select_option(case)
        if case in ("drivers", "fallback"):
            page.locator("[name=withDrivers]").check()
        if case == "fallback":
            page.locator("[name=source]").select_option("mirror")
            page.locator("[name=mirrorRoot]").fill(alternate + "/releases," + download + "/releases")
            expect(page.locator("[name=manifest]")).to_have_value(self.digest)
        if case == "native":
            # Browser over loopback is deliberate. Explicitly re-entering its
            # origin without the tunnel opt-in must block command copying.
            page.locator("[name=manager]").fill(self.origin)
            expect(page.locator("#join-recipe")).to_have_count(0)
            page.locator("[name=manager]").fill(self.manager)
        button = page.locator('[data-do="copy"][data-id="join-recipe"]')
        expect(button).to_be_enabled()
        button.scroll_into_view_if_needed()
        self.shot("wizard")
        if case == "native":
            page.set_viewport_size({"width": 390, "height": 844})
            button.scroll_into_view_if_needed()
            require(page.evaluate("""() => {
                const pane = document.querySelector('#sheet .sheet-body')
                return document.documentElement.scrollWidth <= innerWidth && pane.scrollWidth <= pane.clientWidth + 2
            }"""), "mobile wizard overflows")
            self.shot("wizard-mobile")
            page.set_viewport_size({"width": 1440, "height": 1000})
        shown = page.locator("#join-recipe").input_value()
        button.click()
        wait(lambda: page.evaluate("navigator.clipboard.readText()") == shown,
             "clipboard does not match the wizard", timeout=5)
        command = page.evaluate("navigator.clipboard.readText()")
        require(command == shown and self.pin in command and self.digest in command and self.manager in command,
                "the copied command omitted a trusted enrollment or release parameter")
        require(download + "/releases" in command and "HOPAXIS_MIRROR_ONLY=1" in command and
                not any(host in command for host in BLOCKED) and not re.search(r"\b(?:curl .*-k|wget .*--no-check-certificate)\b", command),
                "the copied command does not enforce strict source trust")
        require("PRIVATE KEY" not in command, "a private key appeared in the command")
        return command

    def issue(self):
        invalidate = self.page.locator("[name=invalidate]")
        if invalidate.is_visible():
            invalidate.check()
        self.page.locator("[data-do=join-issue]").click()
        token = self.page.locator("#discover-key" if self.discovery else "#join-token").input_value()
        pattern = "join_[a-zA-Z0-9]{30,128}" if self.discovery else "[a-zA-Z0-9]{20,128}"
        require(bool(re.fullmatch(pattern, token)), "unexpected credential format")
        return token

    def online(self, with_drivers):
        def status():
            record = self.api("onboarding/" + self.node_id)
            state = self.api("state")
            node = next(n for n in state["nodes"] if n["id"] == self.node_id)
            if record["phase"] != "online" or not node["online"] or not node["last_seen"]:
                return None
            require(node["enrolled"] and record["node_key"] and node["version"] == "dev",
                    "identity or version missing from the authenticated heartbeat")
            require("native" in node["drivers"], "missing native capability")
            if with_drivers:
                require({"realm", "gost"} <= set(node["drivers"]), "external drivers missing in report")
            return record, node

        record, node = wait(status, "no authenticated heartbeat", timeout=50)
        expect(self.page.locator("#join-progress")).to_contain_text("已收到心跳", timeout=15000)
        expect(self.page.locator("#join-token")).to_have_count(0)
        if self.discovery:
            require(self.api("discovery")["remaining"] == 0, "discovery did not consume exactly one slot")
            expect(self.page.locator("#discover-key")).to_have_count(0, timeout=10000)
            expect(self.page.locator('[data-do="discovery-clear"]')).to_be_hidden()
            registered = self.api("state")["catalog"]["nodes"]
            require(len(registered) == 1 and registered[0]["name"] == "测试 A's $5",
                    "batch discovery changed the caller's node name")
            self.page.locator('#sheet [data-do=close]').first.click()
            self.page.locator('#sheet').wait_for(state="hidden")
            self.page.goto(self.origin + "/admin#resources", wait_until="networkidle")
        self.shot("online")
        return record["node_key"], {key: node[key] for key in
                                    ("id", "enrolled", "online", "last_seen", "version", "drivers")}

    def route(self):
        self.catalog["templates"] = [{"id": "loop", "name": "内网回显", "driver": "native",
                                      "protocol": "tcp", "meter": True, "allow": [HOST],
                                      "paths": [{"entry": self.node_id}]}]
        self.catalog["services"] = [{"id": "echo", "template_id": "loop",
                                     "target": f"{HOST}:{ECHO}", "port": ENTRY}]
        self.apply()


def ssh(vm, command, timeout=30):
    out = lab.remote(vm, command, capture_output=True, timeout=timeout)
    return out.stdout.decode("utf-8", "replace").strip()


class Terminal:
    """An actual remote interactive PTY. Only public text is echoed by its shell."""
    prompt = "__DEBIAN_LAB_READY__"
    fingerprint = "输入指纹末 8 位"
    token_prompt = "请现在签发并粘贴一次性登记令牌"

    def __init__(self, vm, command, case, target=None):
        self.vm = vm
        self.data = b""
        self.offset = 0
        self.secrets = []
        self.eof = False
        if case == "discovery":
            self.token_prompt = "请现在签发并粘贴批量发现密钥"
        shell = f'cd "$(mktemp -d)" && tty && exec env PS1={self.prompt} PS2="" /bin/sh -i'
        if case == "nosystemd":
            shell = ("exec docker run --rm --pull never -it --network none --read-only --cap-drop ALL "
                     "--security-opt no-new-privileges --tmpfs /tmp:mode=1777 "
                     "lab-shell:local /bin/sh -c '" + shell + "'")
        config = target.ssh_config if target else vm / "ssh_config"
        alias = target.alias if target else "vm"
        self.process = sp.Popen([lab.SSH, "-F", config, "-o", "ServerAliveInterval=15", "-tt", "-l",
                                 "lab" if case == "nonroot" else "root", alias, shell],
                                stdin=sp.PIPE, stdout=sp.PIPE, stderr=sp.STDOUT)
        self.read(self.prompt, timeout=10)
        self.tty = re.search(rb"/dev/pts/[0-9]+", self.data).group().decode()
        self.send(command)

    def send(self, text):
        self.process.stdin.write(text.encode() + (b"" if text.endswith("\n") else b"\n"))
        self.process.stdin.flush()

    def hidden(self, token):
        stty = ssh(self.vm, "stty -a -F " + self.tty)
        require("-echo" in stty.split(), "the terminal still echoes input, refused credential")
        self.secrets.append(token)
        self.send(token)

    def read(self, *patterns, timeout=100):
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            hits = [(self.data.find(value.encode(), self.offset), value) for value in patterns]
            hits = [(n, value) for n, value in hits if n >= 0]
            if hits:
                n, value = min(hits)
                self.offset = n + len(value.encode())
                return value
            if select.select([self.process.stdout], [], [], .25)[0]:
                block = os.read(self.process.stdout.fileno(), 65536)
                if not block:
                    self.eof = True
                    if self.prompt in patterns and "认证心跳与所需驱动已确认".encode() in self.data[self.offset:]:
                        return self.prompt
                    break
                self.data += block
                self.clean(self.data)
        raise TimeoutError("SSH terminal did not reach the expected prompt")

    def clean(self, raw):
        require(all(t.encode() not in raw for t in self.secrets), "credential exposure detected")

    def confirm(self, pin):
        phase = self.read(self.fingerprint, self.prompt)
        if phase == self.fingerprint:
            require(("控制器公钥指纹 " + pin).encode() in self.data,
                    "remote controller key differs from independently computed key")
            self.send(pin[-8:])
            return self.read(self.token_prompt, self.prompt, timeout=200)
        return phase

    def finish(self):
        if not self.eof:
            self.send("exit $?")
        self.process.stdin.close()
        return self.process.wait(timeout=8)

    def close(self):
        if self.process.poll() is None:
            self.process.terminate()
            try:
                self.process.wait(timeout=5)
            except sp.TimeoutExpired:
                self.process.kill()
                self.process.wait()

    def safe_tail(self):
        data = self.data
        for credential in self.secrets:
            data = data.replace(credential.encode(), b"[redacted]")
        text = re.sub(r"[0-9A-Za-z]{20,}", "[redacted]", data.decode("utf-8", "replace"))
        return text.replace("\r", "").splitlines()[-8:]


def guest_task(*args):
    return sp.run([sys.executable, "-B", lab.SOURCE / "lab.py", *args], capture_output=True, check=True,
                  text=True, timeout=1200).stdout


@contextmanager
def machine(case, tmp, port, published):
    name = "journey-" + case + "-" + secrets.token_hex(3)
    vm = lab.VMS / name
    args = ["create", name, "--allow", str(port), "--allow", str(port + 1),
            "--publish", f"{published}:{ENTRY}"]
    if case == "fallback":
        args += ["--allow", str(port + 2)]
    if case != "untrusted":
        args += ["--ca", tmp / "ca.crt"]
    if case in ("docker", "compose", "nosystemd"):
        args += ["--docker", "--memory", "1536"]
    try:
        guest_task(*args)
        yield vm
    finally:
        if (vm / "instance.json").is_file():
            guest_task("destroy", name, "--force")


def initial(vm, case):
    checks = ssh(vm, r"""set -eu
test "$(cat /proc/1/comm)" = systemd
test -z "$(ip route show default)"
test -z "$(ip -6 route show default)"
if ip route get 203.0.113.1 >/dev/null 2>&1; then exit 1; fi
if command -v hopaxis || test -e /etc/hopaxis || test -e /var/lib/hopaxis; then exit 1; fi
if find / -xdev \( -iname '*hopaxis*' -o -iname 'join-node.sh' -o -name 'node.token' \) | grep -q .; then exit 1; fi
if command -v docker >/dev/null; then test -z "$(docker images -aq)"; fi
for name in """ + " ".join(BLOCKED) + """; do
    if timeout 2 getent ahosts "$name" >/dev/null; then exit 1; fi
done
cat /etc/debian_version
uname -m
systemctl is-system-running
ip -br link | awk '{print $1}'
""")
    if case in ("wget", "curl", "fallback"):
        remove = "wget" if case == "curl" else "curl"
        ssh(vm, f'mv /usr/bin/{remove} /root/{remove}.disabled && ! command -v {remove}')
    if case == "no-tools":
        ssh(vm, "mv /usr/bin/curl /usr/bin/wget /root/ && ! command -v wget && ! command -v curl")
    if case == "no-ca":
        ssh(vm, "mv /etc/ssl/certs/ca-certificates.crt /root/ca-bundle.off")
    if case == "nosystemd":
        # Build an ordinary, networkless container from this pristine Debian
        # guest's public OS files. The shell runs as PID 1 without systemd.
        ssh(vm, """set -eu
cd /
tar -cf - bin lib usr/bin usr/lib/aarch64-linux-gnu usr/lib/ld-linux-aarch64.so.1 etc/alternatives/awk etc/ssl/certs |
    docker import - lab-shell:local >/dev/null
test "$(docker run --rm --pull never --network none --read-only --cap-drop ALL \
    --security-opt no-new-privileges lab-shell:local /bin/sh -c 'test ! -d /run/systemd/system && command -v awk systemctl >/dev/null && echo $$')" = 1
""", timeout=120)
    tools = ssh(vm, 'for t in curl wget; do if command -v "$t" >/dev/null; then echo "$t"; fi; done')
    return {"debian": checks.splitlines()[0], "arch": checks.splitlines()[1], "pid1": "systemd",
            "system": checks.splitlines()[2], "interfaces": checks.splitlines()[3:],
            "default_routes": [], "blocked_names": list(BLOCKED), "downloaders": tools.splitlines(),
            "project_files": 0, "images": 0 if case in ("docker", "compose", "nosystemd") else None}


def local_status(vm, docker, compose):
    if not docker:
        info = ssh(vm, """set -eu
systemctl is-enabled hopaxis-node.service
systemctl is-active hopaxis-node.service
hopaxis version
systemctl show hopaxis-node.service -p MainPID --value
""").splitlines()
        require(info[:3] == ["enabled", "active", "dev"] and int(info[3]) > 1,
                "native service is not running the expected version with autostart")
        return info[3], {"enabled": True, "active": True, "version": info[2]}
    inspect = json.loads(ssh(vm, "docker inspect hopaxis-node"))[0]
    host = inspect["HostConfig"]
    config = inspect["Config"]
    require(inspect["State"]["Running"] and host["ReadonlyRootfs"] and not host["Privileged"]
            and config["User"] == "65532:65532" and "ALL" in host["CapDrop"]
            and host["RestartPolicy"]["Name"] == "unless-stopped"
            and any(rule.startswith("no-new-privileges") for rule in host["SecurityOpt"])
            and not any("docker.sock" in m["Source"] for m in inspect["Mounts"])
            and any(m["Destination"] == "/data" and m["Type"] == "volume" for m in inspect["Mounts"]),
            "Docker security or persistent volume settings differ from the requested deployment")
    label = config["Labels"].get("com.docker.compose.project")
    require(bool(label) == compose, "unexpected Docker deployment type")
    version = ssh(vm, "docker exec hopaxis-node /usr/local/bin/hopaxis version")
    require(version == "dev", "unexpected installed Docker version")
    if compose:
        ssh(vm, "grep -Eq '\"pull_policy\" *: *\"never\"' /etc/hopaxis/compose-node/compose.yaml")
    return inspect["Id"], {"version": version, "running": True, "readonly": True, "privileged": False,
                           "user": config["User"], "compose": compose, "data_volume": True}


def echo(vm, published):
    # socat is part of the official OS image. Both the Node listener and the
    # echo target live inside the guest. No extra egress is opened for testing.
    args = [lab.SSH, "-F", vm / "ssh_config", "-l", "lab", "vm",
            f"exec timeout 15 socat TCP4-LISTEN:{ECHO},bind=127.0.0.1,reuseaddr EXEC:/bin/cat"]
    with sp.Popen(args, stdin=sp.DEVNULL, stdout=sp.DEVNULL, stderr=sp.DEVNULL) as proc:
        try:
            wait(lambda: ssh(vm, f"ss -H -lnt 'sport = :{ECHO}'"), "echo target not listening", timeout=6)
            payload = os.urandom(65536)
            with socket.create_connection((HOST, published), timeout=6) as client:
                client.sendall(payload)
                with client.makefile("rb") as result:
                    require(result.read(len(payload)) == payload, "forwarded TCP payload did not match")
            require(proc.wait(timeout=5) == 0, "test echo did not terminate cleanly")
            return len(payload)
        finally:
            if proc.poll() is None:
                proc.terminate()


def interrupted_credential(panel, term, vm, command, case, target, record):
    # Disconnect before the credential is consumed. The unregistered service
    # and its private identity survive while the controller's real TTL elapses.
    expired = panel.issue() if case == "expired" else ""
    if expired:
        record["expires_at"] = panel.api("onboarding/" + ID)["expires_at"]
    term.process.stdin.write(b"\x03")
    term.process.stdin.flush()
    term.read(term.prompt, timeout=12)
    term.close()
    record["interrupted_before_token"] = True
    if expired:
        guest_task("stop", vm.name)
        print("  Waiting for the original credential to expire on the controller", flush=True)
        wait(lambda: panel.api("onboarding/" + ID)["phase"] == "expired", "credential did not expire",
             timeout=660, interval=5)
        expect(panel.page.locator("#join-token")).to_have_count(0, timeout=12000)
        panel.shot("expired")
        guest_task("start", vm.name)
        record["resumed_after_poweroff"] = True
    resumed = Terminal(vm, command, case, target)
    try:
        require(resumed.confirm(panel.pin) == resumed.token_prompt, "unable to continue interrupted install")
        if expired:
            resumed.hidden(expired)
            phase = resumed.read(resumed.token_prompt, resumed.prompt, timeout=85)
            require(phase == resumed.token_prompt and "控制器拒绝登记".encode() in resumed.data,
                    "expired credential did not trigger retry")
            record["rejected_at"] = datetime.now(timezone.utc).isoformat()
        return resumed
    except BaseException:
        resumed.close()
        raise


def inspect_logs(vm, term, docker, tmp):
    command = "journalctl --no-pager -u hopaxis-node.service -u docker.service --output=cat; " \
              "cat /root/.bash_history /root/.sh_history 2>/dev/null || :"
    if docker:
        command += "; docker logs hopaxis-node 2>&1"
    term.clean(ssh(vm, command).encode())
    term.clean((tmp / "controller.log").read_bytes())
    term.clean(term.data)


def exercise(panel, vm, case, port, published, events, record, tmp, target=None):
    docker = case in ("docker", "compose")
    command = panel.copy(case, f"https://{lab.IP}:{port+1}", f"https://{lab.IP}:{port+2}")
    record["clipboard_sha256"] = sha(command.encode())
    print("  Copied the complete panel command into a clean SSH PTY", flush=True)
    term = Terminal(vm, command, case, target)
    try:
        phase = term.confirm(panel.pin)
        if case in NEGATIVE:
            require(phase == term.prompt and term.finish() != 0, "negative case unexpectedly succeeded")
            require(panel.api("onboarding/" + ID)["phase"] == "new", "unexpected registration")
            ssh(vm, "test ! -e /etc/hopaxis && ! command -v hopaxis")
            require(not events if case in ("nonroot", "nosystemd", "untrusted", "no-tools", "no-ca") else bool(events),
                    "unexpected access to the mirror")
            reason = {"nosystemd": "未运行 systemd", "nonroot": "sudo -i", "missing": "没有取得可信 SHA256SUMS",
                      "tamper": "join-node.sh 摘要不符", "untrusted": "SSL certificate",
                      "no-ca": "缺少 ca-certificates", "no-tools": "curl 或 GNU wget"}[case]
            rejection = term.safe_tail()
            require(any(reason in line for line in rejection), "the expected failure reason did not appear")
            record["rejection"] = [line for line in rejection if reason in line]
            if case == "nosystemd":
                record["target"] = {"pid1": "sh", "network": "none", "runtime": "Docker", "systemctl_present": True}
            return
        require(phase == term.token_prompt, "installer exited before asking for the credential")
        if case in ("interrupted", "expired"):
            term = interrupted_credential(panel, term, vm, command, case, target, record)
        print("  Verified controller key, issuing a credential at the hidden prompt", flush=True)
        current = panel.issue()
        require(current not in term.secrets, "expired credential was reused")
        term.hidden(current)
        for _ in range(4):
            term.clean(lab.remote(vm, "cat /proc/[0-9]*/cmdline /proc/[0-9]*/environ 2>/dev/null || :",
                                  capture_output=True, timeout=6).stdout)
        require(term.read(term.prompt, term.token_prompt, timeout=150) == term.prompt,
                "installer requested an unexpected replacement credential")
        require(term.finish() == 0, "installer returned a failure")
        inspect_logs(vm, term, docker, tmp)
        term.clean(command.encode())
        (panel.evidence / "command.txt").write_bytes(command.encode())
        record["hidden_inputs"] = len(term.secrets)
        if case == "expired":
            record["rejected_expired_token"] = True
        record["secret_checks"] = ["terminal", "clipboard", "guest argv and environment samples",
                                   "guest history and service logs", "controller log"]
        node_key, record["heartbeat"] = panel.online(case in ("drivers", "fallback"))
        process, record["runtime"] = local_status(vm, docker, case == "compose")
        panel.route()
        record["forwarded_bytes"] = echo(vm, published)
        if case in ("native", "docker", "compose"):
            again = Terminal(vm, command, case)
            try:
                require(again.confirm(panel.pin) == again.prompt and again.finish() == 0,
                        "repeating the registered command did not preserve the current node")
            finally:
                again.close()
            require(local_status(vm, docker, case == "compose")[0] == process
                    and panel.api("onboarding/" + ID)["node_key"] == node_key,
                    "repeat replaced a running service or its identity")
            record["repeat_preserved_process_and_identity"] = True
            guest_task("stop", vm.name)
            before = panel.api("onboarding/" + ID)["last_seen"]
            guest_task("start", vm.name)

            def restarted():
                state = panel.api("onboarding/" + ID)
                return state["last_seen"] if state.get("online") and state["last_seen"] > before else None
            record["post_boot_heartbeat"] = wait(restarted, "startup did not produce a new heartbeat", timeout=50)
            require(panel.api("onboarding/" + ID)["node_key"] == node_key, "restart changed the node key")
            instance, _ = local_status(vm, docker, case == "compose")
            if docker:
                require(instance == process, "reboot replaced the existing Docker container")
                record["retained_container"] = True
            record["after_reboot_bytes"] = echo(vm, published)
        ok = {e["path"].split("/")[-1] for e in events if e["status"] == 200}
        required = {"SHA256SUMS", "join-node.sh"}
        required.update({"load-image.sh", "hopaxis-docker-linux-arm64.tar.gz"} if docker else
                        {"install.sh", "hopaxis-linux-arm64", "hopaxis-node.service"})
        if case in ("drivers", "fallback"):
            required.add("hopaxis-drivers-linux-arm64.tar.gz")
        require(required <= ok and not any(e.get("rejected") for e in events),
                "incomplete or unauthorized download sequence")
        if case == "fallback":
            failed = {e["path"].split("/")[-1] for e in events if e["status"] == 404}
            require(required <= failed, "primary mirror was not tried for every stage")
    except Exception:
        print("  Last terminal messages", term.safe_tail(), flush=True)
        raise
    finally:
        term.close()


def check_downloads(record, releases):
    manifest = (releases / "dev/SHA256SUMS").read_bytes()
    require(sha(manifest) == record["manifest"], "controller manifest changed during the test")
    trusted = {name.removeprefix("*").removeprefix("./"): checksum
               for checksum, name in (line.split() for line in manifest.decode().splitlines() if line.strip())}
    trusted["SHA256SUMS"] = record["manifest"]
    successful = []
    for event in record["downloads"]:
        require(not event.get("rejected"), "unexpected credentials or path at anonymous release mirror")
        if event["status"] != 200:
            continue
        name = event["path"].split("/")[-1]
        require(name in trusted and event.get("sha256") == trusted[name], "served bytes differ from approved release")
        require(event["client"] in ("curl", "Wget"), "unrecognized release downloader")
        successful.append(name)
    require(successful[:2] == ["SHA256SUMS", "join-node.sh"], "unexpected first two successful downloads")
    record["verified_response_hashes"] = len(successful)


def run_case(case, binary, releases, digest, port, published):
    evidence = lab.ROOT / "evidence" / case
    evidence.mkdir(mode=0o700, exist_ok=True, parents=True)
    record = dict(case=case, passed=False, version="dev", manifest=digest, downloads=[],
                  started=datetime.now(timezone.utc).isoformat())
    print(f"[{case}] Starting clean Debian ARM64 guest", flush=True)
    try:
        with tempfile.TemporaryDirectory(prefix="test-", dir=lab.ROOT) as work, ExitStack() as stack:
            tmp = Path(work)
            pin = certificates(tmp)
            target = None
            if case == "jump":
                from ssh_hosts import ssh_hosts
                hosts = stack.enter_context(ssh_hosts(ca=tmp / "ca.crt", ix_allow=[port, port + 1],
                                                     ix_publish=[(published, ENTRY)]))
                target = hosts.ix_via_front
                vm = target.vm
                record["terminal_over_proxyjump"] = True
            else:
                vm = stack.enter_context(machine(case, tmp, port, published))
            record["initial"] = initial(vm, case)
            password = stack.enter_context(controller(binary, tmp, port, releases, pin, advertise=case != "tunnel"))
            stack.enter_context(mirror(tmp, port+1, port, record["downloads"], fault=case))
            if case == "fallback":
                stack.enter_context(mirror(tmp, port+2, port, record["downloads"], fault="missing"))
            origin = f"https://{HOST}:{port}"
            if case == "tunnel":
                sp.run([lab.SSH, "-F", vm / "ssh_config", "-S", "./tunnel.sock", "-O", "forward",
                        "-L", f"{HOST}:{port+2}:{lab.IP}:{port}", "vm"], check=True, cwd=vm)
                origin = f"https://{HOST}:{port+2}"
                record["browser_over_ssh_tunnel"] = True
            page = stack.enter_context(chrome(tmp, pin, origin))
            panel = Panel(page, origin, f"https://{lab.IP}:{port}", pin, digest, evidence)
            panel.login(password, f"https://{lab.IP}:{port+1}", case)
            exercise(panel, vm, case, port, published, record["downloads"], record, tmp, target)
        if case not in NEGATIVE:
            check_downloads(record, releases)
        record["passed"] = True
    finally:
        record["finished"] = datetime.now(timezone.utc).isoformat()
        (evidence / "result.json").write_text(json.dumps(record, ensure_ascii=False, indent=2) + "\n")
    print(f"[{case}] PASS", flush=True)


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--packages", type=Path, required=True, help="trusted dev package directory")
    parser.add_argument("--sha256", required=True, help="independently trusted SHA256SUMS digest")
    parser.add_argument("--binary", type=Path, help="controller executable, default is built from source")
    parser.add_argument("--port", type=int, default=19443, help="first of three loopback HTTPS ports")
    parser.add_argument("--publish", type=int, default=33111, help="loopback test client entry")
    parser.add_argument("--case", action="append", choices=CASES, dest="cases")
    args = parser.parse_args()
    require(1024 <= args.port <= 65533 and 1024 <= args.publish <= 65535, "invalid unprivileged ports")
    require(re.fullmatch("[0-9a-f]{64}", args.sha256)
            and sha((args.packages / "SHA256SUMS").read_bytes()) == args.sha256,
            "input package manifest does not match the approved digest")
    guest_task("prepare")
    os.environ["TMPDIR"] = str(lab.TOOL / "tmp")
    failed = []
    with tempfile.TemporaryDirectory(prefix="release-", dir=lab.ROOT) as work:
        binary = Path(work) / "hopaxis"
        if args.binary:
            shutil.copy2(args.binary, binary)
        else:
            sp.run(["go", "build", "-o", binary, "./cmd/hopaxis"], cwd=REPO, check=True)
        releases = Path(work) / "releases"
        sp.run([binary, "mirror", "prepare", "--from", args.packages.resolve(), "--to", releases,
                "--version", "dev", "--sha256", args.sha256], check=True)
        for case in args.cases or ["native", "drivers", "compose", "docker"]:
            try:
                run_case(case, binary, releases, args.sha256, args.port, args.publish)
            except Exception as error:
                # Do not print raw browser errors or process output. These can
                # include values in form fields, headers or command arguments.
                detail = str(error) if isinstance(error, (AssertionError, TimeoutError)) else type(error).__name__
                location = error.__traceback__
                while location.tb_next and location.tb_next.tb_frame.f_code.co_filename == __file__:
                    location = location.tb_next
                print(f"[{case}] FAIL at journey.py:{location.tb_lineno} {detail[:160]}", flush=True)
                failed.append(case)
    if failed:
        raise SystemExit("Failed scenarios: " + ", ".join(failed))


if __name__ == "__main__":
    main()
