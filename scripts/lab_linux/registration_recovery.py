#!/usr/bin/env python3
"""Exercise first-enrollment outage, consumed-token rejection and status recovery."""
import argparse
from contextlib import ExitStack
import json
import os
from pathlib import Path
import secrets
import subprocess as sp
import sys
import tempfile

sys.dont_write_bytecode = True
import journey as j
import lab
import relay_journey as relay
from ssh_hosts import _guest


class ControlLink:
    """Only one pinned SSH forward to the lab controller, separate from business traffic."""

    def __init__(self, machine, port):
        self.machine = machine
        self.socket = machine.vm / "control.sock"
        self.port = port

    def command(self, *flags):
        sp.run([lab.SSH, "-F", self.machine.ssh_config, "-S", "./control.sock", *flags, "vm"],
               cwd=self.machine.vm, stdin=sp.DEVNULL, stdout=sp.DEVNULL, stderr=sp.DEVNULL,
               check=True, timeout=12)

    def connect(self):
        self.command("-M", "-fNT", "-R", f"{lab.IP}:{self.port}:127.0.0.1:{self.port}")
        self.machine.run(f"curl -q -fsS --max-time 5 https://{lab.IP}:{self.port}/healthz >/dev/null")

    def disconnect(self):
        self.command("-O", "exit")
        j.wait(lambda: not self.socket.exists() and
               not self.machine.run(f"ss -H -lnt 'sport = :{self.port}'"), "controller path still active", 8)
        self.machine.run(f"curl -q -sS --max-time 3 https://{lab.IP}:{self.port}/healthz >/dev/null 2>&1; test $? = 7")

    def close(self):
        if self.socket.exists():
            self.command("-O", "exit")


def cleaned(host):
    j.wait(lambda: not host.run("find /tmp /var/tmp -name 'hopaxis-*' -print -quit"),
           "installer staging data remained on the guest", timeout=12)
    host.run("test ! -s /etc/hopaxis/enrollment-token && test ! -e /etc/hopaxis/node.token")


def local(host, pin):
    return host.run(f"hopaxis node-status --data /var/lib/hopaxis/node --id {j.ID} "
                    f"--fingerprint {pin} --version dev --since 1 2>/dev/null || :")


def node(panel):
    return panel.api("onboarding/" + j.ID)


def status_shot(panel, status, filename):
    page = panel.page
    if page.locator("#sheet[open]").count():
        page.locator("#sheet [data-do=close]").first.click()
    page.reload(wait_until="networkidle")
    row = page.locator(f'[data-do="inspect-nodes"][data-id="{j.ID}"]')
    j.expect(row).to_contain_text(status)
    panel.shot(filename)


def process_check(host, term):
    term.clean(lab.remote(host.vm, "cat /proc/[0-9]*/cmdline /proc/[0-9]*/environ 2>/dev/null || :",
                          capture_output=True, timeout=6).stdout)


def enroll_during_outage(host, panel, command, link, tmp, result):
    term = j.Terminal(host.vm, command, "native")
    try:
        j.require(term.confirm(panel.pin) == term.token_prompt, "the terminal did not request first enrollment")
        pid, _ = j.local_status(host.vm, False, False)
        link.disconnect()
        token = panel.issue()
        approval = node(panel)
        j.require(approval["phase"] == "pending" and not approval["online"], "unregistered node reported online")
        term.hidden(token)
        # Observe at least two real failed enrollment connections, not just
        # a missing route or a transient UI status, before restoring the link.
        def failed_connections():
            raw = host.run("journalctl -q -u hopaxis-node --output=cat --no-pager | "
                           "grep -cE '/api/v2/node/enroll.*connection refused' || :")
            return int(raw) if int(raw) >= 2 else 0
        failures = j.wait(failed_connections, "Node did not retry the interrupted enrollment", timeout=26, interval=.5)
        process_check(host, term)
        pending = node(panel)
        j.require(pending["phase"] == "pending" and not pending["online"] and not pending.get("node_key")
                  and pending["review"] == approval["review"] and local(host, panel.pin) == "pending",
                  "an unreachable controller appeared to have enrolled the guest")
        j.expect(panel.page.locator("#join-progress")).to_contain_text("等待登记")
        link.connect()
        j.require(term.read(term.prompt, term.token_prompt, timeout=100) == term.prompt and term.finish() == 0,
                  "restoring the network needed a second command or credential")
        key, heartbeat = panel.online(False)
        j.require(len(term.secrets) == 1 and j.local_status(host.vm, False, False)[0] == pid,
                  "first enrollment replaced the running process or asked twice")
        term.clean(command.encode())
        j.inspect_logs(host.vm, term, False, tmp)
        cleaned(host)
        (panel.evidence / "command.txt").write_bytes(command.encode())
        result["enrollment"] = {"failed_connections": failures, "pending_while_disconnected": True,
                                "hidden_inputs": 1, "retained_service": True, "heartbeat": heartbeat["last_seen"]}
        print("Initial enrollment resumed in the same SSH command after a real controller outage", flush=True)
        return key, pid, token
    except Exception:
        print("  Enrollment diagnostics", term.safe_tail(), flush=True)
        raise
    finally:
        term.close()


def deny_consumed_token(second, panel, command, token, original, tmp, result):
    # The exact public command for the already enrolled ID goes to a separate,
    # clean, disposable VM. Only the protected terminal ever receives the token.
    term = j.Terminal(second.vm, command, "native")
    try:
        j.require(term.confirm(panel.pin) == term.token_prompt, "the second VM did not reach enrollment")
        term.hidden(token)
        process_check(second, term)
        next_prompt = term.read(term.token_prompt, term.prompt, timeout=60)
        j.require(next_prompt == term.token_prompt and "控制器拒绝登记".encode() in term.data,
                  "a consumed credential was accepted on a different installation")
        j.require(local(second, panel.pin) == "rejected", "the second Node did not observe a binding rejection")
        record = node(panel)
        j.require(record["online"] and record["node_key"] == original, "the original registration was changed")
        second.run("test ! -e /etc/hopaxis/.node-install/online")
        term.process.stdin.write(b"\x03")
        term.process.stdin.flush()
        term.read(term.prompt, timeout=10)
        term.close()
        cleaned(second)
        j.inspect_logs(second.vm, term, False, tmp)
        result["consumed_credential"] = {"different_clean_vm": True, "same_id": True, "rejected": True,
                                         "original_unchanged": True, "temporary_files_removed": True}
        print("Consumed credential rejected on a second clean guest; original identity retained", flush=True)
    finally:
        term.close()


def check_connection(panel, host, link, pid, key, publish, result):
    relay.start_echo(host)
    with ExitStack() as stack:
        stream = relay.Stream(publish)
        stack.callback(stream.close)
        result["before_offline_bytes"] = stream.exchange()
        link.disconnect()
        j.wait(lambda: node(panel)["phase"] == "offline", "controller did not report the outage", 55, interval=1)
        last = node(panel)["last_seen"]
        j.require(local(host, panel.pin) == "offline", "local authenticated heartbeat did not age out")
        status_shot(panel, "离线", "offline")
        additional = relay.Stream(publish)
        stack.callback(additional.close)
        result["offline_existing_bytes"] = stream.exchange()
        result["offline_new_bytes"] = additional.exchange()
        link.connect()

        def recovered():
            status = node(panel)
            if status["phase"] == "online" and status["last_seen"] > last:
                return status

        live = j.wait(recovered, "Node did not reconnect after management became reachable", 70, interval=1)
        j.require(live["node_key"] == key and j.local_status(host.vm, False, False)[0] == pid and
                  local(host, panel.pin) == "online", "reconnection changed the service or registered identity")
        status_shot(panel, "在线", "connected-again")
        result["reconnected_bytes"] = stream.exchange()
        result["connection"] = {"online_before": True, "offline_seen": True, "online_after": True,
                                "last_before": last, "last_after": live["last_seen"],
                                "retained_service_and_identity": True}
    print("Direct management outage preserved open and new TCP connections; heartbeat restored", flush=True)


def exercise(args, result, evidence):
    with relay.verified_release(args) as (binary, releases), \
            tempfile.TemporaryDirectory(prefix="test-registration-", dir=lab.ROOT) as work, ExitStack() as stack:
        tmp = Path(work)
        pin = j.certificates(tmp)
        ca = tmp / "ca.crt"
        nonce = secrets.token_hex(4)
        host = stack.enter_context(_guest("register-" + nonce, [args.port+1],
                                          [(args.publish, j.ENTRY)], ca, False, False))
        second = stack.enter_context(_guest("reject-" + nonce, [args.port, args.port+1], [], ca, False, False))
        result["initial"] = [j.initial(h.vm, "native") for h in (host, second)]
        j.require(host.fingerprint != second.fingerprint, "expected two independent guest identities")
        password = stack.enter_context(j.controller(binary, tmp, args.port, releases, pin))
        stack.enter_context(j.mirror(tmp, args.port+1, args.port, result["downloads"]))
        link = ControlLink(host, args.port)
        link.connect()
        stack.callback(link.close)
        origin = f"https://{j.HOST}:{args.port}"
        download = f"https://{lab.IP}:{args.port+1}"
        page = stack.enter_context(j.chrome(tmp, pin, origin))
        panel = j.Panel(page, origin, f"https://{lab.IP}:{args.port}", pin, args.sha256, evidence)
        panel.login(password, download)
        command = panel.copy("registration", download, "")
        result["clipboard_sha256"] = j.sha(command.encode())
        key, pid, token = enroll_during_outage(host, panel, command, link, tmp, result)
        deny_consumed_token(second, panel, command, token, key, tmp, result)
        del token
        panel.route()
        check_connection(panel, host, link, pid, key, args.publish, result)
        j.check_downloads(result, releases)


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--packages", type=Path, required=True)
    parser.add_argument("--sha256", required=True)
    parser.add_argument("--binary", type=Path)
    parser.add_argument("--port", type=int, default=19490)
    parser.add_argument("--publish", type=int, default=33250)
    args = parser.parse_args()
    j.require(1024 <= args.port <= 65534 and 1024 <= args.publish <= 65535
              and args.publish not in (args.port, args.port+1), "invalid loopback ports")
    j.guest_task("prepare")
    os.environ["TMPDIR"] = str(lab.TOOL / "tmp")
    evidence = lab.ROOT / "evidence/registration-recovery"
    evidence.mkdir(mode=0o700, parents=True, exist_ok=True)
    result = dict(case="registration-recovery", started=relay.now(), manifest=args.sha256, downloads=[], passed=False)
    try:
        exercise(args, result, evidence)
        result["passed"] = True
    except Exception as error:
        trace = error.__traceback__
        while trace.tb_next and trace.tb_next.tb_frame.f_code.co_filename == __file__:
            trace = trace.tb_next
        detail = str(error) if isinstance(error, (AssertionError, TimeoutError)) else type(error).__name__
        raise SystemExit(f"Registration recovery failed at line {trace.tb_lineno}: {detail[:180]}") from None
    finally:
        result["finished"] = relay.now()
        (evidence / "result.json").write_text(json.dumps(result, indent=2, ensure_ascii=False) + "\n")


if __name__ == "__main__":
    main()
