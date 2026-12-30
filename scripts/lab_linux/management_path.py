#!/usr/bin/env python3
"""One real Linux Node over two test-only veths in a fresh offline VM.

No route, packet rule, traffic shaper or process on the user's host is changed.
The guest has no default route. netem only touches the generated namespace.
"""
import argparse
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess as sp
import sys
import time

import lab
from ingress import Guest,ROOT
sys.path.insert(0,str(ROOT/"scripts/bench_management"))
from cluster import Cluster,wait
from transport import quantiles
from run import write

SETUP="""set -eu
test "$(uname -s)" = Linux
test "$(uname -m)" = aarch64
test "$(cat /proc/1/comm)" = systemd
test -z "$(ip route show default)"
test -z "$(ip -6 route show default)"
test -z "$(ip netns list)"
command -v tc >/dev/null
touch /run/isolated-management-lab
ip netns add mgmt-test
ip -n mgmt-test link set lo up
ip addr add 198.19.0.1/32 dev lo
for i in 1 2; do
 ip link add local$i type veth peer name lane$i netns mgmt-test
 ip link set local$i up
 ip -n mgmt-test link set lane$i up
 ip addr add 198.18.$i.1/24 dev local$i
 ip -n mgmt-test addr add 198.18.$i.2/24 dev lane$i
done
ip -n mgmt-test route add 198.19.0.1/32 via 198.18.1.1 dev lane1
test -z "$(ip -n mgmt-test route show default)"
test -z "$(ip -n mgmt-test -6 route show default)"
ip netns exec mgmt-test tc qdisc add dev lane1 root netem delay 1ms
ip netns exec mgmt-test tc qdisc del dev lane1 root
uname -r
cat /etc/debian_version
"""

START="""set -eu
test -f /run/isolated-management-lab
chmod 700 /root/hopaxis /root/probe
systemd-run --quiet --unit=lab-control -p Environment=GOMAXPROCS=2 /root/hopaxis controller \
 --data /root/control --listen 0.0.0.0:19443 --profile light --advertise https://198.19.0.1:19443
systemd-run --quiet --unit=lab-target /usr/sbin/ip netns exec mgmt-test /root/probe echo
timeout 20 bash -c 'until test -s /root/control/controller-ca.pem && test -s /root/control/admin-password; do sleep .2; done'
"""
NS="test -f /run/isolated-management-lab && ip netns exec mgmt-test "


@contextmanager
def isolated():
    if sys.platform!="darwin" or os.uname().machine!="arm64":
        raise RuntimeError("requires the offline macOS ARM64 VM harness")
    vm=Guest("traffic-"+secrets.token_hex(5))
    with socket.socket() as sock:
        sock.bind(("127.0.0.1",0))
        port=sock.getsockname()[1]
    try:
        lab.run(sys.executable,"-B",lab.__file__,"create",vm.name,"--memory","1280","--publish",str(port)+":19443",stdout=sp.DEVNULL)
        vm.run(SETUP)
        yield vm,"https://127.0.0.1:"+str(port)
    finally:
        if (vm.path/"instance.json").exists():
            lab.run(sys.executable,"-B",lab.__file__,"destroy",vm.name,"--force",stdout=sp.DEVNULL)


class Panel:
    api=Cluster.api
    login=Cluster.login
    apply=Cluster.apply

    def __init__(self,vm,origin,folder):
        self.origin,self.vm=origin,vm
        vm.send(folder/"next","/root/hopaxis")
        vm.send(folder/"agent","/root/probe")
        vm.run(START)
        self.admin=vm.run("cat /root/control/admin-password",capture=True).decode().strip()
        self.ca=vm.run("cat /root/control/controller-ca.pem",capture=True).decode()
        self.login()
        self.pin=self.api("state")["fingerprint"]
        self.catalog={"nodes":[dict(id="edge",name="test",address="127.0.0.1",bind="127.0.0.1",pool="22000-22010")]}
        self.apply(self.catalog)
        token=self.api("nodes/edge/enroll",{})["token"]
        vm.run("umask 077; cat >/root/token",token.encode())
        vm.run(f"""systemd-run --quiet --unit=lab-worker -p Environment=GOMAXPROCS=2 \
            /usr/sbin/ip netns exec mgmt-test /root/hopaxis node \
            --controller https://198.19.0.1:19443 --id edge --fingerprint {self.pin} \
            --data /root/node --token-file /root/token""")
        wait(lambda:self.status()["stream"],why="first authenticated stream")
        self.port=22001
        self.catalog.update(templates=[dict(id="fixture",protocol="tcp",driver="native",allow=["127.0.0.1"],paths=[dict(entry="edge")],meter=True)],
                            services=[dict(id=label,template_id="fixture",port=port,target="127.0.0.1:23000")
                                      for label,port in [("persistent",22000),("changes",self.port)]])
        self.apply(self.catalog)
        self.echo(self.port)
        vm.run("systemd-run --quiet --unit=lab-load /usr/sbin/ip netns exec mgmt-test /root/probe load 1")
        vm.run("timeout 5 bash -c 'until test -s /tmp/stats; do sleep .15; done'")

    def status(self):
        v=self.api("management-traffic?node=edge")
        return {k:v.get(k) for k in ["online","stream","opened","stream_protocol","mode","last_seen","stale"]}

    def echo(self,port):
        assert port in (22000,22001,22002)
        data=json.loads(self.vm.run(NS+"/root/probe verify "+str(port),capture=True))
        assert data["bytes"]==512

    def change(self):
        self.port=22001+int(self.port==22001)
        self.catalog["services"][1]["port"]=self.port
        rev=self.api("state")["revision"]
        plan=self.api("plans",{"revision":rev,"catalog":self.catalog})
        job=self.api("plans/"+plan["id"]+"/apply",{})["job"]
        assert job["status"]=="pending"
        return job["id"],job["revision"]

    def ack(self,identifier,revision):
        def done():
            status=self.api("jobs/"+identifier)["status"]
            if status not in ("pending","succeeded"):raise AssertionError(status)
            return status=="succeeded"
        wait(done,timeout=95,interval=.12,why="node acknowledgement")
        self.echo(self.port)
        details=self.api("management-traffic?node=edge").get("delivery",[])
        return next((row for row in details if row["revision"]==revision),None)

    def snapshot(self):
        raw=self.vm.run(NS+"""python3 -""",b"""
import json,time,subprocess as sp
from pathlib import Path
def load(*args):
 return json.loads(sp.check_output(args))
interfaces={}
for name in ['lo','lane1','lane2']:
 iface=load('ip','-j','-s','link','show','dev',name)[0]
 counters=iface.get('stats64') or iface['stats']
 interfaces[name]={key:counters[key]['bytes'] for key in ['rx','tx']}
discipline=load('tc','-s','-j','qdisc','show','dev','lane1')
route=load('ip','-j','route','show','198.19.0.1/32')
print(json.dumps(dict(at=time.time(),interfaces=interfaces,qdisc=discipline,via=route[0]['dev'] if route else None,
                      echo=json.loads(Path('/tmp/stats').read_text()))))
""",capture=True)
        data=json.loads(raw)
        assert data["echo"]["failed"]==0
        data["status"]=self.status()
        return data


def run(opts):
    out=opts.out
    out.mkdir(parents=True,exist_ok=False)
    report={"samples":[],"phases":{},"sha256":hashlib.sha256((opts.bin/"next").read_bytes()).hexdigest()}
    with isolated() as (vm,origin):
        panel=Panel(vm,origin,opts.bin)
        def step(name):
            data=panel.snapshot()
            report["phases"][name]=data
            write(out/"measurements.json",report)
            print(name,"on",data["status"]["online"],"stream",data["status"]["stream"],
                  "via",data["via"],"echo",data["echo"]["roundtrips"],flush=True)
            return data
        initial=step("clean")
        vm.run(NS+"tc qdisc add dev lane1 root netem delay 80ms 20ms loss random 2%")
        for _ in range(opts.samples):
            started=time.monotonic()
            job,revision=panel.change()
            trace=panel.ack(job,revision)
            elapsed=round((time.monotonic()-started)*1000,1)
            report["samples"].append(dict(revision=revision,trace=trace,echo_ms=elapsed))
        report["with_echo_ms"]=quantiles([v["echo_ms"] for v in report["samples"]])
        traces=[v["trace"] for v in report["samples"] if v["trace"]]
        if traces:report["ack_ms"]=quantiles([v["ack_ms"]-v["ready_ms"] for v in traces])
        delayed=step("impaired")
        # A deliberately silent management path. Leave loopback forwarding up.
        vm.run(NS+"tc qdisc replace dev lane1 root netem loss 100%")
        down=time.monotonic()
        task,revision=panel.change()
        for _ in range(28):
            panel.echo(22000)
            assert panel.api("jobs/"+task)["status"]=="pending"
            time.sleep(.94)
        report["outage_s"]=round(time.monotonic()-down,3)
        offline=step("disconnected")
        assert not offline["status"]["online"],offline["status"]
        assert offline["echo"]["roundtrips"]>delayed["echo"]["roundtrips"]+23
        resume=time.monotonic()
        vm.run("test -f /run/isolated-management-lab && ip -n mgmt-test route replace 198.19.0.1/32 via 198.18.2.1 dev lane2 && ip -n mgmt-test link set lane1 down")
        def recovered():
            current=panel.status()
            if current["stream"] and current["opened"]!=initial["status"]["opened"]:
                report.setdefault("stream_after_move_s",round(time.monotonic()-resume,3))
            job=panel.api("jobs/"+task)
            if job["status"] not in ("pending","succeeded"):raise AssertionError(job["status"])
            if job["status"]=="succeeded" and "apply_after_move_s" not in report:
                report["recovered_trace"]=panel.ack(task,revision)
                report["apply_after_move_s"]=round(time.monotonic()-resume,3)
            return "stream_after_move_s" in report and "apply_after_move_s" in report
        wait(recovered,timeout=95,interval=.2,why="correlated receipt and stream on second link")
        moved=step("moved")
        assert moved["via"]=="lane2" and moved["status"]["online"]
        assert moved["interfaces"]["lane2"]["rx"]>offline["interfaces"]["lane2"]["rx"]
        job,revision=panel.change()
        panel.ack(job,revision)
        panel.echo(22000)
        step("confirmed")
        write(out/"summary.json",report)
        print("PASS independent management and business paths, single pending revision, identity retained",flush=True)


if __name__=="__main__":
    os.umask(0o077)
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--bin",type=Path,required=True)
    p.add_argument("--out",type=Path,required=True)
    p.add_argument("--samples",type=int,default=40)
    run(p.parse_args())
