#!/usr/bin/env python3
"""Compare native, standalone Realm and managed Realm on isolated Linux loopback."""
import argparse
import itertools
import json
import os
from pathlib import Path
import secrets
from statistics import median
import subprocess
import sys
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[1]
CASES = ("direct", "native", "realm", "managed", "meter", "managed-meter")
LOADS = ("tcp", "tcp16", "udp", "udp20")
RUN = ["docker", "run", "--rm", "--network=none", "--pull=never", "--read-only",
       "--cap-drop=ALL", "--security-opt=no-new-privileges", "--user=65532:65532",
       "--tmpfs=/tmp:rw,nosuid,noexec,nodev,size=64m,mode=1777"]


def capture(*command, **kwargs):
    return subprocess.check_output(command, cwd=ROOT, text=True, **kwargs).strip()


def measure(args):
    host = os.environ.get("DOCKER_HOST") or capture(
        "docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
    if not host.startswith("unix://"):
        raise SystemExit("Use a local Docker Unix socket.")
    guest = json.loads(capture("docker", "info", "--format", "{{json .}}"))
    arch = capture("docker", "version", "--format", "{{.Server.Arch}}")
    image = json.loads(capture("docker", "image", "inspect", "--", args.image))[0]
    if arch not in ("arm64", "amd64") or image["Architecture"] != arch or image["Os"] != "linux":
        raise SystemExit("Use a local Linux arm64 or amd64 image matching the Docker host.")
    image_id = image["Id"]
    realm = capture(*RUN, "--entrypoint=/usr/local/bin/realm", image_id, "--version")
    env = {k: v for k, v in os.environ.items() if not k.startswith("HOPAXIS_")}
    env.update(GOOS="linux", GOARCH=arch, CGO_ENABLED="0", GOMAXPROCS="4", GOFLAGS="",
               GOPROXY="off", GONOPROXY="none", GOVCS="*:off")
    meta = dict(image=image_id, realm=realm, arch=arch, kernel=guest["KernelVersion"],
                cpus=guest["NCPU"], go=capture("go", "version", env=env),
                ms=args.ms, rounds=args.rounds)
    print(json.dumps(meta), file=sys.stderr)
    samples = []
    with TemporaryDirectory(prefix="hopaxis-realm-") as folder:
        binary = Path(folder).resolve() / "compare"
        subprocess.run(["go", "test", "-p", "3", "-c", "-mod=readonly", "-trimpath",
                        "-o", binary, "./internal/driver"], check=True, cwd=ROOT, env=env)
        binary.chmod(0o555)
        for trial in range(1, args.rounds + 1):
            name = "hopaxis-compare-" + secrets.token_hex(8)
            print(f"Round {trial}/{args.rounds}", file=sys.stderr, flush=True)
            try:
                lines = capture(*RUN, "--name", name,
                                "--mount", f"type=bind,src={binary},dst=/compare,readonly",
                                "--entrypoint=/compare", "-e", "GOMAXPROCS=4",
                                "-e", f"HOPAXIS_COMPARE_MS={args.ms}",
                                "-e", f"HOPAXIS_COMPARE_REVERSE={trial % 2}",
                                image_id, "-test.run=^TestCompareRealm$", "-test.v",
                                "-test.timeout=240s", timeout=270)
            except subprocess.CalledProcessError as exc:
                print(exc.output, file=sys.stderr)
                raise
            except (KeyboardInterrupt, subprocess.TimeoutExpired):
                subprocess.run(["docker", "rm", "-f", name], stdout=subprocess.DEVNULL, check=False)
                raise
            rows = [json.loads(line[8:]) for line in lines.splitlines() if line.startswith("COMPARE ")]
            if sorted((r["Case"], r["Network"]) for r in rows) != sorted(itertools.product(CASES, LOADS)):
                raise SystemExit("Incomplete or duplicate benchmark results")
            for row in rows:
                row["Round"] = trial
                row["Mbps"] = row["Bytes"] * 8 / 1e6 / row["Seconds"]
                row["CPUSecondsPerGiB"] = row["CPUSeconds"] * 2**30 / row["Bytes"]
                row["RSSMiB"] = row["RSS"] / 2**20
            samples.extend(rows)
    return dict(environment=meta, samples=samples)


def summarize(samples):
    for network, case in itertools.product(LOADS, CASES):
        rows = [r for r in samples if (r["Network"], r["Case"]) == (network, case)]
        values = {key: median(r[key] for r in rows) for key in
                  ("Mbps", "CPUSecondsPerGiB", "RSSMiB", "P50us", "P95us")}
        sent = sum(r["SentPackets"] for r in rows)
        lost = sent - sum(r["ReceivedPackets"] for r in rows)
        summary = dict(Network=network, Case=case, **values, Lost=lost, Sent=sent)
        if sent and all("SocketDrops" in r for r in rows):
            summary["SocketDrops"] = {k: sum(r["SocketDrops"][k] for r in rows)
                                      for k in ("client", "listener", "destination", "other")}
        yield summary


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--image", default="ghcr.io/loong1996/hopaxis:2.4.0",
                        help="Local HopAxis image with /usr/local/bin/realm. Never pulled.")
    parser.add_argument("--rounds", default=5, type=int)
    parser.add_argument("--ms", default=1600, type=int, help="Duration per load in milliseconds")
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args()
    if not 1 <= args.rounds <= 20 or not 100 <= args.ms <= 5000:
        parser.error("--rounds must be 1..20 and --ms must be 100..5000")
    report = measure(args)
    report["medians"] = list(summarize(report["samples"]))
    if args.json:
        print(json.dumps(report, indent=2))
        return
    print("load   case               Mbps  CPU s/GiB  RSS MiB  p50 us  p95 us  UDP lost/sent (total)")
    for row in report["medians"]:
        loss = f"{row['Lost']}/{row['Sent']}" if row["Sent"] else "-"
        print("{Network:6} {Case:14} {Mbps:9.2f} {CPUSecondsPerGiB:10.3f} "
              "{RSSMiB:8.2f} {P50us:7.1f} {P95us:7.1f}".format(**row), loss)
    print("Linux UDP socket drops, summed across rounds (independent of echo timeouts)")
    for row in report["medians"]:
        if row.get("SocketDrops"):
            counts = " ".join(f"{k}={v}" for k, v in row["SocketDrops"].items())
            print(f"{row['Network']:6} {row['Case']:14} {counts}")


if __name__ == "__main__":
    main()
