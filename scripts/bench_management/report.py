#!/usr/bin/env python3
"""Summarize independent Linux NIC, process and data-plane time series."""
import argparse
import json
import math
import statistics
from pathlib import Path


def percentile(values, fraction):
    if not values:
        return None
    return round(sorted(values)[math.ceil(len(values)*fraction)-1],3)


def read(path):
    return [json.loads(line) for line in path.read_text().splitlines()]


def process(rows):
    start, end = rows[0], rows[-1]
    seconds=end["elapsed"]-start["elapsed"]
    delta={k: end[k]-start[k] for k in ("cpu_centisec","rx","tx","rx_packets","tx_packets","write_bytes","wchar","syscw")}
    assert all(x>=0 for x in delta.values())
    bursts=[v for row in rows for v in (row.get("tx_burst_s") or [])]
    delays=[round(b-a,3) for a,b in zip(bursts,bursts[1:])]
    return dict(delta,seconds=round(seconds,6),cpu_pct=round(delta["cpu_centisec"]/seconds,3),
                rss_median_kib=statistics.median(r["rss_kib"] for r in rows),rss_peak_kib=max(r["rss_kib"] for r in rows),
                peak_management_connections=max(r["management_tcp"] for r in rows),
                peak_fds=max(r["fds"] for r in rows),db_with_wal_peak=max(r["db_with_wal"] for r in rows),
                tx_bursts=len(bursts),tx_gap_p50=percentile(delays,.5),tx_gap_p95=percentile(delays,.95),
                tx_gap_max=percentile(delays,1),tx_gb100=round(delta["tx"]/seconds*.2592,4))


def report(path):
    events=read(path/"events.jsonl")
    log={row["stage"]:row for row in events}
    if "complete" not in log:
        raise RuntimeError(f"{path} did not finish")
    rows=read(path/"node.jsonl")
    node=process(rows)
    ctrl=process(read(path/"controller.jsonl"))
    seconds=node["seconds"]
    x=node["rx"]/seconds
    y=node["tx"]/seconds
    k=2592000/1e9
    before=log["before_first_enrollment"]["node"]
    joined=log["enrolled"]["node"]
    first=rows[0]
    last=rows[-1]
    app=None
    if "echo" in last:
        app={k: last["echo"][k]-first["echo"][k] for k in last["echo"]}
        assert app["failed"]==0
    return dict(case=log["prepare"]["case"],version=log["prepare"]["version"],binary=log["prepare"]["sha256"],
                image=log["prepare"]["image"],http1=log["prepare"]["http1"],node=node,controller=ctrl,
                cold={k:joined[k]-before[k] for k in ("rx","tx")},
                setup_and_warmup={k:first[k]-joined[k] for k in ("rx","tx")},echo=app,
                bytes_s=round(x+y,3),day_mb=[round(v*86400/1e6,4) for v in (x,y,x+y)],
                month_gb=[round((x+y)*k*n,5) for n in (1,100,1000)],controller_out_gb100=ctrl["tx_gb100"])


if __name__=="__main__":
    p=argparse.ArgumentParser()
    p.add_argument("inputs",nargs="+",type=Path)
    p.add_argument("--out",required=True,type=Path)
    p.add_argument("--partial",action="store_true")
    args=p.parse_args()
    args.out.mkdir(parents=True,exist_ok=True)
    summary=[]
    for source in args.inputs:
        for file in sorted(source.glob("*/events.jsonl")):
            if args.partial and not any(e["stage"]=="complete" for e in read(file)):
                continue
            summary.append(report(file.parent))
    (args.out/"summary.json").write_text(json.dumps(summary,indent=2)+"\n")
    table=["| 构建 | 场景 | 实测秒 | 每秒双向 B | 每天收 / 发 / 合计 MB | 每月 1 / 100 / 1000 台 GB | 控制器出站 100 台 GB |",
           "| --- | --- | ---: | ---: | ---: | ---: | ---: |"]
    for row in summary:
        table.append("| {} | {} | {:.3f} | {:.2f} | {} | {} | {:.2f} |".format(
            row["version"],row["case"],row["node"]["seconds"],row["bytes_s"],
            " / ".join("{:.3f}".format(n) for n in row["day_mb"]),
            " / ".join("{:.3f}".format(n) for n in row["month_gb"]),row["controller_out_gb100"]))
    table+=["","| 构建 | 场景 | 进程 | CPU % | RSS 中位 / 峰值 MiB | 写系统调用 | 写入 MB | 库含 WAL 峰值 MB | 管理连接峰值 | FD 峰值 | 发送突发 | 间隔 P50 / P95 秒 |",
            "| --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |"]
    for row in summary:
        for role in ["node","controller"]:
            v=row[role]
            table.append("| {} | {} | {} | {:.3f} | {:.1f} / {:.1f} | {} | {:.2f} | {:.2f} | {} | {} | {} | {} / {} |".format(
                row["version"],row["case"],role,v["cpu_pct"],v["rss_median_kib"]/1024,v["rss_peak_kib"]/1024,
                v["syscw"],v["write_bytes"]/1e6,v["db_with_wal_peak"]/1e6,v["peak_management_connections"],
                v["peak_fds"],v["tx_bursts"],v["tx_gap_p50"],v["tx_gap_p95"]))
    (args.out/"tables.md").write_text("\n".join(table)+"\n")
    print("\n".join(table[:len(summary)+2]))
