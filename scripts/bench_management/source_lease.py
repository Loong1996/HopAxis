#!/usr/bin/env python3
"""Authorized source diagnostics must expire independently of forwarding."""
import argparse
import hashlib
import os
from pathlib import Path
import time

from cluster import Cluster,wait
from run import DEFAULT,docker,write
from scenarios import Session
from transport import check


def test(args):
    if args.out.exists():raise FileExistsError(args.out)
    args.out.parent.mkdir(exist_ok=True,parents=True)
    report={"sha256":hashlib.sha256((args.bin/"next").read_bytes()).hexdigest(),"samples":[]}
    with Cluster(args.bin) as lab:
        lab.register({"edge":"next"})
        lab.echo()
        lab.forward()
        auth=Session(lab,"admin")
        def status():return auth.call("management-traffic?node=edge")
        def view():return auth.call("sources/geography",{})
        def clear():
            row=view()
            assert not row["enabled"] and not any(row[k] for k in ("rx","tx","total"))
        def permission(enabled):
            seen=status()["last_seen"]
            start=time.monotonic()
            auth.call("sources",dict(action="enable",confirm=True,hours=2,regions=[]) if enabled else dict(action="stop"))
            wait(lambda:status()["last_seen"]!=seen,timeout=12,interval=.1,why="exchange after opt-in change")
            report["samples"].append(dict(enabled=enabled,exchange_seen_ms=round(1000*(time.monotonic()-start))))
            print("permission",report["samples"][-1],flush=True)
            if not enabled:clear()
        total=0
        def echo(times):
            nonlocal total
            for _ in range(times):
                check(lab)
                total+=512
        def seen(amount):
            row=view()
            summary={k:row[k] for k in ("enabled","total","rx","tx","limited","gap")}
            if summary!=report.get("latest"):
                print("sources",summary,flush=True)
                report["latest"]=summary
            return row["enabled"] and row["rx"]==row["tx"]==amount and row["total"]==1
        wait(lambda:status()["stream"],why="event stream")
        clear()
        permission(True)
        # Require the stock adaptive policy to reach its idle cap without
        # a source on this machine or any visible real-time viewer.
        wait(lambda:status().get("traffic",{}).get("interval")==8,timeout=145,interval=2,
             why="eight-second idle diagnostics")
        details=status()
        assert not details["live"] and not details["override"] and details["policy"]["mode"]=="adaptive"
        assert details["traffic"]["idle"]
        report["idle_seconds"]=details["traffic"]["interval"]
        print("idle",report["idle_seconds"],flush=True)
        started=time.monotonic()
        echo(1)
        wait(lambda:seen(512),timeout=12,interval=.12,why="first activity observed after idle")
        report["first_echo_observed_ms"]=round(1000*(time.monotonic()-started))
        permission(False)
        echo(2)
        clear()
        permission(True)
        assert view()["total"]==0
        time.sleep(.25)
        echo(2)
        wait(lambda:seen(1024),timeout=12,interval=.2,why="only fresh observations after new consent")
        docker("stop","--time","7",lab.ctrl)
        stopped=time.monotonic()
        echo(3)
        time.sleep(16)
        echo(3)
        report["outage_seconds"]=round(time.monotonic()-stopped,3)
        docker("start",lab.ctrl)
        time.sleep(.6)
        auth=Session(lab,"admin")
        wait(lambda:status()["stream"] and status()["online"],timeout=60,interval=.4,why="event recovery")
        print("restored",status()["mode"],flush=True)
        clear()
        echo(2)
        time.sleep(6)
        clear()
        # Re-enabling collection must not authorize data from the outage.
        permission(True)
        time.sleep(.3)
        echo(1)
        wait(lambda:seen(512),timeout=13,interval=.2,why="empty source session after restart")
        # Keep reading through one ordinary check. No late outage samples
        # should be admitted using the freshly issued one-use credential.
        time.sleep(6)
        assert seen(512)
        fresh=[report["latest"][k] for k in ("rx","tx")]
        permission(False)
        def settled():
            rows=[v for v in (auth.call("state").get("usage") or []) if v.get("role")=="entry"]
            assert all(v["service_id"]=="line" and not v.get("incomplete") for v in rows)
            return sum(v["rx"] for v in rows)==total==sum(v["tx"] for v in rows)
        wait(settled,timeout=68,interval=.8,why="independent retained settlement")
        report.update(confirmed_each_direction=total,offline_echo_each_direction=6*512,
                      fresh_source_rx_tx=fresh,late_source_bytes=sum(fresh)-1024)
    write(args.out,report)
    print("PASS",report,flush=True)


if __name__=="__main__":
    os.umask(0o077)
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--bin",type=Path,default=DEFAULT)
    p.add_argument("--out",type=Path,required=True)
    test(p.parse_args())
