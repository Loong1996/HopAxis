#!/usr/bin/env python3
"""Use one v2.2.0 database over a real upgrade, outage and rollback cycle."""
import argparse
import contextlib
import http.client
import json
from pathlib import Path
import ssl
import sys
import time
import urllib.parse

from cluster import Cluster, wait
from run import DEFAULT, docker, write
from transport import check
sys.path.insert(0, str(Path(__file__).resolve().parents[2]/"sdk/examples"))
from management_traffic import ManagementTraffic


@contextlib.contextmanager
def session(lab):
    origin=urllib.parse.urlsplit(lab.origin)
    c=http.client.HTTPSConnection(origin.hostname,origin.port,context=ssl.create_default_context(cadata=lab.ca))
    c.request("POST","/api/v2/login",json.dumps({"password":lab.admin}),{"Content-Type":"application/json"})
    response=c.getresponse()
    assert response.status==200
    cookie=response.getheader("Set-Cookie").split(";")[0]
    response.read()
    try:
        yield ManagementTraffic(c,cookie)
    finally:
        c.request("POST","/api/v2/logout","{}",{"Content-Type":"application/json","Cookie":cookie})
        assert c.getresponse().status==200
        c.close()


def current(lab):
    rows=lab.api("state")["usage"] or []
    result={}
    for v in rows:
        if v["role"]!="entry":
            continue
        pair=result.setdefault(v["service_id"], [0,0])
        pair[0]+=v["rx"]
        pair[1]+=v["tx"]
        assert not v.get("incomplete")
    return result


def migration(args):
    records=[]
    with Cluster(args.bin,upgrade=True,profile="light") as lab:
        lab.register({"edge":"next","old":"old"})
        lab.echo()
        docker("exec","-d",lab.nodes["edge"],"/probe","echo","23001")
        lab.forward()
        totals={}
        def activity(n, service="line"):
            for _ in range(n):
                check(lab)
                totals[service]=totals.get(service,0)+512
        def settled(name):
            expected={k:[v,v] for k,v in totals.items()}
            wait(lambda: current(lab)==expected,timeout=45,interval=.6,why="metered usage "+name)
            actual=current(lab)
            assert actual==expected
            records.append(dict(stage=name,usage=actual))
            print("PASS",name,actual,flush=True)

        def restart(new):
            docker("exec",lab.ctrl,"sh","-ec","touch /tmp/new" if new else "rm -f /tmp/new")
            docker("restart","--time","7",lab.ctrl)
            lab.login_when_ready()
            assert lab.api("state")["fingerprint"]==lab.pin
            wait(lambda: all(n["online"] for n in lab.api("state")["nodes"]),why="restore liveness")
        activity(2)
        settled("v2.2.0")
        revision=lab.api("state")["revision"]
        restart(True)
        assert lab.api("state")["revision"]==revision
        with session(lab) as sdk:
            before=sdk.overview()
            assert before["config"]["default"]["mode"]=="legacy"
            assert not lab.traffic()["stream"]
            grant=sdk.override(before["config"]["revision"],["edge"],{"mode":"realtime"})
            wait(lambda: lab.traffic()["stream"],why="per-node activation")
            assert not lab.traffic("old")["stream"]
            assert sdk.node("edge")["override"]
            assert sdk.live(["edge"])["nodes"][0]["id"]=="edge"
            try:
                sdk.reset(before["config"]["revision"],["edge"])
            except RuntimeError as e:
                assert e.args[0]==409
            else:
                raise AssertionError("stale config was accepted")
            assert grant["revision"]>before["config"]["revision"]
        activity(3)
        settled("upgraded")
        docker("stop","--time","8",lab.ctrl)
        activity(7)
        time.sleep(12)
        activity(4)
        docker("start",lab.ctrl)
        lab.login_when_ready()
        wait(lambda: lab.traffic()["stream"],why="stream restarted")
        settled("durable_backlog")
        lab.forward(target=23001)
        activity(5)
        settled("retarget")
        lab.catalog["services"][0]["disabled"]=True
        lab.apply(lab.catalog)
        lab.catalog["services"]=[]
        lab.apply(lab.catalog)
        lab.catalog["services"]=[{"id":"replacement","template_id":"fwd","target":"127.0.0.1:23000","port":22000}]
        lab.apply(lab.catalog)
        activity(4,"replacement")
        settled("same_port_new_rule")
        with session(lab) as sdk:
            policy=sdk.overview()["config"]
            sdk.reset(policy["revision"],["edge"])
        wait(lambda: not lab.traffic()["stream"],why="legacy fallback")
        restart(False)
        activity(2,"replacement")
        settled("rolled_back")
        restart(True)
        with session(lab) as sdk:
            policy=sdk.overview()["config"]
            sdk.set_default(policy["revision"],{"mode":"adaptive"})
        wait(lambda: lab.traffic()["stream"],why="re-negotiation")
        assert not lab.traffic("old")["capable"]
        assert current(lab)==records[-1]["usage"]
        records.append(dict(stage="reverified",mode=lab.traffic()["mode"],usage=current(lab)))
    write(args.out,records)


if __name__=="__main__":
    parser=argparse.ArgumentParser()
    parser.add_argument("--bin",default=DEFAULT,type=Path)
    parser.add_argument("--out",required=True,type=Path)
    migration(parser.parse_args())
