#!/usr/bin/env python3
"""Exercise real clipboard → SSH installs against deliberately faulty isolated mirrors.

The fixture may only expose names from an independently approved release, with
known negative variations. The guest has no host NIC or route to the Internet.
"""
import argparse
from contextlib import ExitStack, contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import re
import ssl
import subprocess
import tempfile
import threading
import time

import journey as j
import lab

BINARY = "hopaxis-linux-arm64"
MANIFEST = "SHA256SUMS"
SCRIPT = "join-node.sh"


class Fault:
    def __init__(self, packages, digest):
        self.files = packages
        self.trusted = (packages / MANIFEST).read_bytes()
        j.require(j.sha(self.trusted) == digest, "expected an independently pinned dev package")
        self.names = set(re.findall(r"^[a-f0-9]{64}  ([a-zA-Z0-9._-]+)$", self.trusted.decode(), re.M))
        self.names.add(MANIFEST)
        j.require({BINARY, SCRIPT, "hopaxis-linux-amd64"} <= self.names, "missing fixture inputs")
        self.mode = ""
        self.events = []
        self.calls = 0

    def select(self, mode):
        self.mode = mode
        self.events = []
        self.calls = 0
        self.list = self.trusted
        if mode == "legacy":
            self.list = b"".join(line for line in self.trusted.splitlines(True) if not line.endswith(b"  join-node.sh\n"))
        if mode == "wrong-elf":
            # A publisher mistake. The SHA256SUMS bytes are trusted but the
            # listed binary is *really* a different architecture.
            other = j.sha((self.files / "hopaxis-linux-amd64").read_bytes())
            self.list = re.sub(b"[0-9a-f]{64}  hopaxis-linux-arm64\n",
                               other.encode() + b"  hopaxis-linux-arm64\n", self.trusted)
        if mode in {"legacy", "wrong-elf"}:
            j.require(self.list != self.trusted, "test manifest unchanged")
        return j.sha(self.list)


@contextmanager
def server(tmp, port, fault, primary):
    tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    tls.load_cert_chain(tmp / "mirror.crt", tmp / "mirror.key")

    class Origin(ThreadingHTTPServer):
        def process_request_thread(self, conn, address):
            if primary and fault.mode == "recover" and fault.calls < 2:
                fault.calls += 1
                fault.events.append({"port": port, "status": "tls-timeout"})
                try:
                    # Read the ClientHello and never reply. A timed-out curl
                    # closes the connection, while the secondary remains live.
                    conn.settimeout(12)
                    while conn.recv(4096):
                        pass
                except OSError:
                    pass
                finally:
                    self.shutdown_request(conn)
                return
            try:
                with tls.wrap_socket(conn, server_side=True) as secure:
                    super().process_request_thread(secure, address)
            except OSError:
                conn.close()

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def do_GET(self):
            name = self.path.removeprefix("/releases/dev/")
            event = {"port": port, "status": 403}
            fault.events.append(event)
            if (name not in fault.names or name == self.path or
                    self.headers.get("Authorization") or self.headers.get("Cookie")):
                self.send_error(403)
                return
            event["path"] = self.path
            if fault.mode == "redirect":
                event["status"] = 302
                self.send_response(302)
                self.send_header("Location", f"https://{lab.IP}:{port-1}/releases/dev/{name}")
                self.end_headers()
                return
            if primary:
                event["status"] = 404
                self.send_error(404)
                return
            if name == MANIFEST:
                body = fault.list + (b"\n" if fault.mode == "bad-manifest" else b"")
            else:
                path = "hopaxis-linux-amd64" if fault.mode == "wrong-elf" and name == BINARY else name
                body = (fault.files / path).read_bytes()
                if fault.mode == "bad-program" and name == BINARY:
                    body = b"!" + body[1:]
            part = self.headers.get("Range")
            offset = 0
            if part:
                if not re.fullmatch(r"bytes=[0-9]{1,10}-", part):
                    self.send_error(416)
                    return
                event["range"] = part
                offset = int(part[6:-1])
            event.update(status=206 if offset else 200)
            self.send_response(event["status"])
            if offset:
                self.send_header("Content-Range", f"bytes {offset}-{len(body)-1}/{len(body)}")
            self.send_header("Accept-Ranges", "bytes")
            self.send_header("Content-Length", str(len(body) - offset))
            self.end_headers()
            if fault.mode == "recover" and name == BINARY and offset == 0:
                body = body[:524288]
                self.close_connection = True
            self.wfile.write(body[offset:])
            event["bytes"] = len(body) - offset

    with Origin((j.HOST, port), Handler) as srv:
        worker = threading.Thread(target=srv.serve_forever, daemon=True)
        worker.start()
        try:
            yield
        finally:
            srv.shutdown()
            worker.join(timeout=4)


def copy(panel, roots, digest, arch):
    page = panel.page
    page.locator("[name=joinArch]").select_option(arch)
    page.locator("[name=manifest]").fill(digest)
    page.locator("[name=mirrorRoot]").fill(",".join(roots))
    button = page.locator('[data-do=copy][data-id=join-recipe]')
    j.expect(button).to_be_enabled()
    shown = page.locator("#join-recipe").input_value()
    page.evaluate("navigator.clipboard.writeText('')")
    button.click()
    j.wait(lambda: page.evaluate("navigator.clipboard.readText()") == shown, "first click failed", timeout=3)
    text = page.evaluate("navigator.clipboard.readText()")
    j.require(",".join(roots) in text and digest in text and panel.pin in text and "HOPAXIS_MIRROR_ONLY=1" in text,
              "clipboard command does not match selected sources")
    return text


def exercise(panel, vm, fault, port, publish, tmp, results):
    page = panel.page
    primary = f"https://{lab.IP}:{port+2}/releases"
    backup = f"https://{lab.IP}:{port+1}/releases"
    page.locator("[name=source]").select_option("mirror")
    cases = {
        "wrong-selection": "没有已核验的 arm64",
        "unreachable": "没有取得可信 SHA256SUMS",
        "redirect": "没有取得可信 SHA256SUMS",
        "bad-manifest": "SHA256SUMS 摘要不符",
        "legacy": "受信清单缺少唯一的 join-node.sh",
        "bad-program": "SHA-256 不匹配",
        "wrong-elf": "无效的 Linux arm64 程序",
        "recover": "",
    }
    for case, reason in cases.items():
        digest = fault.select(case)
        roots = [primary] if case == "redirect" else [backup]
        if case == "unreachable":
            # No allow-list forward exists on either port in the guest.
            roots = [f"https://{lab.IP}:{port+i}/releases" for i in (3, 4)]
        if case == "recover":
            roots = [primary, backup]
            page.locator("[name=withDrivers]").check()
        command = copy(panel, roots, digest, "amd64" if case == "wrong-selection" else "auto")
        start = time.monotonic()
        result = {"case": case, "passed": False, "clipboard": j.sha(command.encode()), "downloads": fault.events}
        results.append(result)
        term = j.Terminal(vm, command, "failure")
        try:
            step = term.confirm(panel.pin)
            if reason:
                j.require(step == term.prompt and term.finish() != 0, "unexpected installation")
                j.require(any(reason in line for line in term.safe_tail()), "unclear rejection")
                result["rejection"] = reason
                j.require(panel.api("onboarding/" + j.ID)["phase"] == "new", "unexpected registration")
                j.ssh(vm, """set -eu
test ! -e /etc/hopaxis; test ! -e /var/lib/hopaxis; test ! -e /etc/systemd/system/hopaxis-node.service
! command -v hopaxis
test -z "$(find /tmp -maxdepth 1 -type d -name 'hopaxis*' -print -quit)"
""")
                if case in ("unreachable", "wrong-selection"):
                    j.require(not fault.events, "a rejected install reached an unapproved source")
                if case == "redirect":
                    j.require(fault.events and all(e["port"] == port+2 and e["status"] == 302 for e in fault.events),
                              "redirect reached the secondary origin")
                if case in ("legacy", "bad-manifest"):
                    j.require([e["path"].split("/")[-1] for e in fault.events] == [MANIFEST],
                              "download proceeded after a manifest error")
            else:
                j.require(step == term.token_prompt, "recovery did not reach the hidden input")
                term.hidden(panel.issue())
                j.require(term.read(term.prompt, term.token_prompt, timeout=150) == term.prompt and term.finish() == 0,
                          "recovered files did not install")
                j.inspect_logs(vm, term, False, tmp)
                _, result["heartbeat"] = panel.online(True)
                _, result["service"] = j.local_status(vm, False, False)
                panel.route()
                result["forwarded_bytes"] = j.echo(vm, publish)
                primary_failures = [e for e in fault.events if e["port"] == port+2]
                j.require(len(primary_failures) > 2 and fault.calls == 2 and time.monotonic() - start >= 11,
                          "primary did not time out")
                j.require(any(e.get("range") == "bytes=524288-" and e["status"] == 206 for e in fault.events),
                          "binary was not resumed from the same origin")
                j.require({e.get("path", "").split("/")[-1] for e in fault.events if e["status"] == 404} >=
                          {SCRIPT, BINARY, "install.sh", "hopaxis-node.service", "hopaxis-drivers-linux-arm64.tar.gz"},
                          "primary not tried before secondary for nested downloads")
            j.require(all(e["status"] != 403 for e in fault.events), "unexpected headers or file")
            result["duration"] = round(time.monotonic()-start, 3)
            result["passed"] = True
            print(case, "PASS", result["duration"], flush=True)
        except Exception:
            print(case, "FAIL", term.safe_tail(), flush=True)
            raise
        finally:
            term.close()


def main():
    os.umask(0o077)
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--binary", required=True, type=Path)
    p.add_argument("--packages", required=True, type=Path)
    p.add_argument("--sha256", required=True)
    p.add_argument("--port", type=int, default=19510)
    p.add_argument("--publish", type=int, default=32010)
    args = p.parse_args()
    binary = args.binary.resolve()
    fault = Fault(args.packages.resolve(), args.sha256)
    j.guest_task("prepare")
    evidence = lab.ROOT / "evidence" / "failure-paths"
    evidence.mkdir(mode=0o700, parents=True, exist_ok=True)
    results = {"manifest": args.sha256, "cases": []}
    try:
        with tempfile.TemporaryDirectory(dir=lab.ROOT) as work, ExitStack() as stack:
            tmp = Path(work)
            releases = tmp / "releases"
            subprocess.run([binary, "mirror", "prepare", "--from", args.packages.resolve(), "--to", releases,
                            "--version", "dev", "--sha256", args.sha256], check=True)
            port = args.port
            pin = j.certificates(tmp)
            vm = stack.enter_context(j.machine("fallback", tmp, port, args.publish))
            results["initial"] = j.initial(vm, "negative")
            password = stack.enter_context(j.controller(binary, tmp, port, releases, pin))
            stack.enter_context(server(tmp, port+1, fault, False))
            stack.enter_context(server(tmp, port+2, fault, True))
            origin = f"https://{j.HOST}:{port}"
            page = stack.enter_context(j.chrome(tmp, pin, origin))
            panel = j.Panel(page, origin, f"https://{lab.IP}:{port}", pin, args.sha256, evidence)
            panel.login(password, f"https://{lab.IP}:{port+1}")
            exercise(panel, vm, fault, port, args.publish, tmp, results["cases"])
    finally:
        (evidence / "result.json").write_text(json.dumps(results, ensure_ascii=False, indent=2) + "\n")


if __name__ == "__main__":
    main()
