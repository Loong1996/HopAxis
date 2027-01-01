#!/usr/bin/env python3
"""Render the v2.13 audit report offline. Input measurements are never modified."""

import argparse
import csv
import datetime
import html
import json
import math
import os
from urllib.parse import quote
from pathlib import Path
from statistics import median
from string import Template

import bench_audit as bench

ROOT = Path(__file__).resolve().parents[1]
OUTPUT = ROOT / "docs/bench-audit-v213"
LEGACY = ROOT / "docs/bench-audit.csv"
PROFILES = ("matrix", "mixed", "ramp", "offline", "steady")
LABELS = {"off": "关闭审计", "front": "仅前置", "both": "前置 + IX"}
SITES = {"off": (), "front": ("front",), "both": ("front", "ix-a")}
MIB = 2**20


def require(ok, message):
    if not ok:
        raise ValueError(message)


def load_runs(directory):
    env, runs = {}, []
    for profile in PROFILES:
        source = directory / (profile + ".json")
        data = json.loads(source.read_bytes())
        info = data["environment"]
        if env:
            for k in ("hopaxis_sha256", "arch", "image", "memory_mib", "vcpus"):
                require(info[k] == env[k], f"{source}: mismatched {k}")
        env = info
        scopes = bench.SCOPES if profile in ("matrix", "mixed") else ("both",)
        rounds = {scope: set() for scope in scopes}
        for run in data["runs"]:
            sc, n = run["scope"], run["round"]
            require(
                run["profile"] == profile and sc in rounds and n not in rounds[sc],
                f"{source}: unexpected sample",
            )
            rounds[sc].add(n)
            runs.append(run)
        require(
            rounds["both"] and all(r == rounds["both"] for r in rounds.values()),
            f"{source}: incomplete round, retry after the benchmark finishes",
        )
    return env, runs


def phase_row(run, s):
    """Keep the original CSV columns, with per-site counts for incomplete rounds."""
    scope = run["scope"]
    out = dict(
        scope=scope,
        profile=run["profile"],
        round=run["round"],
        test=s["Name"],
        run_valid=bench.valid(run),
        sessions=s["Sessions"],
        echoed_bytes=s["Bytes"],
        failed=s["Failed"],
    )
    metrics = bench.metrics(s)
    for key in ("p50", "p95", "p99"):
        out["mixed_bulk_" + key + "_us"] = metrics.pop("bulk_" + key, "")
        metrics.setdefault(key, "")
    out.update(metrics)
    for phase in ("Peak", "End", "Settled"):
        for name in ("Archive", "FrontQueue", "IXQueue"):
            usage = s[phase][name]
            out[phase.lower() + "_" + name + "_file_MiB"] = usage["Total"] / MIB
            out[phase.lower() + "_" + name + "_logical_MiB"] = usage["Live"] / MIB
    for name in ("Front", "IX", "Controller"):
        out[name + "_cpu_sec_until_drained"] = (
            s["Settled"][name]["Ticks"] - s["Start"][name]["Ticks"]
        ) / 100
    out["node_core_seconds"] = out["Front_cpu_sec_until_drained"] + out["IX_cpu_sec_until_drained"]
    out["end_records"] = s["End"]["Persisted"] - s["Start"]["Persisted"]
    out["end_backlog_records"] = s["Settled"]["Persisted"] - s["End"]["Persisted"]
    out["growth_bytes"] = s["Settled"]["Archive"]["Live"] - s["Start"]["Archive"]["Live"]
    out["gap_rows"] = s["Settled"]["Gaps"] - s["Start"]["Gaps"]
    out["elapsed"] = s["Seconds"]
    seen = s["Observed"]
    out["max_lag_ms"] = max((v["LagMS"] for v in seen.values()), default=0)
    out["open_events"] = sum(v["Opened"] for v in seen.values())
    out["closed_events"] = sum(v["Closed"] for v in seen.values())
    out["expected_events"] = len(SITES[scope]) * 2 * s["Sessions"]
    out["end_unaccounted"] = out["expected_events"] - out["end_records"]
    out["unmatched"] = sum(v["Unmatched"] for v in seen.values())
    deficits = []
    for name, label in (("front", "front"), ("ix-a", "ix")):
        for field, key in (("Opened", "open"), ("Closed", "close")):
            actual = seen.get(name, {}).get(field, 0)
            out[label + "_" + key] = actual
            deficits.append((s["Sessions"] if name in SITES[scope] else 0) - actual)
    # Surplus events on one node cannot fill gaps on another.
    out["missing_events"] = sum(max(0, x) for x in deficits)
    out["excess_events"] = sum(max(0, -x) for x in deficits)
    out["successes"] = s["Success"] + s.get("Mixed", {}).get("ShortSuccess", 0)
    return {k: round(v, 5) if isinstance(v, float) else v for k, v in out.items()}


def read_csv(path):
    with path.open(encoding="utf-8-sig", newline="") as f:
        return list(csv.DictReader(f))


def cases(rows, profile, test, scope="both"):
    subset = [x for x in rows if x["profile"] == profile and x["scope"] == scope and x["test"] == test]
    require(subset, f"No observations for {profile}/{scope}/{test}")
    return subset


def mid(group, field):
    return median(float(x[field]) for x in group)


def storage(runs, scope):
    records = []
    for r in runs:
        if r["profile"] != "matrix" or r["scope"] != scope:
            continue
        samples = r["phases"]
        store = r["verification"]["storage"]
        size = store["live"]
        objects = store["objects"]
        require(store["method"] == "dbstat" and size > 0, "Storage breakdown unavailable")
        n = sum(p["Sessions"] for p in samples)

        def total(keys):
            return sum(objects.get(k, 0) for k in keys) / MIB

        records.append(
            dict(
                sessions=n,
                disk=size / MIB,
                bytes=size / n,
                data=total(["records", "audit_blocks"]),
                indexes=total(["terms", "references_to_records", "audit_terms", "terms_by_block"]),
                peak=max(p["Peak"]["Archive"]["Total"] for p in samples) / MIB,
                writes=sum(
                    p["Settled"]["Controller"]["Written"] - p["Start"]["Controller"]["Written"]
                    for p in samples
                )
                / MIB,
            )
        )
    return {key: mid(records, key) for key in records[0]}


def legacy_storage(rows, scope):
    series = {}
    for row in rows:
        if row["profile"] == "matrix" and row["scope"] == scope:
            series.setdefault(row["round"], []).append(row)

    def per_session(group):
        return (
            float(group[-1]["settled_Archive_logical_MiB"]) * MIB / sum(int(x["sessions"]) for x in group)
        )

    return median(per_session(group) for group in series.values())


def table(head, rows):
    def line(tag, cells):
        return "<tr>" + "".join(f"<{tag}>{html.escape(str(x))}</{tag}>" for x in cells) + "</tr>"

    return (
        "<table><thead>"
        + line("th", head)
        + "</thead><tbody>"
        + "".join(line("td", row) for row in rows)
        + "</tbody></table>"
    )


def pct(value, old):
    return f"{100 * (value / old - 1):+.1f}%" if old else "—"


def wire_report(current, previous):
    def read(path):
        result = {}
        for r in read_csv(path):
            key = (r["management"], int(r["new_sessions_s"]), r["audit_scope"], r["measured_nodes"])
            require(key not in result, f"{path}: duplicate wire row {key}")
            amount = int(r["incremental_node_tx"]) + int(r["incremental_node_rx"])
            size = amount / int(r["connections"])
            require(
                math.isclose(size, float(r["extra_bytes_session"]), abs_tol=0.001),
                f"{path}: inconsistent {key}",
            )
            result[key] = (size, int(r["extra_management_dials"]))
        require(result, f"{path}: no management byte measurements")
        return result

    new, old = read(current), read(previous)
    summary = []
    for rate in sorted({key[1] for key in new}):
        for mode, label in (("mtls", "mTLS"), ("tcp", "专用 TCP")):
            key = (mode, rate, "both", "both")
            size, dials = new[key]
            prior, prior_dials = old[key]
            ix = new[mode, rate, "both", "ix-a"][0]
            front_only = new[mode, rate, "front", "front"][0]
            month = rate * 86400 * 30 / 1e9
            summary.append(
                [
                    label,
                    f"{rate:,}",
                    f"{prior:,.1f} → {size:,.1f}",
                    pct(size, prior),
                    f"{prior_dials} → {dials}",
                    f"{front_only * month:,.1f}",
                    f"{ix * month:,.1f}",
                    f"{size * month:,.1f}",
                ]
            )
    return table(
        [
            "协议",
            "新连接/秒",
            "双点 B/次 · 旧 → 新",
            "变化",
            "额外建连 · 旧 → 新",
            "仅前置 GB",
            "双点中 IX 的 GB",
            "双点合计 GB",
        ],
        summary,
    )


def chart(rows, title, profile, test, field, scale, unit, digits):
    values = {s: mid(cases(rows, profile, test, s), field) / scale for s in bench.SCOPES}
    largest = max(values.values()) or 1
    series = []
    for sc, v in values.items():
        series.append(
            f'<div class="row-{sc}"><div class="line">{LABELS[sc]}<b>{v:,.{digits}f} {unit}</b></div>'
            f'<div class="bar"><i style="width:{v / largest * 100:.3f}%"></i></div></div>'
        )
    return f'<article class="figure"><h3>{title}</h3>{"".join(series)}<p>双点相对关闭　{pct(values["both"], values["off"])}</p></article>'


def data_quality(rows, runs):
    passed = sum(bench.valid(r) for r in runs)
    totals = {
        k: sum(row[k] for row in rows)
        for k in (
            "sessions",
            "failed",
            "successes",
            "expected_events",
            "open_events",
            "closed_events",
            "missing_events",
            "excess_events",
            "gap_rows",
        )
    }
    actual = totals["open_events"] + totals["closed_events"]
    failure = []
    for r in rows:
        details = []
        for node, site, source in (("front", "front", "前置"), ("ix", "ix-a", "IX ")):
            for key, stage in (("open", "建连"), ("close", "结束")):
                diff = (r["sessions"] if site in SITES[r["scope"]] else 0) - r[node + "_" + key]
                if diff:
                    details.append(f"{source}{stage}事件{'少' if diff > 0 else '多'} {abs(diff):,} 条")
        if r["gap_rows"]:
            details.append(f"缺口记录 {r['gap_rows']:,} 条")
        if r["failed"]:
            details.append(f"回显失败 {r['failed']:,} 次")
        if r["unmatched"]:
            details.append(f"未匹配 {r['unmatched']:,} 次")
        if details:
            profile = {
                "matrix": "主测试",
                "mixed": "混合负载",
                "ramp": "阶梯负载",
                "steady": "持续负载",
                "offline": "控制器暂停",
            }[r["profile"]]
            title = {
                "burst": "突发短连接",
                "tcp-rtt": "TCP 小包",
                "bulk": "长连接",
                "udp": "UDP",
                "warm": "预热",
                "paused": "中断",
                "mixed": "混跑",
                "steady": "稳态",
            }.get(r["test"], r["test"])
            failure.append(
                f"{profile}第 {r['round']} 轮 · {LABELS[r['scope']]} · {title}　" + "，".join(details)
            )
    info = (
        f"{passed} / {len(runs)} 组通过全部校验。共 {totals['sessions']:,} 次会话，成功回显 {totals['successes']:,} 次，"
        f"失败 {totals['failed']:,} 次。应收 {totals['expected_events']:,} 条连接事件，实收 {actual:,} 条，"
        f"缺失 {totals['missing_events']:,} 条，多出 {totals['excess_events']:,} 条。"
    )
    good = passed == len(runs) and not failure
    if not good and not failure:
        failure.append("存在未通过协议、路径、字节或配对校验的组，详见原始结果。")
    return dict(
        quality="ok" if good else "warn",
        totals=info,
        issues="<br>".join(html.escape(x) for x in failure),
        verdict="各组回显和记录检查均通过" if good else "发现未通过完整性检查的样本",
    )


def render(env, runs, rows, legacy, options):
    def group(key, sc="both"):
        return cases(rows, "mixed" if key == "mixed" else "matrix", key, sc)

    def delta(key, field):
        return pct(mid(group(key), field), mid(group(key, "off"), field))

    def bounds(key, field, scope, scale=1, dec=0):
        values = [x[field] / scale for x in group(key, scope)]
        return f"{min(values):,.{dec}f} – {max(values):,.{dec}f}"

    store = {sc: storage(runs, sc) for sc in ("front", "both")}
    both = store["both"]
    seq = sorted(
        set(x["test"] for x in rows if x["profile"] == "ramp" and x["test"].startswith("cps")),
        key=lambda name: int(name[3:]),
    )
    ramps = []
    for test in seq:
        batch = cases(rows, "ramp", test)
        ramps.append(
            [
                f"{mid(batch, 'ops'):,.0f}",
                f"{mid(batch, 'p95'):,.0f}",
                f"{mid(batch, 'end_unaccounted'):,.0f}",
                f"{mid(batch, 'peak'):,.0f}",
                f"{mid(batch, 'drain'):.2f}",
                f"{mid(batch, 'Controller_cpu'):.1f}%",
                f"{mid(batch, 'Controller_written'):,.1f}",
                sum(x["missing_events"] for x in batch),
            ]
        )
    steady = cases(rows, "steady", "steady")
    offline = cases(rows, "offline", "paused")
    highest = cases(rows, "ramp", seq[-1])
    metrics = [
        ("单点存储，B / 次", legacy_storage(legacy, "front"), store["front"]["bytes"], 0),
        ("双点存储，B / 次", legacy_storage(legacy, "both"), both["bytes"], 0),
    ]
    for name, profile, key, field in [
        ("双点突发排空，秒", "matrix", "burst", "drain"),
        (f"双点 {int(seq[-1][3:]):,} 次/秒排空，秒", "ramp", seq[-1], "drain"),
    ]:
        metrics.append(
            (name, mid(cases(legacy, profile, key), field), mid(cases(rows, profile, key), field), 2)
        )
    storage_rows = []
    for key, s in store.items():
        storage_rows.append(
            [
                LABELS[key],
                f"{s['sessions']:,.0f}",
                f"{s['disk']:.2f}",
                f"{s['peak']:.2f}",
                f"{s['writes']:,.1f}",
                f"{s['bytes']:,.1f}",
            ]
        )
    parts = [
        ("记录及压缩块", both["data"], "#056a57"),
        ("检索词及关联索引", both["indexes"], "#7da7a4"),
        ("其他表和索引", both["disk"] - both["data"] - both["indexes"], "#c48d53"),
    ]
    bar = "".join(
        f'<div style="width:{100 * v / both["disk"]:.3f}%;background:{c}"></div>' for _, v, c in parts
    )
    legend = "".join(
        f'<span style="--c:{c}">{name} {v:.2f} MiB · {v / both["disk"]:.1%}</span>' for name, v, c in parts
    )
    first = min(s["StartMS"] for r in runs for s in r["phases"])
    day = datetime.datetime.fromtimestamp(
        first / 1000, datetime.timezone(datetime.timedelta(hours=8))
    ).date()
    host = options.host or env.get("host", "")
    environment = " · ".join(
        filter(
            None,
            [
                host,
                "Docker",
                f"Linux {runs[0]['kernel']} {env['arch']}",
                f"{env['vcpus']} vCPU 配额",
                f"{env['memory_mib']:,} MiB 内存",
                runs[0]["go"],
            ],
        )
    )
    require(len({(r["arch"], r["kernel"], r["go"]) for r in runs}) == 1, "Mismatched runtime environments")
    context = dict(
        **data_quality(rows, runs),
        date=day.isoformat(),
        environment=html.escape(environment),
        revision=html.escape(env["revision"]) + ("（含未提交改动）" if env.get("dirty") else ""),
        digest=html.escape(env["hopaxis_sha256"]),
        bulk=delta("bulk", "mbps"),
        burst=delta("burst", "ops"),
        saving=pct(both["bytes"], metrics[1][1]),
        front_bytes=store["front"]["bytes"],
        both_bytes=both["bytes"],
        curves="".join(
            [
                chart(rows, "并行长连接吞吐", "matrix", "bulk", "mbps", 1000, "Gbit/s", 2),
                chart(rows, "突发短连接处理量", "matrix", "burst", "ops", 1, "次/秒", 0),
                chart(rows, "突发短连接响应时间 P95", "matrix", "burst", "p95", 1000, "ms", 3),
                chart(rows, "长短连接混跑的长连接吞吐", "mixed", "mixed", "mbps", 1000, "Gbit/s", 2),
            ]
        ),
        main_n=len(group("bulk")),
        mixed_n=len(group("mixed")),
        ramp_n=len(highest),
        samples=table(
            ["审计范围", "TCP 小包 P95", "UDP P95", "混跑短连接 P95", "混跑控制器 CPU", "突发后排空"],
            [
                [
                    LABELS[i],
                    f"{mid(group('tcp-rtt', i), 'p95'):,.0f} μs",
                    f"{mid(group('udp', i), 'p95'):,.0f} μs",
                    f"{mid(group('mixed', i), 'p95'):,.0f} μs",
                    f"{mid(group('mixed', i), 'Controller_cpu'):.1f}%",
                    "—" if i == "off" else f"{mid(group('burst', i), 'drain'):.2f} 秒",
                ]
                for i in bench.SCOPES
            ],
        ),
        bounds=table(
            ["审计范围", "长连接 Gbit/s", "突发新连接/秒", "混跑 Gbit/s", "混跑短连接 P95，μs"],
            [
                [
                    LABELS[i],
                    bounds("bulk", "mbps", i, 1000, 2),
                    bounds("burst", "ops", i),
                    bounds("mixed", "mbps", i, 1000, 2),
                    bounds("mixed", "p95", i),
                ]
                for i in bench.SCOPES
            ],
        ),
        ramp=table(
            [
                "新连接/秒",
                "P95，μs",
                "停压未确认",
                "队列峰值，批",
                "排空，秒",
                "控制器 CPU",
                "写入 MiB",
                "缺失合计",
            ],
            ramps,
        ),
        duration=f"{mid(highest, 'elapsed'):.0f}",
        high_drain="、".join(f"{r['drain']:.2f}" for r in highest),
        steady=f"以每秒 {mid(steady, 'ops'):,.0f} 次新建连接持续 {mid(steady, 'elapsed'):.0f} 秒，队列峰值 {mid(steady, 'peak'):,.0f} 批，停压后 {mid(steady, 'drain'):.2f} 秒排空。",
        paused=f"暂停控制器 {mid(offline, 'elapsed'):.0f} 秒，期间成功回显 {mid(offline, 'successes'):,.0f} 次。恢复后 {mid(offline, 'drain'):.2f} 秒排空，补报 {mid(offline, 'end_backlog_records'):,.0f} 条。前置和 IX 队列文件峰值分别为 {mid(offline, 'peak_FrontQueue_file_MiB'):.2f} 和 {mid(offline, 'peak_IXQueue_file_MiB'):.2f} MiB。",
        storage=table(
            ["审计范围", "会话数", "有效页 MiB", "文件峰值 MiB", "控制器写入 MiB", "B / 次"], storage_rows
        ),
        bar=bar,
        legend=legend,
        comparison=table(
            ["同类负载", "此前测试", "本次测试", "变化"],
            [[name, f"{a:,.{n}f}", f"{b:,.{n}f}", pct(b, a)] for name, a, b, n in metrics],
        ),
        network=wire_report(options.wire, options.old_wire),
    )
    template = Template(Path(__file__).with_suffix(".html").read_text(encoding="utf-8"))
    return template.substitute(context), context["totals"]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "directory", type=Path, help="Directory with matrix, mixed, ramp, steady and offline JSON files"
    )
    parser.add_argument("--host", help="Optional hardware description supplied by the operator")
    parser.add_argument("--output", type=Path, default=OUTPUT, help="Output path without .html or .csv")
    parser.add_argument("--wire", type=Path, default=ROOT / "docs/bench-wire-v213.csv")
    parser.add_argument(
        "--old-wire", type=Path, default=ROOT / "docs/bench-wire-before.csv"
    )
    args = parser.parse_args()
    try:
        env, runs = load_runs(args.directory)
        rows = [phase_row(run, s) for run in runs for s in run["phases"]]
        legacy = read_csv(LEGACY)
        page, totals = render(env, runs, rows, legacy, args)
        keys = list(dict.fromkeys([*legacy[0], *rows[0]]))
        prefix = args.output
        prefix.parent.mkdir(parents=True, exist_ok=True)
        page = page.replace('href="bench-audit-v213.csv"', 'href="' + quote(prefix.with_suffix(".csv").name) + '"')
        page = page.replace('href="bench-audit.csv"', 'href="' + quote(os.path.relpath(LEGACY, prefix.parent)) + '"')
        with prefix.with_suffix(".csv").open("w", encoding="utf-8", newline="") as out:
            writer = csv.DictWriter(out, fieldnames=keys, lineterminator="\n")
            writer.writeheader()
            writer.writerows(rows)
        prefix.with_suffix(".html").write_text(page, encoding="utf-8")
        print(totals)
        print(f"{len(rows)} phases • {prefix}.csv • {prefix}.html")
    except (ValueError, KeyError, OSError, IndexError, ZeroDivisionError) as exc:
        parser.error(str(exc))


if __name__ == "__main__":
    main()
