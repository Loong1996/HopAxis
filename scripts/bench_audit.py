#!/usr/bin/env python3
"""Run one local, networkless HopAxis audit lab per sample. No live credentials."""
import argparse
import csv
import hashlib
import json
import os
from pathlib import Path
import secrets
from statistics import median
import subprocess as sp
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
SCOPES = ("off", "front", "both")


def capture(*args, env=None):
    return sp.check_output(args, cwd=ROOT, env=env, text=True).strip()


def env_info():
    host = os.getenv("DOCKER_HOST") or capture("docker", "context", "inspect", "--format",
                                              "{{.Endpoints.docker.Host}}")
    if not host.startswith("unix://"):
        raise SystemExit("Only a local Docker Unix socket may be used")
    arch = capture("docker", "version", "--format", "{{.Server.Arch}}")
    img = json.loads(capture("docker", "image", "inspect", "alpine:3.24"))[0]
    if arch not in ("amd64", "arm64") or img["Os"] != "linux" or img["Architecture"] != arch:
        raise SystemExit("A native, local alpine:3.24 image is required")
    env = {k: v for k, v in os.environ.items() if not k.startswith("HOPAXIS_")}
    env.update(GOOS="linux", GOARCH=arch, CGO_ENABLED="0", GOPROXY="off", GONOPROXY="none",
               GOVCS="*:off", GOFLAGS="")
    return env, dict(image=img["Id"], arch=arch, vcpus=8, memory_mib=2048,
                     revision=capture("git", "rev-parse", "--short", "HEAD"),
                     dirty=bool(capture("git", "status", "--porcelain")),
                     go=capture("go", "version", env=env))


def build(directory):
    env, meta = env_info()
    for name, package in (("hopaxis", "./cmd/hopaxis"), ("run", "./scripts/bench_audit")):
        file = directory / name
        sp.run(["go", "build", "-p", "3", "-mod=readonly", "-o", file, package],
               cwd=ROOT, env=env, check=True)
        file.chmod(0o555)
        meta[name + "_sha256"] = hashlib.sha256(file.read_bytes()).hexdigest()
    return meta


def trial(path, image, profile, scope):
    name = "hopaxis-log-bench-" + secrets.token_hex(6)
    cmd = ["docker", "run", "--rm", "--pull=never", "--name", name, "--network", "none",
           "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--read-only", "--volume", "/tmp",
           "--user", "65534:65534", "--memory", "2g", "--cpus", "8", "--pids-limit", "384",
           "--ulimit", "nofile=49152:49152", "-e", "GOMAXPROCS=4",
           "-e", "HOPAXIS_ISOLATED_AUDIT_BENCH=1", "-e", "SCOPE="+scope, "-e", "PROFILE="+profile]
    for exe in ("hopaxis", "run"):
        cmd += ["--mount", f"type=bind,source={path/exe},target=/bench/{exe},readonly"]
    try:
        raw = sp.check_output(cmd + [image, "/bench/run"], text=True, timeout=600)
    except (KeyboardInterrupt, sp.TimeoutExpired):
        sp.run(["docker", "rm", "-fv", name], stdout=sp.DEVNULL, check=False)
        raise
    result = json.loads(raw)
    assert (result["scope"], result["profile"]) == (scope, profile)
    return result


def metrics(row):
    d = row["Seconds"]
    out = dict(ops=row["Success"]/d, mbps=row["Bytes"]*8/d/1e6, p95=row["P95us"],
               p99=row["P99us"], p50=row["P50us"], pending=row["End"]["Pending"],
               drain=row["DrainSeconds"], peak=row["Peak"]["Pending"])
    for component in ("Front", "IX", "Controller"):
        for field, scale, label in (("Ticks", d, "cpu"), ("Written", 2**20, "written")):
            finish = "End" if label == "cpu" else "Settled"
            delta = row[finish][component][field] - row["Start"][component][field]
            out[component+"_"+label] = delta/scale
        out[component+"_rss"] = row["Peak"][component]["RSS"]/2**20
    out["node_cpu"] = out["Front_cpu"]+out["IX_cpu"]
    if "Mixed" in row:
        # ops and P95 are for the short connections. Keep the bulk
        # percentiles separate, including for the original raw results.
        for k in ("p50", "p95", "p99"):
            out["bulk_" + k] = out.pop(k)
        mixed = row["Mixed"]
        out["mbps"] = mixed["BulkBytes"]*8/mixed["BulkSeconds"]/1e6
        out["ops"] = mixed["ShortSuccess"]/row["Seconds"]
        out["p95"] = mixed["ShortP95us"]
    return out


def valid(run):
    if any(p["Failed"] or p["Success"] == 0 for p in run["phases"]):
        return False
    if any("Mixed" in p and p["Mixed"]["ShortSuccess"] != 6000 for p in run["phases"]):
        return False
    if run["scope"] == "off":
        return run["verification"] is None
    n = 2 if run["scope"] == "front" else 4
    return (run["verification"]["matched"] and
            sum(r["Sessions"] for r in run["phases"])*n == run["phases"][-1]["Settled"]["Persisted"])


def summarize(runs):
    print("Scope/profile   work          n     ops/s   Mbit/s  P95 us   nodes CPU%   ctl CPU%  qpeak   drain s")
    for profile in dict.fromkeys(r["profile"] for r in runs):
        for scope in SCOPES:
            cases = [r for r in runs if r["scope"] == scope and r["profile"] == profile]
            if not cases:
                continue
            for index, p in enumerate(cases[0]["phases"]):
                items = [metrics(run["phases"][index]) for run in cases]
                assert all(run["phases"][index]["Name"] == p["Name"] for run in cases)
                v = {k: median(m[k] for m in items) for k in items[0]}
                print(f"{scope+'/'+profile:15s} {p['Name']:11s} {len(items):3d} {v['ops']:9.1f} {v['mbps']:8.1f} "
                      f"{v['p95']:7.0f} {v['node_cpu']:12.1f} {v['Controller_cpu']:10.1f} "
                      f"{v['peak']:6.0f} {v['drain']:9.2f}")
            if scope != "off":
                per = median(r["verification"]["storage"]["live"]/sum(p["Sessions"] for p in r["phases"])
                             for r in cases)
                print(f"   {per:,.1f} logical bytes/session incl. indexes | "
                      f"{per*100*86400*180/1e12:,.2f} TB/180d at 100 new sessions/s")
    if any(r["profile"] == "mixed" for r in runs):
        print("Mixed: ops/s and P95 refer to short TCP sessions, Mbit/s to persistent bulk transfers.")
    passed = sum(map(valid, runs))
    print(f"{passed}/{len(runs)} samples passed echo and audit consistency checks")
    if passed != len(runs):
        for r in runs:
            if valid(r):
                continue
            v = r["verification"] or {}
            print(f"  {r['scope']}/{r['profile']} round {r.get('round', 1)}: "
                  f"echo failures={sum(s['Failed'] for s in r['phases'])}, "
                  f"gap rows={v.get('gaps', 0)}, reported missing={v.get('lost', 0)}")
            for phase in r["phases"]:
                expected = phase["Sessions"]
                for node, count in phase["Observed"].items():
                    if (count["Opened"] != expected or count["Closed"] != expected or
                            count["Unmatched"] or count["Upload"] != phase["Bytes"] or
                            count["Download"] != phase["Bytes"]):
                        print(f"    {phase['Name']} {node}: expected {expected} pairs, "
                              f"got {count['Opened']} open, {count['Closed']} closed, "
                              f"{count['Unmatched']} failed checks")
        raise SystemExit("Incomplete samples: inspect the raw results before interpreting performance.")


def write_wire(runs, output):
    """Subtract matched non-audit management bytes on active nodes only."""
    cases = {(r["profile"][5:],r["scope"]):r for r in runs}
    rows = []
    for channel in ("mtls","tcp"):
        off = cases[channel,"off"]["phases"]
        for scope in ("front","both"):
            active = cases[channel,scope]["phases"]
            for phase,base in zip(active[1:],off[1:],strict=True):
                name,n = phase["Name"],phase["Sessions"]
                assert name == base["Name"] and n == base["Sessions"]
                rate = int(name[3:])
                for where in (["front"] if scope=="front" else ["front","ix-a","both"]):
                    ids = ["front","ix-a"] if where=="both" else [where]
                    def wire(p,key):
                        return sum(p["After"][i][key]-p["Before"][i][key] for i in ids)
                    tx,rx,c = [wire(phase,k)-wire(base,k) for k in ("Up","Down","Connections")]
                    size = (tx+rx)/n
                    rows.append(dict(management=channel,audit_scope=scope,measured_nodes=where,
                                     new_sessions_s=rate,connections=n,incremental_node_tx=tx,
                                     incremental_node_rx=rx,extra_management_dials=c,
                                     extra_bytes_session=round(size,3),extra_mbps=round(size*rate*8/1e6,4),
                                     extra_GB_30days=round(size*rate*86400*30/1e9,3)))
    with output.open("x", newline="") as f:
        writer=csv.DictWriter(f,fieldnames=list(rows[0]),lineterminator="\n")
        writer.writeheader()
        writer.writerows(rows)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--profile", choices=["matrix", "smoke", "ramp", "offline", "mixed", "steady","wire"], default="matrix")
    parser.add_argument("--scope", choices=[*SCOPES, "all"])
    parser.add_argument("--rounds", type=int, choices=range(1, 7))
    parser.add_argument("--output", type=Path, help="Write measurements to a new JSON file")
    parser.add_argument("--report", type=Path, help="Only summarize an existing JSON report")
    args = parser.parse_args()
    if args.report:
        return summarize(json.loads(args.report.read_text())["runs"])
    if args.output and args.output.exists():
        raise SystemExit("Choose a new output file")
    scope = args.scope or ("all" if args.profile in ("matrix", "mixed") else "both")
    rounds = args.rounds or (3 if args.profile in ("matrix", "mixed") else 1)
    if args.profile=="wire" and (rounds!=1 or args.scope or not args.output):
        raise SystemExit("wire uses one matched round of all scopes and requires --output")
    if args.profile=="wire" and args.output.with_suffix(".csv").exists():
        raise SystemExit("Choose a new CSV filename")
    runs = []
    with tempfile.TemporaryDirectory(prefix="audit-lab-") as folder:
        root = Path(folder).resolve()
        meta = build(root)
        if args.profile=="wire":
            for proto in ("mtls","tcp"):
                for mode in SCOPES:
                    runs.append(dict(trial(root,meta["image"],"wire-"+proto,mode),round=1))
            args.output.parent.mkdir(parents=True,exist_ok=True)
            args.output.write_text(json.dumps(dict(environment=meta,runs=runs),indent=2)+"\n")
            summarize(runs)
            return write_wire(runs,args.output.with_suffix(".csv"))
        for i in range(rounds):
            k = i % 3
            for mode in (SCOPES[k:]+SCOPES[:k] if scope == "all" else [scope]):
                print(f"Round {i+1}/{rounds}: {mode}", file=sys.stderr, flush=True)
                r = trial(root, meta["image"], args.profile, mode)
                runs.append(dict(r, round=i+1))
                if args.output:
                    args.output.parent.mkdir(parents=True, exist_ok=True)
                    args.output.write_text(json.dumps(dict(environment=meta, runs=runs),
                                                      ensure_ascii=False, indent=2)+"\n")
    summarize(runs)


if __name__ == "__main__":
    main()
