#!/usr/bin/env python3
"""Exercise negotiated management, latency, real forwarding and controller interruption."""
import argparse
import json
import math
from pathlib import Path
import time
from cluster import Cluster, wait
from run import DEFAULT, docker, write


def quantiles(values):
    seq = sorted(values)
    return {"n": len(seq), "p50": seq[math.ceil(len(seq)*.50)-1],
            "p95": seq[math.ceil(len(seq)*.95)-1], "max": seq[-1]}


def check(lab, port=22000, node="edge"):
    result = json.loads(docker("exec", lab.nodes[node], "/probe", "verify", str(port)))
    assert result["bytes"] == 512


def policy(lab, mode, poll=False):
    command = {"revision": lab.api("management-traffic")["config"]["revision"], "action": "override",
               "nodes": ["edge"], "policy": {"mode": mode, "poll_only": poll}}
    lab.api("management-traffic", command)


def test(args, h1):
    protocol = "HTTP/1.1" if h1 else "HTTP/2.0"
    result = {"protocol": protocol, "samples": []}
    with Cluster(args.bin, http1=h1) as lab:
        lab.register({"edge": "next", "other": "next"})
        wait(lambda: lab.traffic().get("stream_protocol") == protocol, why="negotiated protocol")
        wait(lambda: lab.traffic("other")["stream"], why="other stream")
        lab.echo()
        for i in range(args.samples):
            port = 22000+i%2
            job = lab.forward(port)
            check(lab, port)
            row = lab.traffic()
            trace = next((x for x in row.get("delivery", []) if x["revision"] == job["revision"]), None)
            result["samples"].append({"revision": job["revision"], "trace": trace, "echo_per_direction": 512})
        assert not lab.traffic("other").get("delivery")
        traces = [x["trace"] for x in result["samples"] if x["trace"]]
        result["missing"] = len(result["samples"]) - len(traces)
        result["elapsed_ms"] = {k: quantiles([x[k+"_ms"] - x["ready_ms"] for x in traces])
                                for k in ["notified", "fetched", "applied", "ack"]}
        print(protocol, result["elapsed_ms"], "missing", result["missing"], flush=True)
        assert result["elapsed_ms"]["notified"]["p95"] <= 1000
        assert len(traces) >= args.samples*.9
        if args.samples % 2:
            lab.forward(22001)
        policy(lab, "adaptive", True)
        wait(lambda: not lab.traffic()["stream"], why="poll mode")
        # Let the reconciliation triggered by disconnection complete.
        wait(lambda: lab.traffic().get("traffic", {}).get("stream") == "poll", why="poll confirmation")
        t0 = time.monotonic()
        lab.forward()
        check(lab)
        result["poll_with_echo_ms"] = round((time.monotonic()-t0)*1000)
        policy(lab, "realtime")
        wait(lambda: lab.traffic()["stream"], why="SSE restoration")
        lab.continuous()
        before = lab.sample()
        down = time.monotonic()
        docker("stop", "--time", "8", lab.ctrl)
        time.sleep(12)
        during = lab.sample()
        assert during["echo"]["roundtrips"] >= before["echo"]["roundtrips"] + 10
        assert during["echo"]["failed"] == 0
        check(lab)
        t0 = time.monotonic()
        docker("start", lab.ctrl)
        lab.login_when_ready()
        wait(lambda: lab.traffic()["online"] and lab.traffic()["stream"], timeout=60, why="controller restart")
        result["recovery_ms"] = round((time.monotonic()-t0)*1000)
        assert lab.api("state")["fingerprint"] == lab.pin
        check(lab)
        after = lab.sample()
        result.update(before=before, during=during, after=after, recovery=lab.traffic(),
                      disruption_seconds=round(t0-down,3))
        assert after["echo"]["failed"] == 0
    return result


def mixed(args):
    rows = []
    for controller, node in [("next","old"), ("old","next")]:
        with Cluster(args.bin, controller=controller) as lab:
            lab.register({"edge":node})
            lab.echo()
            lab.forward()
            check(lab)
            if controller=="next":
                assert not lab.traffic()["capable"] and not lab.traffic()["stream"]
            assert lab.api("state")["nodes"][0]["online"]
            rows.append(dict(controller=controller, node=node, protocol="exchange", echo_per_direction=512))
    return rows


if __name__ == "__main__":
    p = argparse.ArgumentParser()
    p.add_argument("--bin", default=DEFAULT, type=Path)
    p.add_argument("--out", required=True, type=Path)
    p.add_argument("--cases", nargs="+", choices=["h1", "h2", "mixed"], default=["h1","h2","mixed"])
    p.add_argument("--samples", type=int, choices=range(2,60), default=40)
    opts = p.parse_args()
    opts.out.mkdir(parents=True, exist_ok=True)
    for case in opts.cases:
        write(opts.out/(case+".json"), mixed(opts) if case=="mixed" else test(opts, case=="h1"))
        print("PASS",case,flush=True)
