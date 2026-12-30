#!/usr/bin/env python3
"""Controlled Linux endpoint capacity. Real Node.Run replicas and protocol-only clients."""
import argparse
import hashlib
import http.client
import json
from pathlib import Path
import ssl
import time
import urllib.parse

from cluster import Cluster
from run import DEFAULT, docker, wait, write


def enrollment(lab, ids):
    # One persistent login to issue independent, expiring enrollment tokens.
    host = urllib.parse.urlsplit(lab.origin)
    client = http.client.HTTPSConnection(host.hostname, host.port, timeout=20,
                                        context=ssl.create_default_context(cadata=lab.ca))
    headers = {"Content-Type": "application/json"}
    def call(path, body):
        client.request("POST", "/api/v2/" + path, json.dumps(body), headers)
        response = client.getresponse()
        if response.status != 200:
            raise RuntimeError(path, response.status)
        if path=="login":
            headers["Cookie"] = response.getheader("Set-Cookie").split(";")[0]
        return json.load(response)
    try:
        call("login", {"password": lab.admin})
        tokens = [call(f"nodes/{name}/enroll", {})["token"] for name in ids]
        call("logout", {})
        return json.dumps(tokens).encode()
    finally:
        client.close()


def run(args, count, mode):
    out = args.out / f"{mode}-{count}.json"
    if out.exists():
        raise FileExistsError(out)
    report = {"mode": mode, "replicas": count, "progress": [], "steady": [], "observed": [],
              "seconds":args.seconds,"warmup":args.warmup if mode=="real" else 0,
              "sha256":{k:hashlib.sha256((args.bin/k).read_bytes()).hexdigest() for k in ["agent","fleet","next"]}}
    ids = ["n" + str(n) for n in range(count)]
    start = time.monotonic()
    with Cluster(args.bin, profile="light") as lab:
        report["image"]=lab.image
        fleet = lab.key+"-fleet"
        lab.apply({"nodes": [{"id": name, "address": "127.0.0.1"} for name in ids]})
        data = enrollment(lab, ids)
        report["prepare_seconds"] = round(time.monotonic() - start, 3)
        docker("run", "-d", "--pull", "never", "--name", fleet, "--network", lab.key,
               "--label", f"hopaxis.management.lab={lab.key}", "--cap-drop", "ALL",
               "--security-opt=no-new-privileges", "--ulimit", "nofile=16384:16384",
               "--memory", "3g", "--cpus", "2", "-e", "GOMAXPROCS=2", "-e", "GOMEMLIMIT=2200MiB",
               "--mount", f"type=bind,src={lab.directory}/fleet,dst=/fleet,readonly",
               "--mount", f"type=bind,src={lab.directory}/agent,dst=/probe,readonly",
               lab.image, "sh", "-ec", 'until [ -s /tmp/join ]; do sleep .1; done; '
               f'exec /fleet {lab.endpoint} {lab.pin} {mode} < /tmp/join')
        lab.stack.callback(docker, "rm", "-f", fleet, check=False)

        def snapshot():
            return {role: json.loads(docker("exec", c, "/probe", "sample"))
                    for role, c in [("fleet",fleet),("controller",lab.ctrl)]}
        def view():
            started=time.monotonic()
            nodes = lab.api("management-traffic")["nodes"]
            stamps=[x["traffic"]["at"] for x in nodes if x.get("traffic")]
            return dict(online=sum(x["online"] for x in nodes),streams=sum(x["stream"] for x in nodes),
                        telemetry=len(stamps),oldest=min(stamps,default=None),latest=max(stamps,default=None),
                        reconnects=sum(x.get("traffic",{}).get("month",{}).get("reconnects",0) for x in nodes),
                        pulse=sum(x["mode"]=="pulse" for x in nodes),seen=len(nodes),
                        requests=sum(x.get("traffic",{}).get("month",{}).get("requests",0) for x in nodes),
                        retries=sum(x.get("traffic",{}).get("month",{}).get("retries",0) for x in nodes),
                        view_ms=round((time.monotonic()-started)*1000))
        def convergence(started, stage):
            while True:
                state=view()
                elapsed=round(time.monotonic()-started,3)
                report["progress"].append(dict(stage=stage,elapsed=elapsed,**state))
                if count==state["streams"]==state["online"]==state["pulse"]==state["seen"]:
                    report[stage+"_seconds"]=elapsed
                    print(mode,count,stage,elapsed,flush=True)
                    return
                if elapsed>100:
                    write(out,report)
                    raise TimeoutError(stage)
                wait(.5)
        launch=time.monotonic()
        docker("exec","-i",fleet,"sh","-ec","umask 077; cat > /tmp/keys; mv /tmp/keys /tmp/join",data=data)
        del data
        convergence(launch,"enrolled")
        if mode=="real":
            wait(args.warmup)
        try:
            report["start"]=view()
        except Exception:
            # A failed observer call is not evidence of fleet convergence.
            # Preserve resource counters before tearing down this trial.
            report["observation_failure"]=snapshot()
            write(out.with_suffix(".failed.json"),report)
            raise
        initial=snapshot()
        report["steady"].append(initial)
        while report["steady"][-1]["fleet"]["unix_ms"] - initial["fleet"]["unix_ms"] < args.seconds*1000:
            wait(min(10,args.seconds))
            report["steady"].append(snapshot())
            if (len(report["steady"])-1)%6==0:
                at=round((report["steady"][-1]["fleet"]["unix_ms"]-initial["fleet"]["unix_ms"])/1000,3)
                report["observed"].append(dict(elapsed=at,**view()))
                write(out.with_suffix(".partial.json"),report)
                print(mode,count,"steady",at,flush=True)
        report["end"]=view()
        if mode=="real":
            assert all(x["fleet"].get("node_databases")==count for x in report["steady"]), "incomplete instance count"
        if any(row["online"]!=count or row["streams"]!=count or row["pulse"]!=count for row in [report["start"],*report["observed"],report["end"]]):
            write(out,report)
            raise AssertionError("steady state lost connectivity")
        docker("stop","--time","9",lab.ctrl)
        wait(2)
        restart=time.monotonic()
        docker("start",lab.ctrl)
        # Docker reports a running container before its TLS listener is ready.
        # The clock must include this interval. Preserve failed observations
        # and never retry authentication failures or certificate mismatches.
        report["startup_eof_seconds"]=lab.login_when_ready(restart)
        report["first_login_seconds"]=round(time.monotonic()-restart,3)
        convergence(restart,"reconnected")
        report["final"]=view()
        if args.restore_seconds:
            # A fleet can initially converge and then experience extra
            # resets when the first deferred kernel inventories arrive.
            # Sample a full readiness cycle before claiming stability.
            watch=time.monotonic()
            report["after_restart"]=[]
            while True:
                state=view()
                elapsed=round(time.monotonic()-watch,3)
                report["after_restart"].append(dict(elapsed=elapsed,state=state,counters=snapshot()))
                write(out.with_suffix(".partial.json"),report)
                if not count==state["streams"]==state["online"]==state["pulse"]==state["seen"]:
                    raise AssertionError("post-restart convergence lost")
                if elapsed>=args.restore_seconds:break
                wait(min(5,args.restore_seconds-elapsed))
            print(mode,count,"post-restart healthy",elapsed,flush=True)
        report["runner"]=json.loads(docker("exec",fleet,"cat","/tmp/report"))
        assert report["runner"]["stopped"]==0
        report["result"]="passed"
    write(out,report)
    out.with_suffix(".partial.json").unlink(missing_ok=True)


if __name__=="__main__":
    p=argparse.ArgumentParser()
    p.add_argument("--bin",default=DEFAULT,type=Path)
    p.add_argument("--out",required=True,type=Path)
    p.add_argument("--modes",nargs="+",choices=["real","simulated"],default=["real","simulated"])
    p.add_argument("--counts",nargs="+",type=int,default=[100,500,1000])
    p.add_argument("--warmup",type=int,default=65)
    p.add_argument("--seconds",type=int,default=60)
    p.add_argument("--restore-seconds",type=int,default=0,help="Keep checking the fleet after all streams and baselines recover")
    args=p.parse_args()
    args.out.mkdir(parents=True,exist_ok=True)
    for mode in args.modes:
        for count in args.counts:
            assert 1<=count<=1000
            run(args,count,mode)
