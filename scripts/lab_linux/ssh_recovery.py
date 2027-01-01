#!/usr/bin/env python3
"""Real Debian SSH cancellation, controller recovery, conflicts and per-row retries."""
import argparse
from contextlib import contextmanager, ExitStack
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
import ssh_journey as ssh
from ssh_hosts import ssh_hosts


def stages(task):
    return [s["stage"] for s in task["steps"]]


def mapping(host, guest_port, local_port, *, enabled):
    # Act only on this fixture's SSH control socket. The guest has no NIC
    # and this never modifies a firewall, VM disk or system network route.
    operation = "forward" if enabled else "cancel"
    target = f"{lab.IP}:{guest_port}:127.0.0.1:{local_port}"
    sp.run([lab.SSH, "-F", host.ssh_config, "-S", "./tunnel.sock", "-O", operation,
            "-R", target, "vm"], cwd=host.vm, check=True, capture_output=True)
    if not enabled:
        j.wait(lambda: not host.run(f"ss -H -lnt 'sport = :{guest_port}'"),
               "private forwarding port was not withdrawn", timeout=6)


def clean_transfer(host):
    # The real SSH shell can take a short time to notice its peer is gone.
    def settled():
        return host.run("""if test -z "$(find /tmp -maxdepth 1 -name 'hopaxis-transfer.*' -print -quit)" &&
            { test ! -e /run/hopaxis-join.lock || flock -n /run/hopaxis-join.lock true; }; then echo yes; fi""")
    j.wait(settled, "the interrupted SSH channel did not release its private staging directory and lock",
           timeout=100, interval=1)


class Test:
    def __init__(self, args, binary, releases, work, hosts, evidence, result):
        self.args = args
        self.binary = binary
        self.releases = releases
        self.work = work
        self.hosts = hosts
        self.evidence = evidence
        self.result = result
        self.pin = j.certificates(work)
        self.origin = f"https://{j.HOST}:{args.port}"
        self.manager = f"https://{lab.IP}:{args.port}"
        self.policy = work / "targets.json"
        self.policy.write_text(json.dumps({"parallel": 1, "hosts": [
            ssh.grant("direct", hosts.front, node="front"),
            ssh.grant("jump", hosts.jump, jump_only=True),
            ssh.grant("jump-ix", hosts.ix_via_front, jump="jump", node="ix"),
        ]}))
        self.catalog = {"nodes": [{"id": name, "name": name, "address": f"127.0.0.{n+1}",
                                   "bind": j.HOST, "pool": str(j.ENTRY)}
                                  for n, name in enumerate(["front", "ix"])]}
        self.rows = {
            "front": dict(node="front", target="direct", mode="native", controller=self.manager,
                          credentials={"host": {"private_key": hosts.front.key.read_text()}}),
            "ix": dict(node="ix", target="jump-ix", mode="native", controller=self.manager,
                       credentials=ssh.credentials(hosts)[1]),
        }

    def mark(self, step, **fields):
        print("  " + step, flush=True)
        self.result["events"].append({"at": relay.now(), "step": step, **fields})

    @contextmanager
    def controller(self):
        with ExitStack() as stack:
            password = stack.enter_context(j.controller(self.binary, self.work, self.args.port,
                                                        self.releases, self.pin, ssh_targets=self.policy))
            page = stack.enter_context(j.chrome(self.work, self.pin, self.origin))
            self.panel = j.Panel(page, self.origin, self.manager, self.pin, self.args.sha256, self.evidence)
            ssh.login(self.panel, password)
            self.api = self.panel.api
            self.panel.catalog = self.catalog
            j.require(self.api(ssh.BASE)["parallel"] == 1, "expected one running SSH task at a time")
            yield

    def check_credentials(self):
        # Check each controller lifetime, including the first one whose log
        # is about to be closed. Do not keep a copy of host material on disk.
        fragments = []
        for row in self.rows.values():
            for auth in row["credentials"].values():
                fragments.append(auth["private_key"].splitlines()[1].encode())
                if auth.get("passphrase"):
                    fragments.append(auth["passphrase"].encode())
        for filename in ("controller.log", "data/controller.db", "data/controller.db-wal"):
            path = self.work / filename
            if path.exists():
                contents = path.read_bytes()
                j.require(all(value not in contents for value in fragments), "SSH login data retained")

    def preview(self, *nodes, rejected=False):
        body = {"version": "dev", "digest": self.args.sha256, "authorized": True,
                "rows": [self.rows[node] for node in nodes]}
        preview = self.api(ssh.BASE + "/preview", body)
        if not rejected:
            j.require(preview["review"] and all(not item.get("error") for item in preview["rows"]),
                      "fresh SSH preflight did not pass")
        return preview

    def submit(self, preview):
        rows = [self.rows[r["node"]] for r in preview["rows"]]
        return ssh.apply(self.panel, preview, rows)

    def task(self, job):
        return next(t for t in self.api(ssh.BASE)["tasks"] if t["id"] == job)

    def at(self, job, stage):
        def reached():
            task = self.task(job)
            if task["steps"][-1]["stage"] == stage:
                return task
            j.require(task["status"] not in ("failed", "cancelled", "succeeded"),
                      "task finished before expected stage " + stage)
        return j.wait(reached, "did not observe SSH stage " + stage, timeout=75, interval=.25)

    def finish(self, ids):
        return j.wait(lambda: ssh.terminal(self.panel, ids), "SSH job did not settle", 165, interval=.4)

    def cancel(self, job, node):
        self.api(f"{ssh.BASE}/{job}/cancel", {"node": node})
        task = self.finish([job])[0]
        j.require(task["status"] == "cancelled" and "cancelling" in stages(task), "cancellation not acknowledged")
        return task

    def node(self, node):
        return self.api("onboarding/" + node)

    def ledger(self, filename):
        page = self.panel.page
        page.goto(self.origin + "/admin#ssh-installs")
        page.reload(wait_until="networkidle")
        page.locator("#ssh-ledger article").first.wait_for()
        self.panel.shot(filename)

    def first_boot(self):
        self.panel.apply()
        # Preflight both while the single worker slot is still available.
        first = self.preview("front")
        queued = self.preview("ix")
        mapping(self.hosts.front, self.args.port, self.args.port, enabled=False)
        front_id = self.submit(first)[0]
        active = self.at(front_id, "credential")
        j.require(self.node("front")["phase"] == "pending", "missing unconsumed credential")
        pid, _ = j.local_status(self.hosts.front.vm, False, False)
        ix_id = self.submit(queued)[0]
        j.require(self.task(ix_id)["status"] == "queued", "the second task was not queued")
        self.ledger("queue")
        cancelled = self.cancel(ix_id, "ix")
        j.require("connect" not in stages(cancelled) and self.node("ix")["phase"] == "new",
                  "queued task contacted or enrolled the second machine")
        self.hosts.ix.run("test ! -e /etc/hopaxis && ! command -v hopaxis")
        self.mark("Queued task cancelled before SSH connection", active=stages(active),
                  cancelled=stages(cancelled))
        j.require(self.task(front_id)["status"] == "verifying", "not restarting during active enrollment")
        return front_id, ix_id, pid

    def after_restart(self, front_id, ix_id, pid):
        stopped = self.finish([front_id])[0]
        j.require(stopped["status"] == "failed" and "重新预检" in stopped.get("error", ""),
                  "controller restart did not require a new authenticated preflight")
        j.require(self.task(ix_id)["status"] == "cancelled", "cancelled task revived after controller restart")
        j.require(self.node("front")["phase"] == "new", "restart did not withdraw the unconsumed credential")
        j.require(j.local_status(self.hosts.front.vm, False, False)[0] == pid,
                  "controller restart replaced the pending Node process")
        self.mark("Restart reconciled the interrupted job and withdrew its unconsumed credential",
                  stages=stages(stopped))
        mapping(self.hosts.front, self.args.port, self.args.port, enabled=True)
        clean_transfer(self.hosts.front)
        self.ledger("restart")

    def existing_config(self):
        # This is a new, disposable IX which has not yet received a package.
        # Keep this fixture's file, including its original bytes and mode.
        ix = self.hosts.ix
        marker = ("LAB_PRESERVE=" + secrets.token_hex(12) + "\n").encode()
        ix.run("test ! -e /etc/hopaxis && mkdir -m 0700 /etc/hopaxis")
        ix.put(marker, "/etc/hopaxis/node.env")
        rejected = self.preview("ix", rejected=True)
        j.require(not rejected["review"] and "禁止覆盖" in rejected["rows"][0].get("error", ""),
                  "an existing configuration was offered fresh installation")
        j.require(ix.run("sha256sum /etc/hopaxis/node.env").split()[0] == j.sha(marker)
                  and ix.run("stat -c %a /etc/hopaxis/node.env") == "600",
                  "preflight changed the existing file")
        ix.run("test ! -e /root/lab-original && test ! -e /usr/local/bin/hopaxis && mv /etc/hopaxis /root/lab-original")
        self.mark("Existing IX configuration rejected and preserved", original_sha256=j.sha(marker))
        return j.sha(marker)

    def partial_batch(self, pid):
        preview = self.preview("front", "ix")
        j.require(preview["rows"][0]["environment"]["resume"], "interrupted host was not recognized")
        # Both checks passed. Now remove exactly the jump-to-IX SSH mapping.
        mapping(self.hosts.front, 2222, self.hosts.ix.port, enabled=False)
        try:
            ids = self.submit(preview)
            tasks = {t["node"]: t for t in self.finish(ids)}
            j.require(tasks["front"]["status"] == "succeeded" and tasks["ix"]["status"] == "failed",
                      "partial batch result did not isolate the unreachable host")
            j.require("transfer" not in stages(tasks["ix"]) and self.node("ix")["phase"] == "new",
                      "disconnected IX received an unexpected grant")
            state = self.node("front")
            j.require(state["online"] and state["node_key"] and state["last_seen"]
                      and j.local_status(self.hosts.front.vm, False, False)[0] == pid,
                      "the interrupted installation lost its active process")
            self.mark("Same batch resumed the front and rejected the disconnected IX",
                      front=stages(tasks["front"]), ix=stages(tasks["ix"]))
            self.ledger("partial-batch")
            return state["node_key"]
        finally:
            mapping(self.hosts.front, 2222, self.hosts.ix.port, enabled=True)

    def cancel_pending(self):
        preview = self.preview("ix")
        mapping(self.hosts.ix, self.args.port, self.args.port, enabled=False)
        try:
            job = self.submit(preview)[0]
            self.at(job, "credential")
            pid, _ = j.local_status(self.hosts.ix.vm, False, False)
            j.require(self.node("ix")["phase"] == "pending", "credential not issued before cancellation")
            cancelled = self.cancel(job, "ix")
            j.require(self.node("ix")["phase"] == "new" and "credential" in stages(cancelled),
                      "cancellation did not withdraw its own credential")
            self.mark("Running IX task cancelled after credential issuance", cancelled=stages(cancelled))
        finally:
            mapping(self.hosts.ix, self.args.port, self.args.port, enabled=True)
        clean_transfer(self.hosts.ix)
        return pid

    def retry(self, original_front_key, pid, original_file):
        preview = self.preview("ix")
        j.require(preview["rows"][0]["environment"]["resume"], "cancelled installation was not resumable")
        installed = self.finish(self.submit(preview))[0]
        j.require(installed["status"] == "succeeded" and self.node("ix")["online"],
                  "newly authorized IX retry did not receive a heartbeat")
        j.require(j.local_status(self.hosts.ix.vm, False, False)[0] == pid,
                  "retry replaced the running IX process")
        j.require(self.node("front")["node_key"] == original_front_key, "retry affected the enrolled peer")
        j.require(self.hosts.ix.run("sha256sum /root/lab-original/node.env").split()[0] == original_file,
                  "previously preserved configuration changed")
        self.mark("IX re-preflight and retry succeeded without replacing either Node", stages=stages(installed))
        self.panel.catalog["templates"] = [{"id": "echo", "name": "恢复验证", "protocol": "tcp",
                                            "driver": "native", "allow": [j.HOST],
                                            "paths": [{"entry": node} for node in ("front", "ix")]}]
        self.panel.catalog["services"] = [{"id": "test", "template_id": "echo",
                                           "target": f"{j.HOST}:{j.ECHO}", "port": j.ENTRY}]
        self.panel.apply()
        for index, host in enumerate((self.hosts.front, self.hosts.ix)):
            name = ("front", "ix")[index]
            status = self.node(name)
            j.require(status["online"] and status["version"] == "dev", "missing final heartbeat")
            self.mark("Verified recovered Node", node=name, heartbeat=status["last_seen"],
                      tcp_bytes=j.echo(host.vm, self.args.publish + index))
        blocked = self.preview("front", "ix", rejected=True)
        j.require(not blocked["review"] and all(r.get("error") for r in blocked["rows"]),
                  "a registered Node was offered a replacement deployment")
        records = self.api(ssh.BASE)["tasks"]
        ssh.redaction(self.hosts, self.work, [records, self.result])
        self.ledger("recovered")
        self.mark("Both enrolled identities reject repeat SSH installation", tasks=len(records))


def run(args, evidence, result):
    with relay.verified_release(args) as (binary, releases), \
            tempfile.TemporaryDirectory(prefix="test-ssh-recovery-", dir=lab.ROOT) as work, \
            ssh_hosts(allow=[args.port], ix_allow=[args.port],
                      front_publish=[(args.publish, j.ENTRY)], ix_publish=[(args.publish+1, j.ENTRY)]) as hosts:
        for host in (hosts.front, hosts.ix):
            j.initial(host.vm, "ssh")
        check = Test(args, binary, releases, Path(work), hosts, evidence, result)
        with check.controller():
            first, second, pid = check.first_boot()
        check.check_credentials()
        with check.controller():
            check.after_restart(first, second, pid)
            marker = check.existing_config()
            key = check.partial_batch(pid)
            ix_pid = check.cancel_pending()
            check.retry(key, ix_pid, marker)
        check.check_credentials()
        result["credential_scan_across_restart"] = True


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--packages", type=Path, required=True)
    parser.add_argument("--sha256", required=True)
    parser.add_argument("--binary", type=Path)
    parser.add_argument("--port", type=int, default=19469)
    parser.add_argument("--publish", type=int, default=33123)
    args = parser.parse_args()
    j.require(1024 <= args.port <= 65535 and 1024 <= args.publish <= 65534, "invalid loopback ports")
    j.guest_task("prepare")
    os.environ["TMPDIR"] = str(lab.TOOL / "tmp")
    evidence = lab.ROOT / "evidence/ssh-recovery"
    evidence.mkdir(parents=True, exist_ok=True)
    result = dict(case="ssh-recovery", started=relay.now(), manifest=args.sha256, events=[], passed=False)
    try:
        run(args, evidence, result)
        result["passed"] = True
    except Exception as error:
        trace = error.__traceback__
        while trace.tb_next and trace.tb_next.tb_frame.f_code.co_filename == __file__:
            trace = trace.tb_next
        message = str(error) if isinstance(error, (AssertionError, TimeoutError)) else type(error).__name__
        raise SystemExit(f"SSH recovery check failed at line {trace.tb_lineno}: {message[:180]}") from None
    finally:
        result["finished"] = relay.now()
        (evidence / "result.json").write_text(json.dumps(result, ensure_ascii=False, indent=2) + "\n")


if __name__ == "__main__":
    main()
