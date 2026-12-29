"""Exercise the released CLI roles against a temporary loopback controller."""

import contextlib
import json
import os
from pathlib import Path
import re
import secrets
import stat
import subprocess
import tempfile
import time


ROOT = Path(__file__).resolve().parents[1]


def wait(probe, process):
    deadline = time.monotonic() + 15
    while time.monotonic() < deadline:
        if process.poll() is not None:
            raise RuntimeError("test server stopped unexpectedly")
        result = probe()
        if result:
            return result
        time.sleep(0.2)
    raise TimeoutError("local server did not become ready")


def check(work):
    binary = work / "hopaxis"
    env = {k: v for k, v in os.environ.items() if not k.startswith("HOPAXIS_")}
    env.update(GOPROXY="off", NO_PROXY="*", no_proxy="*")
    subprocess.run(["go", "build", "-o", binary, "./cmd/hopaxis"],
                   cwd=ROOT, check=True, env=env, timeout=120)
    ctl, node = work / "controller", work / "node"
    initial = ctl / "admin-password"
    replacement = work / "new-password"
    replacement.write_text(secrets.token_urlsafe(24) + "\n")

    def run(*args, stdin=None, ok=True):
        result = subprocess.run([binary, *args], cwd=work, env=env, capture_output=True,
                                input=stdin, timeout=15)
        if (result.returncode == 0) != ok:
            raise RuntimeError(f"{args[0]} returned {result.returncode}: {result.stderr.decode()}")
        return result.stdout

    @contextlib.contextmanager
    def process(role, *args):
        log = work / (role + ".log")
        with log.open("wb") as output:
            child = subprocess.Popen([binary, role, *args], env=env, cwd=work,
                                     stdout=output, stderr=output)
            try:
                yield child, log
            finally:
                child.terminate()
                try:
                    child.wait(timeout=15)
                except subprocess.TimeoutExpired:
                    child.kill()
                    child.wait()
                    raise

    @contextlib.contextmanager
    def controller(data, password):
        with process("controller", "--listen", "127.0.0.1:0", "--data", data) as (proc, log):
            def endpoint():
                return re.search(r"Controller (https://127\.0\.0\.1:\d+)\s+\S+ ([0-9a-f]{64})",
                                 log.read_text())

            address, pin = wait(endpoint, proc).groups()
            flags = ["--controller", address, "--fingerprint", pin]

            def admin(action, *args, secret=password, ok=True):
                raw = run("admin", *flags, "--password-file", secret,
                          "--action", action, *args, ok=ok)
                return json.loads(raw) if raw else None

            yield admin, flags

    snapshot = work / "backup.db"
    with controller(ctl, initial) as (admin, flags):
        state = admin("state")
        assert state["revision"] == 0 and state["fingerprint"] == flags[-1]
        run("admin", "--controller", flags[1], "--fingerprint", "0" * 64,
            "--password-file", initial, ok=False)
        catalog = work / "catalog.json"
        catalog.write_text(json.dumps({"nodes": [{"id": "edge", "address": "127.0.0.1"}]}))
        plan = admin("plan", "--revision", "0", "--catalog", catalog)
        assert admin("state")["revision"] == 0
        job = admin("apply", "--id", plan["id"])["job"]
        assert job["status"] == "succeeded" and job["revision"] == 1
        assert admin("apply", "--id", plan["id"])["job"] == job
        assert admin("job", "--id", job["id"]) == job
        admin("plan", "--revision", "0", "--catalog", catalog, ok=False)
        assert admin("audit")
        print("PASS pinned state, preview, apply, retry, stale revision, job and audit", flush=True)

        saved = work / "token"
        assert admin("enroll", "--id", "edge", "--out", saved) is None
        token = saved.read_bytes()
        assert len(token.strip()) >= 20
        assert run("token", "--data", node, stdin=token) == b""
        run("token", "--data", node, stdin=b"short\n", ok=False)
        imported = node / "enrollment-token"
        assert imported.read_bytes() == token
        with process("node", *flags, "--id", "edge", "--data", node,
                     "--token-file", imported) as (child, _):
            wait(lambda: admin("state")["nodes"][0]["online"], child)
            admin("backup", "--out", snapshot)
            assert snapshot.read_bytes().startswith(b"SQLite format 3\x00")
            admin("backup", "--out", snapshot, ok=False)
        for path in (saved, imported, initial, snapshot):
            assert stat.S_IMODE(path.stat().st_mode) == 0o600
        run("passwd", "--data", ctl, stdin=replacement.read_bytes(), ok=False)
        print("PASS private token, enrollment, online Node, backup and password lock", flush=True)

    run("passwd", "--data", ctl, stdin=replacement.read_bytes())
    with controller(ctl, replacement) as (admin, flags):
        admin("state", secret=initial, ok=False)
        assert admin("state")["revision"] == 1
    restored = work / "restored"
    run("restore", "--from", snapshot, "--data", restored)
    with controller(restored, initial) as (admin, restored_flags):
        assert restored_flags[-1] == flags[-1]
        assert admin("state")["nodes"][0]["enrolled"]
    print("PASS offline password replacement and restoration of backed-up identity", flush=True)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="hopaxis-cli-") as directory:
        check(Path(directory))
