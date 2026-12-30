#!/usr/bin/env python3
"""Exercise an actual encrypted management proxy on an internal Docker network.

The test controller and node hold their own keys. The fixture sees only byte
counts, connection timestamps and raw encrypted records. It cannot connect
to any target other than that run's privately addressed test controller.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import time

from cluster import Cluster,wait
from run import DEFAULT,docker,write
from scenarios import Session
from transport import check,quantiles


class Buffered(Cluster):
    def connect(self):
        self.catalog={"nodes":[dict(id="edge",address="127.0.0.1",bind="127.0.0.1",pool="22000-22999")]}
        self.apply(self.catalog)
        token=self.api("nodes/edge/enroll",{})["token"]
        edge=self.key+"-edge"
        self.nodes["edge"]=edge
        self.gate=self.key+"-buffer"
        self.run(edge,"next","sh","-ec",'while ! test -f /tmp/start; do sleep .1; done; '
                 f'exec /hopaxis node --controller {self.endpoint} --id edge --fingerprint {self.pin} '
                 '--data /state --token-file /tmp/token --proxy-file /tmp/controller-proxy')
        docker("run","-d","--pull","never","--name",self.gate,"--network",self.key,
               "--label",f"hopaxis.management.lab={self.key}","--cap-drop","ALL","--security-opt=no-new-privileges",
               "--tmpfs","/tmp:rw,nosuid,nodev,noexec,size=8m","-e","GOMAXPROCS=2",
               "--mount",f"type=bind,src={self.directory}/buffer,dst=/buffer,readonly",
               "--mount",f"type=bind,src={self.directory}/agent,dst=/probe,readonly",
               self.image,"/buffer",self.key)
        self.stack.callback(docker,"rm","-f",self.gate,check=False)
        self.adminAPI=Session(self,"admin")
        wait(lambda:docker("exec",self.gate,"sh","-ec","test -s /tmp/links && echo yes || true"),timeout=10,why="buffer")
        self.before=self.snapshot()
        docker("exec","-i",edge,"sh","-ec","umask 077; cat >/tmp/token; "
               f"echo http://{self.gate}:3128 >/tmp/controller-proxy; touch /tmp/start",data=token.encode())
        wait(lambda:self.status()["stream"],timeout=40,why="proxied SSE stream")
        self.joined=self.snapshot()
        self.echo()
        self.port=22000
        self.forward(self.port)
        check(self,self.port)
        assert self.links()["links"]

    def status(self):
        data=self.adminAPI.call("management-traffic?node=edge")
        counters=data.get("traffic",{})
        return dict(stream=data["stream"],online=data["online"],protocol=data.get("stream_protocol"),
                    opened=data.get("opened"),mode=counters.get("stream"),fallback=counters.get("reason"),
                    reconnects=(counters.get("month") or {}).get("reconnects",0),
                    retries=(counters.get("month") or {}).get("retries",0))

    def links(self):
        return json.loads(docker("exec",self.gate,"cat","/tmp/links"))

    def snapshot(self):
        return {role:json.loads(docker("exec",node,"/probe","sample"))
                for role,node in [("node",self.nodes["edge"]),("controller",self.ctrl),("proxy",self.gate)]}

    def mode(self,action,identity=0,delay=0):
        docker("exec","-i",self.gate,"sh","-ec","umask 077; cat > /tmp/set; mv /tmp/set /tmp/gate",
               data=json.dumps(dict(action=action,id=identity,delay=delay)).encode())
        wait(lambda:self.links()["mode"]==action,timeout=5,why="buffer control")

    def change(self):
        self.port=22000+int(self.port==22000)
        requested=time.monotonic()
        job=self.forward(self.port)
        check(self,self.port)
        applied_ms=round((time.monotonic()-requested)*1000)
        data=self.adminAPI.call("management-traffic?node=edge")
        for row in data.get("delivery",[]):
            if row["revision"]==job["revision"]:return {**row,"job_and_echo_ms":applied_ms}
        return {"revision":job["revision"],"job_and_echo_ms":applied_ms}

    def separate_stream(self):
        # With HTTP/1.1 the Node only sends one GET on its SSE socket.
        # The other socket continues to exchange fresh heartbeats.
        def idle():
            snapshot=self.links()
            active=snapshot["links"] or []
            if len(active)!=2:return None
            idle,recent=sorted(active,key=lambda row:row["last_tx"])
            if recent["last_tx"]-idle["last_tx"]>3200 and idle["tx"]<recent["tx"]:
                return idle["id"]
        return wait(idle,timeout=32,interval=.4,why="distinct stream and request sockets")


def run(args,h1):
    result=dict(http1=h1,delay_ms=args.delay,image=None,measurements=[])
    path=args.out/("h1.json" if h1 else "h2.json")
    if path.exists():raise FileExistsError(path)
    try:
        with Buffered(args.bin,http1=h1,profile="light") as lab:
            result["image"]=lab.image
            result["binary"]=hashlib.sha256((lab.directory/"next").read_bytes()).hexdigest()
            lab.connect()
            result["before"]=lab.before
            result["after_join"]=lab.joined
            state=lab.status()
            assert state["protocol"]==("HTTP/1.1" if h1 else "HTTP/2.0"),state
            started=time.monotonic()
            def marker(key):
                row=dict(stage=key,elapsed_s=round(time.monotonic()-started,3),status=lab.status(),
                         counters=lab.snapshot(),links=lab.links())
                result["measurements"].append(row)
                write(path,result)
                print("h1" if h1 else "h2",key,row["status"]["mode"],row["elapsed_s"],flush=True)
                return row
            marker("ready")
            lab.mode("delay",delay=args.delay)
            delayed=[lab.change() for _ in range(args.samples)]
            result["delayed"]=delayed
            result["delayed_ack_ms"]=quantiles([row["ack_ms"]-row["ready_ms"] for row in delayed if row.get("ack_ms")])
            assert len(delayed)==result["delayed_ack_ms"]["n"]
            lab.mode("pass")
            marker("delay-complete")
            if h1:
                stream=lab.separate_stream()
                before=marker("before-buffer")
                lab.mode("hold",identity=stream)
                held=time.monotonic()
                result["buffered_job"]=lab.change()
                if not any(v["id"]==stream and v["held"] for v in lab.links()["links"]):
                    raise AssertionError("no downlink bytes held")
                events=[]
                while time.monotonic()-held<54:
                    sample=lab.status()
                    if not events or sample!=events[-1]["state"]:
                        events.append(dict(elapsed=round(time.monotonic()-held,3),state=sample))
                    if sample["stream"] and sample["opened"]!=before["status"]["opened"]:break
                    check(lab,lab.port)
                    time.sleep(.35)
                result["buffer_timeline"]=events
                lab.mode("pass")
                assert any(v["state"]["mode"]=="poll" or not v["state"]["stream"] for v in events),events
                assert sample["stream"] and sample["opened"]!=before["status"]["opened"]
                marker("buffer-recovered")
                result["post_buffer_job"]=lab.change()
            prior=marker("before-cut")
            lab.mode("cut")
            outage=time.monotonic()
            successful=0
            while time.monotonic()-outage<args.cut:
                check(lab,lab.port)
                successful+=1
                time.sleep(.5)
            result["successful_new_business_connections_during_cut"]=successful
            marker("during-cut")
            restore=time.monotonic()
            lab.mode("pass")
            wait(lambda:lab.status()["stream"] and lab.status()["opened"]!=prior["status"]["opened"],
                 timeout=55,interval=.15,why="proxy recovery")
            result["recover_seconds"]=round(time.monotonic()-restore,3)
            result["post_cut_job"]=lab.change()
            marker("confirmed")
            result["success"]=True
    finally:
        write(path,result)


if __name__=="__main__":
    os.umask(0o077)
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--bin",type=Path,default=DEFAULT)
    p.add_argument("--out",type=Path,required=True)
    p.add_argument("--samples",type=int,default=20)
    p.add_argument("--cut",type=int,default=12)
    p.add_argument("--delay",type=int,default=65)
    p.add_argument("--protocols",nargs="+",choices=["h1","h2"],default=["h1","h2"])
    args=p.parse_args()
    args.out.mkdir(parents=True,exist_ok=False)
    for protocol in args.protocols:run(args,protocol=="h1")
