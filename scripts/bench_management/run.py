#!/usr/bin/env python3
"""Single-node Linux management-NIC measurements on disposable internal Docker networks.

This fixture does not publish ports, change host networking, or use the Docker socket
inside a container. The only host mounts are read-only benchmark executables.
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
import hashlib
import json
import os
from pathlib import Path
import secrets
import signal
import subprocess
import threading
import time

from build import DEFAULT

CASES = {
    "light": ("light", 0, 0), "full": ("full", 0, 0),
    "idle100": ("light", 100, 0), "busy10": ("light", 10, 10),
    "busy100": ("light", 100, 100), "part1000": ("light", 1000, 10)
}
stop = threading.Event()


def docker(*args, data=None, check=True):
    result = subprocess.run(["docker", *args], input=data, stdout=subprocess.PIPE, timeout=150)
    if check:
        result.check_returncode()
    return result.stdout


def interrupted(*_):
    stop.set()


def wait(seconds):
    if stop.wait(seconds):
        raise InterruptedError()


def watch(stack, container, path, seconds):
    log = stack.enter_context(path.open("wb"))
    proc = subprocess.Popen(["docker", "exec", container, "/probe", "watch", str(seconds)], stdout=log)
    stack.callback(proc.wait, 10)
    stack.callback(proc.terminate)
    return proc


def write(path, values):
    path.write_text(json.dumps(values, ensure_ascii=False, indent=2) + "\n")


def run(opts, version, case):
    if stop.is_set():
        return
    profile, count, active = CASES[case]
    out = opts.out / f"{version}-{case}"
    out.mkdir(parents=True, exist_ok=False)
    net = "hx-m-" + secrets.token_hex(7)
    ctrl = net + "-ctl"
    node = net + "-edge"
    cmd = ["--network", net, "--cap-drop", "ALL", "--security-opt=no-new-privileges",
           "--tmpfs", "/tmp:rw,nosuid,nodev,noexec,size=16m", "--ulimit", "nofile=16384:16384",
           "-e", "GOMAXPROCS=2", "--pull", "never", "--label", f"hopaxis.management.lab={net}"]
    if opts.http1:
        cmd.extend(["-e", "GODEBUG=http2server=0,http2client=0"])
    binary = opts.bin / version
    agent = opts.bin / "agent"
    for src, dst in ((binary, "/hopaxis"), (agent, "/probe")):
        assert src.resolve().is_file() and os.access(src, os.X_OK)
        cmd.extend(["--mount", f"type=bind,src={src.resolve()},dst={dst},readonly"])

    def step(stage, **values):
        record = dict(stage=stage, version=version, case=case, utc=time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), **values)
        with (out / "events.jsonl").open("a") as log:
            print(json.dumps(record), file=log)
        print(record["utc"], version, case, stage, flush=True)

    with ExitStack() as stack:
        step("prepare", net=net, image=opts.image, seconds=opts.seconds, profile=profile,
             http1=opts.http1, poll=opts.poll_only, rules=count, active=active, sha256=hashlib.sha256(binary.read_bytes()).hexdigest())
        docker("network", "create", "--internal", "--label", f"hopaxis.management.lab={net}", net)
        stack.callback(docker, "network", "rm", net, check=False)
        assert docker("network", "inspect", net, "-f", "{{.Internal}}").strip() == b"true"

        def start(name, *args):
            docker("run", "-d", "--name", name, *cmd, opts.image, *args)
            stack.callback(docker, "rm", "-f", name, check=False)

        def sample(name):
            return json.loads(docker("exec", name, "/probe", "sample"))

        start(ctrl, "/hopaxis", "controller", "--data", "/state", "--listen", "0.0.0.0:9443",
              "--advertise", f"https://{ctrl}:9443", "--profile", profile)
        secret = docker("exec", ctrl, "/probe", "configure", "-1")
        assert len(secret.splitlines()) == 2
        start(node, "sh", "-ec", 'while [ ! -e /tmp/start ]; do sleep 0.1; done; '
              f'exec /hopaxis node --data /state --controller https://{ctrl}:9443 --id edge '
              '--fingerprint "$(cat /tmp/pin)" --token-file /tmp/token')
        step("before_first_enrollment", node=sample(node))
        docker("exec", "-i", node, "sh", "-ec", 'umask 077; read -r pin; read -r token; '
               'echo "$pin" > /tmp/pin; echo "$token" > /tmp/token; touch /tmp/start', data=secret)
        del secret
        docker("exec", ctrl, "/probe", "configure", "0")
        step("enrolled", node=sample(node))
        if count:
            docker("exec", "-d", node, "/probe", "echo")
            docker("exec", ctrl, "/probe", "configure", str(count))
        if active:
            docker("exec", "-d", node, "/probe", "load", str(active))
            for _ in range(40):
                obs = sample(node)
                if obs.get("echo", {}).get("roundtrips", 0) >= active:
                    break
                wait(.25)
            else:
                raise RuntimeError("echo client failed to start")
        if opts.poll_only:
            if version!="next":
                raise ValueError("only a negotiated controller supports poll policy")
            docker("exec",ctrl,"/probe","poll")
        step("warmup", node=sample(node), seconds=opts.warmup)
        wait(opts.warmup)
        step("steady")
        pairs = {name: watch(stack, instance, out / (name + ".jsonl"), opts.seconds)
                 for name, instance in [("node", node), ("controller", ctrl)]}
        until = time.monotonic() + opts.seconds + 60
        while any(proc.poll() is None for proc in pairs.values()):
            if time.monotonic() > until or any(proc.poll() not in (None, 0) for proc in pairs.values()):
                raise RuntimeError("fixture measurement failed")
            wait(.5)
        for role, proc in pairs.items():
            assert proc.returncode == 0
            rows = [json.loads(line) for line in (out / (role + ".jsonl")).read_text().splitlines()]
            assert rows[-1]["elapsed"] >= opts.seconds
            if role == "node" and active:
                assert rows[-1]["echo"]["failed"] == 0
                delta = rows[-1]["echo"]["roundtrips"] - rows[0]["echo"]["roundtrips"]
                assert delta >= (opts.seconds - 2)*active*.96
            step(role + "_complete", first=rows[0], last=rows[-1])
        if version=="next":
            state=json.loads(docker("exec",ctrl,"/probe","traffic"))
            write(out/"status.json",state)
            assert state["online"] and state["mode"]=="pulse" and state["stream"]!=opts.poll_only
        step("complete")


if __name__ == "__main__":
    p = argparse.ArgumentParser()
    p.add_argument("--bin", type=Path, default=DEFAULT)
    p.add_argument("--out", type=Path, required=True)
    p.add_argument("--seconds", type=int, default=1800)
    p.add_argument("--warmup", type=int, default=75)
    p.add_argument("--parallel", type=int, default=3)
    p.add_argument("--image", default="alpine:3.24")
    p.add_argument("--http1", action="store_true")
    p.add_argument("--poll-only", action="store_true")
    p.add_argument("--cases", nargs="+", choices=CASES, default=list(CASES))
    p.add_argument("--versions", nargs="+", choices=["old", "balanced", "save", "next"], default=["old","balanced","save"])
    options = p.parse_args()
    options.image = docker("image", "inspect", "-f", "{{.Id}}", options.image).decode().strip()
    signal.signal(signal.SIGINT, interrupted)
    signal.signal(signal.SIGTERM, interrupted)
    with ThreadPoolExecutor(max_workers=options.parallel) as workers:
        tasks = [workers.submit(run, options, version, case)
                 for case in options.cases for version in options.versions]
        for t in tasks:
            t.result()
