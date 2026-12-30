#!/usr/bin/env python3
"""Verify final dialing through real, isolated Linux Nodes and shared GOST exits.

Only local verified driver archives are accepted. All Docker sockets have
fixed loopback or isolated fixture destinations. No normal Internet routes.
"""
import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import secrets
import tarfile
import tempfile
import test_selfservice_next as lab


def enroll(ctl, admin, name, drivers):
    cred = admin("nodes/" + name + "/enroll", {})
    file = "/tmp/" + name + ".token"
    lab.docker("exec","-i",ctl,"sh","-c","umask 077;cat > "+file,stdin=cred["token"].encode())
    command=["/fixture/hopaxis","node","--data","/tmp/"+name,"--id",name,"--controller","https://127.0.0.1:9810",
             "--token-file",file,"--fingerprint",cred["fingerprint"]]
    if drivers:
        command.extend(["--realm","/fixture/realm","--gost","/fixture/gost"])
    lab.docker("exec","-d",ctl,*command)


def exercise(args, report):
    with lab.isolated(args) as (ctl,block,admin,client,_,_):
        entry={"id":"entry","address":"127.0.0.1","bind":"127.0.0.1","pool":"20001-20099"}
        exit_node={"id":"exit","address":"127.0.0.1","bind":"127.0.0.1","pool":"20101-20199"}
        side={"id":"via","address":"127.0.0.1","bind":"127.0.0.1","pool":"20201-20299"}
        def template(id,driver,hops=None):
            return {"id":id,"name":"Private "+id,"driver":driver,"protocol":"both","allow":["127.0.0.1"],
                    "meter":True,"paths":[{"entry":"entry","hops":hops or []}]}
        templates=[template("native","native"),template("relay","gost",["via","exit"])]
        if args.drivers:
            templates.extend([template("realm","realm"),template("gost","gost")])
        templates.append(dict(template("back","gost"),policy=dict(strategy="reverse",exits=["exit"])))
        catalog={"nodes":[entry,exit_node,side],"templates":templates}
        plan=admin("plans",{"revision":admin("state")["revision"],"catalog":catalog})
        assert admin("plans/"+plan["id"]+"/apply",{})["job"]["status"]=="succeeded"
        for n in catalog["nodes"]:
            enroll(ctl,admin,n["id"],args.drivers)
        lab.wait(lambda:all(n["online"] for n in admin("state")["nodes"]),"all mTLS Nodes online")
        first={"email":"egress@selfservice.test","password":secrets.token_urlsafe(20)}
        account=admin("commerce/accounts",first)["id"]
        call=client()
        call("portal/login",first)
        path="portal/selfservice"
        def state():
            return call(path)
        def ready():
            s=state()
            assert s["status"]!="failed"
            return s if s["status"]=="succeeded" else None
        def grant(ip_only):
            s=state()
            opts=templates if ip_only else templates[:2]
            g={"destination_mode":"custom","auto":True,"manual":True,"first":20001,"last":20099,
               "protocols":["both"],"limit":10,"target_ports":"443,8443,8446","address_mode":"allow",
               "templates":[{"id":tpl["id"],"label":tpl["id"]} for tpl in opts],
               "addresses":[block+"3",block+"4"]}
            if args.ipv6:g["addresses"].extend([args.block6+"3",args.block6+"4"])
            if not ip_only:
                g["domains"]=["customer.test"]
                g["max_targets"]=4
            response=admin("selfservice",dict(account=account,version=s["version"],revision=s["revision"],action="grant",grant=g))
            if response["status"]=="pending":lab.wait(ready,"grant reauthorization",65)
            return g
        def action(op,**values):
            s=state()
            if "template" in values:
                values["template"]=next(t["id"] for t in s["grant"]["templates"] if t["label"]==values["template"])
            c=dict(account=account,version=s["version"],revision=s["revision"],action=op,key=secrets.token_hex(14),**values)
            response=call(path,c)
            lab.wait(ready,"assignment acceptance",65)
            return response.get("id")
        def create(template,port,host,remote=8443):
            return action("create",template=template,name="Test "+str(port),port=port,protocol="both",
                          destination_mode="custom",target_host=host,target_port=remote)
        def echoes(port,label,kind):
            for proto in ("tcp","udp"):
                report["events"].append(dict(lab.echo(ctl,port,proto,label),route=kind))
        original_grant=grant(False)
        create("native",20001,"a.customer.test")
        echoes(20001,"A:8443","verified DNS")
        print("PASS direct authorized hostname TCP and UDP",flush=True)
        if args.ipv6:
            create("native",20002,args.block6+"4",443)
            echoes(20002,"B:443","IPv6")
            print("PASS real IPv6 TCP and UDP",flush=True)
        a=create("relay",20003,"a.customer.test")
        b=create("relay",20004,block+"4",443)
        echoes(20003,"A:8443","GOST via two private hops")
        echoes(20004,"B:443","GOST same exit")
        def exit_targets():
            rows=admin("state")["plan"]["listeners"]
            final=[v for v in rows if v["node_id"]=="exit" and v.get("tunnel")]
            return {v["id"]:sorted(v["tunnel"]["targets"]) for v in final}
        initial=exit_targets()
        shared,=initial
        assert initial[shared]==sorted(["a.customer.test:8443",block+"4:443"])
        # An identical grant, target and template on a different account must
        # have separate egress credentials even when both rules are manual.
        second={"email":"second@egress.test","password":secrets.token_urlsafe(20)}
        peer_id=admin("commerce/accounts",second)["id"]
        peer=client()
        peer("portal/login",second)
        def peer_action(operation,**attrs):
            s=peer(path)
            if "template" in attrs:
                attrs["template"]=next(t["id"] for t in s["grant"]["templates"] if t["label"]=="relay")
            body=dict(account=peer_id,revision=s["revision"],version=s["version"],action=operation,**attrs)
            if operation=="grant":
                admin("selfservice",body)
                return
            result=peer(path,dict(body,key=secrets.token_hex(12)))
            lab.wait(lambda:peer(path)["status"]=="succeeded","second owner Node confirmation",65)
            return result.get("id")
        peer_action("grant",grant=original_grant)
        same=peer_action("create",template="relay",name="Second owner",port=20006,protocol="both",
                         destination_mode="custom",target_host=block+"4",target_port=443)
        final=exit_targets()
        independent,=set(final)-set(initial)
        assert final[shared]==initial[shared] and final[independent]==[block+"4:443"]
        assert same not in json.dumps(state()) and a not in json.dumps(peer(path))
        echoes(20006,"B:443","second owner, independent permission")
        action("update",id=a,template="relay",name="target change",port=20003,protocol="both",
               destination_mode="custom",target_host=block+"3",target_port=443)
        assert exit_targets()=={shared:sorted([block+"3:443",block+"4:443"]),independent:[block+"4:443"]}
        echoes(20003,"A:443","GOST changed")
        echoes(20004,"B:443","GOST same owner's second rule unaffected")
        action("delete",id=b)
        assert exit_targets()=={shared:[block+"3:443"],independent:[block+"4:443"]}
        echoes(20003,"A:443","remaining exit authorization")
        echoes(20006,"B:443","second owner still authorized after deletion")
        # The target pool is a business decision at the final protected exit.
        # The two private transit hops remain mandatory for both candidates.
        pool=dict(version=1,strategy="failover",items=[dict(host=block+"3",port=8446),dict(host=block+"4",port=443)])
        action("update",id=a,template="relay",name="pool",port=20003,protocol="both",destination_mode="multi",targets=pool)
        assert exit_targets()=={shared:sorted([block+"3:8446",block+"4:443"]),independent:[block+"4:443"]}
        report["events"].append(dict(lab.echo(ctl,20003,"tcp","B:443"),route="primary down, protected exit failover"))
        # A new flow must reach the recovered primary. No rule, relay or
        # selector is updated when this private echo process starts.
        assert "[443,8443,8444,8445]" in lab.ECHO
        recovered=lab.ECHO.replace("[443,8443,8444,8445]","[8446]")
        lab.docker("exec","-d",args.echo_a,"node","-e",recovered,"A","v4")
        def primary():
            try:
                return lab.echo(ctl,20003,"tcp","A:8446")
            except AssertionError as err:
                if "B:443" not in str(err):
                    raise
        fresh=lab.wait(primary,"primary recovery",20)
        report["events"].append(dict(fresh,route="primary recovered, same path"))
        report["events"].append(dict(lab.echo(ctl,20003,"udp","A:8446"),route="primary recovered, UDP"))
        print("PASS fixed GOST relay, primary unavailable and recovered without rule changes",flush=True)
        action("update",id=a,template="relay",name="single",port=20003,protocol="both",
               destination_mode="custom",target_host=block+"3",target_port=443)
        assert exit_targets()=={shared:[block+"3:443"],independent:[block+"4:443"]}
        peer_action("delete",id=same)
        assert exit_targets()=={shared:[block+"3:443"]}
        report["retired_targets_removed"]=True
        report["second_owner_separate"]=True
        print("PASS private GOST relay chain and egress grant removal",flush=True)
        denied=create("native",20005,"mixed.customer.test")
        try:
            res=lab.docker("exec",ctl,"node","-e",lab.TRAFFIC,"20005","tcp",secrets.token_hex(16))
            assert not res
        except AssertionError as err:
            if "Docker exec returned" not in str(err):raise
        echoes(20001,"A:8443","unrelated valid hostname")
        action("delete",id=denied)
        report["mixed_answers_refused"]=True
        reverse=dict(original_grant, max_targets=1,
                     templates=[*original_grant["templates"],dict(id="back",label="back")])
        for right,code in ((dict(reverse,max_targets=2),422),(reverse,200)):
            current=state()
            result=admin("selfservice",dict(action="grant",grant=right,account=account,
                         version=current["version"],revision=current["revision"]),want=code)
            if result.get("status")=="pending":lab.wait(ready,"reverse path approval",55)
        back=create("back",20007,"a.customer.test",443)
        def through_reverse():
            try:
                return lab.echo(ctl,20007,"tcp","A:443")
            except AssertionError:
                return None
        report["events"].append(dict(lab.wait(through_reverse,"GOST outbound connector",22),route="reverse TCP"))
        report["events"].append(dict(lab.echo(ctl,20007,"udp","A:443"),route="reverse UDP"))
        action("delete",id=back)
        print("PASS GOST reverse connector, single approved hostname, no target pool", flush=True)
        if args.drivers:
            for row in list(state()["rules"]):
                if row.get("target_host","").endswith(".customer.test"):
                    action("delete",id=row["id"])
            grant(True)
            for driver,port in [("realm",20008),("gost",20009)]:
                create(driver,port,block+"3")
                echoes(port,"A:8443",driver+" literal")
                print("PASS external "+driver+" fixed IP TCP and UDP",flush=True)
        report["passed"]=True


if __name__=="__main__":
    os.umask(0o077)
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--binary",required=True,type=Path)
    p.add_argument("--work",type=Path,default=lab.ROOT/"bin/next-release/self")
    p.add_argument("--drivers",type=Path)
    p.add_argument("--drivers-sha256")
    p.add_argument("--ipv6",action="store_true")
    args=p.parse_args()
    args.work=args.work.resolve()
    args.work.mkdir(exist_ok=True,parents=True)
    args.binary=args.binary.resolve()
    args.internal_names=True
    report={"passed":False,"events":[],"ipv6":args.ipv6,"binary":hashlib.sha256(args.binary.read_bytes()).hexdigest()}
    try:
        with tempfile.TemporaryDirectory(dir=args.work) as d:
            if args.drivers:
                args.driver_files=Path(d)
                raw=args.drivers.read_bytes()
                if hashlib.sha256(raw).hexdigest()!=args.drivers_sha256:
                    raise ValueError("unverified driver archive")
                with tarfile.open(fileobj=io.BytesIO(raw),mode="r:gz") as src:
                    for name in ("realm","gost"):
                        if not src.getmember(name).isfile():raise ValueError("nonregular driver file")
                        (Path(d)/name).write_bytes(src.extractfile(name).read())
                report["driver_archive_sha256"]=args.drivers_sha256
            exercise(args,report)
    finally:
        (args.work/"selfservice-egress.json").write_text(json.dumps(report,indent=2)+"\n")
