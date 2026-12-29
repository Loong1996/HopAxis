#!/usr/bin/env python3
"""Run HopAxis's real forwarding paths over temporary IPv4 loopback sockets."""

import argparse
import json
import os
from pathlib import Path
import platform
from statistics import median
import subprocess
import sys


ROOT = Path(__file__).resolve().parents[1]
CASES = ("direct", "native", "meter", "limit", "pool", "gost")
NETWORKS = ("tcp", "udp")


def measure(args):
    env = {k: v for k, v in os.environ.items() if not k.startswith("HOPAXIS_")}
    env.update(
        GOPROXY="off", GONOPROXY="none", GOVCS="*:off", GOFLAGS="",
        GOMAXPROCS="4", HOPAXIS_BENCH_MS=str(args.ms),
    )
    version = subprocess.check_output(
        ["go", "version"], env=env, cwd=ROOT, text=True
    ).strip()
    command = [
        "go", "test", "-mod=readonly", "-run=^TestForwardBenchmark$",
        "-v", f"-count={args.rounds}", f"-timeout={args.rounds * 60 + 30}s",
        "./internal/driver",
    ]
    samples = []
    expected = [(case, net) for case in CASES for net in NETWORKS] * args.rounds
    with subprocess.Popen(
        command, cwd=ROOT, env=env, stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT, text=True,
    ) as proc:
        for line in proc.stdout:
            if not line.startswith("FORWARD_SAMPLE "):
                if not line.lstrip().startswith(("=== RUN", "--- PASS", "PASS", "ok  \t")):
                    print(line.rstrip(), file=sys.stderr)
                continue
            sample = json.loads(line.split(" ", 1)[1])
            sample["Mbps"] = 8 * sample["Bytes"] / sample["Seconds"] / 1e6
            sample["CPUPercent"] = 100 * sample["CPUSeconds"] / sample["Seconds"]
            if sample["Network"] == "udp":
                sample["LossPercent"] = 100 * (
                    1 - sample["ReceivedPackets"] / sample["SentPackets"]
                )
            samples.append(sample)
            if sys.stderr.isatty():
                print(f'{len(samples)}/{len(expected)} {sample["Case"]} '
                      f'{sample["Network"]} {sample["Mbps"]:.2f} Mbit/s', file=sys.stderr)
        if proc.wait():
            raise SystemExit("基准失败，未汇总不完整的结果。")
    if [(s["Case"], s["Network"]) for s in samples] != expected:
        raise SystemExit("缺少样本或顺序异常，请检查系统支持与测试输出。")
    return {
        "Go": version, "System": f"{platform.system()} {platform.release()}",
        "GOMAXPROCS": 4, "DurationMS": args.ms, "Rounds": args.rounds,
        "Samples": samples,
    }


def report(data):
    print(f'{data["System"]}, {data["Go"]}, GOMAXPROCS={data["GOMAXPROCS"]}, '
          f'{data["Rounds"]} × {data["DurationMS"]} ms，逐列中位数')
    for network in NETWORKS:
        print(f"\n| {network.upper()} | MiB | Mbit/s | 范围 Mbit/s | "
              "RTT p50/p95 µs | 丢包率 | CPU |")
        print("|---|---:|---:|---:|---:|---:|---:|")
        for case in CASES:
            rows = [s for s in data["Samples"]
                    if s["Case"] == case and s["Network"] == network]

            def mid(field):
                return median(s[field] for s in rows)

            rates = [s["Mbps"] for s in rows]
            loss = f'{mid("LossPercent"):.2f}%' if network == "udp" else "—"
            print(f'| {case} | {mid("Bytes") / 2**20:.2f} | {median(rates):.2f} | '
                  f'{min(rates):.2f}–{max(rates):.2f} | '
                  f'{mid("P50us"):.1f}/{mid("P95us"):.1f} | '
                  f'{loss} | {mid("CPUPercent"):.1f}% |')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--ms", type=int, default=1000, help="每项负载时长，100 到 3000 毫秒")
    parser.add_argument("--rounds", type=int, default=3, help="全套重复轮数，1 到 10")
    parser.add_argument("--json", action="store_true", help="输出逐轮原始数据及计算值")
    args = parser.parse_args()
    if not 100 <= args.ms <= 3000 or not 1 <= args.rounds <= 10:
        parser.error("要求 100 ≤ ms ≤ 3000 且 1 ≤ rounds ≤ 10")
    if platform.system() not in ("Darwin", "Linux"):
        parser.error("CPU 采样支持 macOS 和 Linux")
    data = measure(args)
    if args.json:
        print(json.dumps(data, indent=2))
    else:
        report(data)


if __name__ == "__main__":
    main()
