#!/usr/bin/env python3
"""Compare live scopes and independent opt-in features on real Linux NICs.

Dedicated internal Docker network, no exposed ports or real providers. The
only bot endpoint is a local webhook receiving secret-authenticated, synthetic private-chat
updates. No bot token or outbound transport exists in this experiment.
"""
import argparse
from contextlib import ExitStack
import datetime as dt
import hashlib
import http.client
import json
import os
from pathlib import Path
import secrets
import ssl
import time
import urllib.parse

from cluster import Cluster,wait
from portal import user,denied
from report import read,process,percentile
from run import DEFAULT,docker,watch,write
from transport import check


class Session:
    """Reuse local test connections; never follow redirects or log secrets."""
    def __init__(self,lab,role=None,creds=None):
        host=urllib.parse.urlsplit(lab.origin)
        assert host.scheme=="https" and host.hostname=="127.0.0.1"
        self.port=host.port
        self.tls=ssl.create_default_context(cadata=lab.ca)
        self.connection=None
        self.cookie=None
        self.deadline=0.
        self.requests=0
        lab.stack.callback(self.close)
        if role:
            self.call("login" if role=="admin" else "portal/login",
                      {"password":lab.admin} if role=="admin" else creds)

    def close(self):
        if self.connection:self.connection.close()

    def call(self,path,payload=None,secret=None):
        if time.monotonic()>=self.deadline:
            self.close()
            self.connection=http.client.HTTPSConnection("127.0.0.1",self.port,context=self.tls,timeout=14)
            self.deadline=time.monotonic()+60
        headers={"Content-Type":"application/json"}
        if self.cookie:headers["Cookie"]=self.cookie
        if secret:
            assert path=="bots/telegram" and self.cookie is None
            headers["X-Telegram-Bot-Api-Secret-Token"]=secret
        self.connection.request("POST" if payload is not None else "GET","/api/v2/"+path,
                                None if payload is None else json.dumps(payload),headers)
        self.requests+=1
        response=self.connection.getresponse()
        data=response.read()
        if response.status!=200:raise RuntimeError(path,response.status)
        if path in ("login","portal/login"):
            self.cookie=response.getheader("Set-Cookie").split(";")[0]
        return json.loads(data)


class Lab(Cluster):
    def __init__(self,binary,bots):
        super().__init__(binary)
        self.secret=secrets.token_hex(26) if bots else None
        self.sequence=0
        self.publish=False
        self.bot=False
        self.source=False

    def run(self,name,version,*args):
        if name!=self.ctrl or not self.secret:return super().run(name,version,*args)
        docker("run","-d","--pull","never","--name",name,"--network",self.key,
               "--label",f"hopaxis.management.lab={self.key}","--cap-drop","ALL","--security-opt=no-new-privileges",
               "-e","GOMAXPROCS=2","-e","HOPAXIS_TELEGRAM_USER_WEBHOOK_SECRET_FILE=/tmp/inbound",
               "--mount",f"type=bind,src={self.directory}/next,dst=/hopaxis,readonly",
               "--mount",f"type=bind,src={self.directory}/agent,dst=/probe,readonly",self.image,
               "sh","-ec",'while ! test -s /tmp/inbound; do sleep .1; done; exec "$@"',"run",*args)
        self.stack.callback(docker,"rm","-f",name,check=False)
        docker("exec","-i",name,"sh","-ec","umask 077; cat > /tmp/key; mv /tmp/key /tmp/inbound",data=self.secret.encode())

    def provision(self):
        self.register({"edge":"next","east":"next","west":"next"})
        self.echo()
        self.catalog.update(templates=[dict(id="private-template",name="Shared entry",driver="native",allow=["127.0.0.1"],meter=True,
                                            protocol="tcp",paths=[dict(entry="edge")])],
                           destinations=[dict(id="private-target",name="Authorized echo",target="127.0.0.1:23000")])
        self.apply(self.catalog)
        self.customers=[]
        for i in range(2):
            account,login,_,service=user(self,"tenant-"+str(i),22000+i)
            self.customers.append((Session(self,"customer",login),service,account))
        self.admins=[Session(self,"admin"),Session(self,"admin")]
        self.observer=Session(self,"admin")
        self.visitors=[Session(self),Session(self)]
        self.hook=Session(self)
        self.slug="published-lab-"+secrets.token_hex(3)
        self.bound=False
        if self.secret:self.bots(False,force=True)
        self.nodesByName={"controller":self.ctrl,**self.nodes}
        for port in [22000,22001]:check(self,port)
        wait(lambda:all(v["stream"] and v["online"] for v in self.overview()),why="all streams")

    def overview(self):
        return self.observer.call("management-traffic")["nodes"]

    def live(self,names):
        return self.admins[0].call("management-traffic/live",{"nodes":names})

    def sourceStats(self,enabled):
        if enabled==self.source:return
        if enabled:
            self.admins[0].call("sources",dict(action="enable",confirm=True,regions=[],hours=1))
        else:self.admins[0].call("sources",dict(action="stop"))
        self.source=enabled

    def public(self,enabled):
        if self.publish==enabled:return
        api=self.admins[0].call
        old=api("public-metrics")
        fields=["cpu","memory","receive","send","traffic"]
        cmd=dict(enabled=enabled,confirm=True,path=self.slug,version=old["version"],revision=api("state")["revision"],
                 members=[dict(node=n,alias=alias,hours=1,fields=fields) for n,alias in [("edge","North"),("east","South")]])
        api("public-metrics",cmd)
        self.publish=enabled
        if enabled:self.read_public()
        else:denied(lambda:self.visitors[0].call("public/monitor/"+self.slug),404)

    def read_public(self):
        for visitor in self.visitors:
            payload=visitor.call("public/monitor/"+self.slug)
            assert sorted(x["alias"] for x in payload["hosts"])==["North","South"]
            content=json.dumps(payload)
            assert all(bad not in content for bad in ["127.0.0.1","edge","west","east","node_id"])

    def update(self,text):
        self.sequence+=1
        cmd=text.split()[0]
        data=dict(update_id=self.sequence,message=dict(message_id=self.sequence,date=int(time.time()),
                 chat=dict(id=5000000001,type="private"),text=text,entities=[dict(type="bot_command",offset=0,length=len(cmd))],
                 **{"from":dict(id=5000000001,is_bot=False,first_name="Synthetic")}))
        reply=self.hook.call("bots/telegram",data,self.secret)
        assert reply.get("chat_id")==5000000001 and reply.get("protect_content") and reply.get("method")=="sendMessage"
        assert reply.get("text") and "127.0.0.1" not in reply["text"]
        return reply["text"]

    def bots(self,enabled,force=False):
        if self.bot==enabled and not force:return
        assert self.secret
        api=self.admins[0].call
        settings=api("bots/control")
        assert settings["bots"] and settings["telegram"]["inbound"] and not settings["telegram"]["outbound"]
        policy=dict(version=settings["policy"]["version"],telegram=dict(personal=enabled,paused=not enabled))
        api("bots/control",dict(policy=policy,confirm=True,password=self.admin))
        self.bot=enabled
        if enabled and not self.bound:
            session,_,account=self.customers[0]
            code=session.call("portal/telegram",dict(action="issue",account=account))["code"]
            answer=self.update("/bind "+code)
            assert "绑定" in answer and "失败" not in answer
            self.bound=True

    def feature(self,phase):
        self.sourceStats(phase in ("B09","combined"))
        self.public(phase in ("B10","combined"))
        if self.secret:self.bots(phase in ("D01","combined"))

    def sample(self,phase,ordinal):
        active={}
        if phase=="admin-one":active["admin"]=self.live(["edge"])
        elif phase=="admin-partial":active["admin"]=self.live(["edge","east"])
        elif phase=="admin-two":
            for i,session in enumerate(self.admins):
                active["admin"+str(i)]=session.call("management-traffic/live",{"nodes":["edge"]})
        elif phase=="customers":
            for i,(session,service,_) in enumerate(self.customers):
                reply=session.call("portal/service-live",dict(services=[service]))
                assert set(reply)=={"services","lease_seconds"}
                value,=reply["services"]
                assert value.pop("service")==service and set(value)<={"state","rx","tx","at","incomplete"}
                active["customer"+str(i)]=value
        if self.source and ordinal%2==0:
            data=self.admins[0].call("sources/geography",{})
            active["sources"]={k:data[k] for k in ("matched","total","shared","rx","tx","limited","gap")}
        if self.publish and ordinal%2==0:self.read_public()
        if self.bot and ordinal%6==0:
            text=self.update("/hx usage")
            assert "我的自助规则展示用量" in text
            active["bot_reply_bytes"]=len(text.encode())
        return active

    def unlock(self,last):
        if last is None:return None
        t0=time.monotonic()
        while time.monotonic()-t0<32:
            state=self.overview()
            if not any(v["live"] for v in state):break
            time.sleep(.35)
        else:raise TimeoutError("live subscription did not expire")
        expiry=time.monotonic()-last
        wait(lambda:all((v.get("traffic") or {}).get("interval",0)>=5 for v in self.overview()),
             timeout=30,interval=.6,why="lower heartbeat frequency")
        return dict(lease_seconds=round(expiry,3),low_frequency_seconds=round(time.monotonic()-last,3))


VIEWS=("unattended","admin-one","admin-partial","admin-two","customers","cooldown")
ACTIVITY=("business-off","B09","B10","D01","combined","business-restored")


def gap(values):
    unique=sorted(set(float(x) for x in values if x is not None))
    delays=[b-a for a,b in zip(unique,unique[1:])]
    return dict(samples=len(unique),p50=percentile(delays,.5),p95=percentile(delays,.95),maximum=percentile(delays,1))


def timestamp(value):
    if not value:return None
    if isinstance(value,str):return dt.datetime.fromisoformat(value.replace("Z","+00:00")).timestamp()
    return value/1000 if value>10**11 else value


def overview(values):
    out={}
    for v in values:
        t=v.get("traffic") or {}
        c=t.get("month") or {}
        out[v["id"]]=dict(online=v["online"],live=v["live"],stream=v["stream"],stale=v["stale"],
                           rates=timestamp((v.get("rates") or {}).get("at")),last_seen=timestamp(v.get("last_seen")),
                           status=timestamp(t.get("at")),period=t.get("interval"),idle=t.get("idle",False),
                           requests=c.get("requests"),batches=c.get("batches"),retries=c.get("retries"))
    return out


def clean_sample(values):
    for key,info in values.items():
        if key.startswith("admin"):
            values[key]={n["id"]:dict(resources=timestamp((n.get("resources") or {}).get("sampled_at")),
                                      network=timestamp(n.get("network_at"))) for n in info["nodes"]}
        if key.startswith("customer"):info["at"]=timestamp(info.get("at"))
    return values


def measure(lab,out,phase,seconds,loaded,sample_ms=2500):
    directory=out/phase
    directory.mkdir()
    expected=set()
    if phase in ("admin-one","admin-two","customers"):expected={"edge"}
    if phase=="admin-partial":expected={"edge","east"}
    lab.feature(phase)
    # Include the initial subscription and successful lease response.
    timeline=[]
    last=None
    with ExitStack() as probes:
        files={role:directory/(role+".jsonl") for role in lab.nodesByName}
        running=[watch(probes,node,files[role],seconds) for role,node in lab.nodesByName.items()]
        start=time.monotonic()
        next_sample=0.
        while any(p.poll() is None for p in running):
            elapsed=time.monotonic()-start
            if elapsed>seconds+35 or any(p.poll() not in (None,0) for p in running):
                raise RuntimeError("probe stopped")
            if elapsed>=next_sample and elapsed<seconds:
                if expected:last=time.monotonic()
                active=clean_sample(lab.sample(phase,len(timeline)))
                status=overview(lab.overview())
                if {k for k,v in status.items() if v["live"]}!=expected:
                    raise AssertionError(("incorrectly targeted subscription",phase,expected))
                if not all(v["online"] and v["stream"] for v in status.values()):raise AssertionError("disconnected")
                timeline.append(dict(elapsed=round(elapsed,3),nodes=status,viewer=active))
                next_sample+=sample_ms/1000
            time.sleep(.08)
        assert all(p.returncode==0 for p in running)
    write(directory/"timeline.json",timeline)
    summary={"phase":phase,"seconds":seconds,"samples":len(timeline),"instances":{},"live":sorted(expected)}
    for role,file in files.items():
        rows=read(file)
        stats=process(rows)
        for k in ["lo_rx","lo_tx"]:stats[k]=rows[-1][k]-rows[0][k]
        stats["total_rx"]=stats["rx"]+stats["lo_rx"]
        stats["total_tx"]=stats["tx"]+stats["lo_tx"]
        stats["management_Bps"]=round((stats["rx"]+stats["tx"])/stats["seconds"],3)
        stats["daily_MB"]=[round(x/stats["seconds"]*.0864,4) for x in [stats["rx"],stats["tx"],stats["rx"]+stats["tx"]]]
        stats["monthly_GB"]=[round(stats["management_Bps"]*.002592*k,4) for k in [1,100,1000]]
        if role!="controller":
            samples=[r["nodes"][role] for r in timeline]
            # Samples received before the observation window are cached
            # values. Their age is not a newly sampled interval.
            first=rows[0]["unix_ms"]/1000
            last_seen=rows[-1]["unix_ms"]/1000
            inside=lambda v:v is not None and first<=v<=last_seen
            for k in ["last_seen","rates","status"]:
                stats[k]=gap(row[k] for row in samples if inside(row[k]))
            coverage=[v for v in samples if inside(v["status"])]
            stats["counter_seconds"]=coverage[-1]["status"]-coverage[0]["status"] if coverage else 0
            for k in ["requests","retries","batches"]:
                vals=[row[k] for row in coverage if row[k] is not None]
                stats[k]=vals[-1]-vals[0] if stats["counter_seconds"]>0 and vals and vals[-1]>=vals[0] else None
            stats["periods"]=sorted({r["period"] for r in samples if r["period"]})
            resources=[]
            for frame in timeline:
                for viewer,data in frame["viewer"].items():
                    if viewer.startswith("admin") and role in data:resources.append(data[role]["resources"])
                    if viewer.startswith("customer") and role=="edge":resources.append(data["at"])
            stats["viewer_samples"]=gap(v for v in resources if inside(v))
        if "echo" in rows[-1]:
            echo={k:v-rows[0]["echo"][k] for k,v in rows[-1]["echo"].items()}
            if echo["failed"] or abs(echo["roundtrips"]-2*seconds)>8:raise RuntimeError(("echo mismatch",echo))
            stats["echo"]=echo
        summary["instances"][role]=stats
    if phase=="customers":
        for i in range(2):
            samples=[v["viewer"]["customer"+str(i)] for v in timeline]
            assert any(s.get("state")=="live" for s in samples)
            if loaded:
                data=[item for item in samples if item["state"]=="live"]
                assert len(data)>=2 and data[-1]["rx"]>data[0]["rx"]>=512
                for item in data:
                    assert abs(item["rx"]-item["tx"])<=512
            else:
                assert samples[-1]["rx"]==samples[-1]["tx"]==512
    if lab.source:
        samples=[r["viewer"]["sources"] for r in timeline if "sources" in r["viewer"]]
        if loaded:
            assert samples[-1]["total"]>0 and samples[-1]["rx"]>0 and samples[-1]["shared"]==1
        else:
            assert samples[-1]["total"]==samples[-1]["rx"]==samples[-1]["tx"]==0
        summary["source_bytes"]={k:samples[-1][k] for k in ["rx","tx"]}
    summary["bot_reads"]=sum("bot_reply_bytes" in r["viewer"] for r in timeline)
    summary["published"]=lab.publish
    summary["sources"]=lab.source
    summary["bot_active"]=lab.bot
    summary["stopped"]=lab.unlock(last)
    print(phase,{k:v["management_Bps"] for k,v in summary["instances"].items()},summary["stopped"],flush=True)
    write(directory/"summary.json",summary)
    return summary


def start_clients(lab):
    docker("exec","-d",lab.nodes["edge"],"/probe","churn","2")
    wait(lambda:json.loads(docker("exec",lab.nodes["edge"],"/probe","sample")).get("echo",{}).get("roundtrips",0)>=4,
         timeout=15,why="two real ongoing echo clients")


def settle(lab,loaded):
    expected=[512,512]
    if loaded:
        data=json.loads(docker("exec",lab.nodes["edge"],"sh","-ec",
                               "touch /tmp/churn.stop; timeout 8 sh -c 'until test -s /tmp/churn.final; do sleep .1; done'; cat /tmp/churn.final"))
        assert data["failed"]==0 and len(data["bytes"])==2
        expected=[value+512 for value in data["bytes"]]
    def test():
        rows=lab.admins[0].call("state")["usage"]
        for (_,service,_),amount in zip(lab.customers,expected,strict=True):
            values=[r for r in rows if r["service_id"]==service and r["role"]=="entry"]
            if any(r["incomplete"] for r in values if "incomplete" in r):raise AssertionError("incomplete usage")
            if sum(r["rx"] for r in values)!=amount or sum(r["tx"] for r in values)!=amount:return False
        return True
    wait(test,timeout=65,interval=.8,why="authoritative per-service accounting")
    print("confirmed application bytes per service and direction",expected,flush=True)
    return expected


def main(args):
    selected=args.phases or [p for p in (*VIEWS,*ACTIVITY) if args.bots or p!="D01"]
    if not args.bots and "D01" in selected:raise ValueError("D01 requires --bots")
    if selected!=[v for v in (*VIEWS,*ACTIVITY) if v in selected]:raise ValueError("scope and workload phases must remain ordered")
    if args.sample_ms!=2500 and any(p not in VIEWS for p in selected):raise ValueError("denser live observation is restricted to subscription phases")
    assert args.seconds>=12
    out=args.out
    out.mkdir(parents=True,exist_ok=False)
    with Lab(args.bin,args.bots) as lab:
        lab.provision()
        override=5 if args.idle_five_control else args.idle_s
        if override:
            if args.workload!="idle" or selected!=["B09"]:raise ValueError("custom timing control is B09-idle only")
            settings=lab.observer.call("management-traffic")
            custom={**settings["presets"]["adaptive"],"mode":"custom","idle":override}
            lab.admins[0].call("management-traffic",dict(action="override",revision=settings["config"]["revision"],
                                                        nodes=["edge"],policy=custom))
            assert lab.traffic()["policy"]["idle"]==override
        record=dict(image=lab.image,sha256=hashlib.sha256((lab.directory/"next").read_bytes()).hexdigest(),
                    warmup=args.warmup,seconds=args.seconds,bots=args.bots,workload=args.workload,idle_override=override,
                    sample_ms=args.sample_ms,phases=selected,results=[])
        write(out/"run.json",record)
        loaded=args.workload=="active"
        if loaded:start_clients(lab)
        time.sleep(args.warmup)
        for phase in selected:
            if not loaded and args.workload=="mixed" and phase in ACTIVITY:
                start_clients(lab)
                loaded=True
            record["results"].append(measure(lab,out,phase,args.seconds,loaded,args.sample_ms))
            write(out/"run.json",record)
        lab.feature("business-restored")
        record["confirmed_bytes_each_direction"]=settle(lab,loaded)
        record["complete"]=True
        write(out/"run.json",record)


if __name__=="__main__":
    os.umask(0o077)
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--bin",type=Path,default=DEFAULT)
    p.add_argument("--out",required=True,type=Path)
    p.add_argument("--seconds",type=int,default=180)
    p.add_argument("--warmup",type=int,default=72)
    p.add_argument("--sample-ms",type=int,choices=[500,2500],default=2500,
                   help="Observer interval. Use 500 only to check for skipped live timestamps.")
    p.add_argument("--bots",action="store_true")
    controls=p.add_mutually_exclusive_group()
    controls.add_argument("--idle-five-control",action="store_true",help="Equivalent to --idle-s 5")
    controls.add_argument("--idle-s",type=int,choices=[5,6],help="Set only edge to a custom idle heartbeat for the B09 control run")
    p.add_argument("--workload",choices=["active","idle","mixed"],default="mixed")
    p.add_argument("--phases",nargs="+",choices=(*VIEWS,*ACTIVITY))
    main(p.parse_args())
