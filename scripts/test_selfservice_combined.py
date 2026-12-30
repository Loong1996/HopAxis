#!/usr/bin/env python3
"""U10 × A05 × A06 using real Linux Nodes, clients, mTLS and isolated echoes.

Two distinct Node identities in one throw-away namespace bind different
loopback IPs. The client uses only loopback IPs and a fixed payload size.
The private controller and echo containers have no default network route.
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import time

import test_selfservice_next as lab
from test_selfservice_next import docker, wait
from test_selfservice_egress import enroll
from test_selfservice_upgrade import BASE, NEW, completed, snapshot, start_controller, stop, uid, users


# One byte returned for every application byte accepted. The target and
# selected destination port are identified by the byte value in every reply.
SERVER = r"""
const tcp=require('node:net'),udp=require('node:dgram')
for(const port of [8448,8449]){
 const mark=port===8448?process.argv[1]:process.argv[1].toLowerCase()
 const respond=b=>Buffer.alloc(b.length,mark)
 tcp.createServer(s=>{
   s.setTimeout(180000,()=>s.destroy())
   s.on('error',()=>{})
   s.on('data',b=>s.write(respond(b)))
 }).listen(port,'0.0.0.0')
 const socket=udp.createSocket('udp4')
 socket.on('message',(b,r)=>socket.send(respond(b),r.port,r.address))
 socket.bind(port,'0.0.0.0')
}
"""

CLIENT = r"""
const fs=require('node:fs')
const [entry,port,source,amount,proto,handle]=process.argv.slice(1)
if(!['2','3'].includes(entry)||!/^200[0-9]{2}$/.test(port)||!/^1[0-9]$/.test(source)
   ||!(+amount>0&&+amount<=262144)||!['tcp','udp'].includes(proto)||handle&&!/^stream[0-9]+$/.test(handle))process.exit(4)
const host='127.0.0.'+entry, origin='127.0.0.'+source, n=+amount
let s,got=0,letter='',done=false
function exit(status){
  if(done)return
  done=true
  const v=JSON.stringify({state:status,received:got,letter})
  if(!handle){console.log(v);process.exit(0)}
  const f='/tmp/'+handle
  fs.writeFileSync(f+'.new',v);fs.renameSync(f+'.new',f)
  if(status!=='ok')process.exit(0)
  setInterval(()=>{if(fs.existsSync(f+'.close')){s.destroy();process.exit(0)}},40)
  setTimeout(()=>process.exit(7),160000)
}
function closed(){exit(got?'partial':'closed')}
function data(b){
 if(!b.length)return
 if(!letter)letter=b.subarray(0,1).toString()
 if(!['A','B','a','b'].includes(letter)||!b.equals(Buffer.alloc(b.length,letter)))exit('wrong target')
 got+=b.length
 if(got===n)exit('ok')
 if(got>n)exit('excess')
}
const deadline=setTimeout(()=>exit(got?'partial':'timeout'),proto==='udp'?1700:4200)
if(proto==='tcp'){
 s=require('node:net').createConnection({host,port:+port,localAddress:origin},()=>s.write(Buffer.alloc(n,48)))
 s.on('error',closed);s.on('end',closed);s.on('data',data)
}else{
 s=require('node:dgram').createSocket('udp4')
 s.on('error',closed);s.on('message',data)
 s.bind(0,origin,()=>s.send(Buffer.alloc(n,48),+port,host))
}
"""

NODES = {2:"entry-a", 3:"entry-b"}
RULE = 393216
GRANT = 1310720
ACCOUNT = 1769472
CHUNK = 4096


def run(args):
    proof = {"passed":False, "binary":hashlib.sha256(args.binary.read_bytes()).hexdigest(),
             "environment":"Linux ARM64, internal network, two mTLS Nodes, test wallet",
             "transfers":[], "states":[], "sessions":[], "started":datetime.now(timezone.utc).isoformat()}
    args.restartable = True
    out = args.work/("combined-"+(args.browser or "api"))
    out.mkdir(parents=True,exist_ok=True)
    def record():
        (out/"results.json").write_text(json.dumps(proof,indent=2)+"\n")
    record()
    with lab.isolated(args) as (ctl, block, admin, client, port, password):
        origin=f"https://127.0.0.1:{port}"
        docker("exec","-d",args.echo_a,"node","-e",SERVER,"A")
        docker("exec","-d",args.echo_b,"node","-e",SERVER,"B")
        nodes=[dict(id=name,name=name,address=f"127.0.0.{i}",bind=f"127.0.0.{i}",pool="20001-20099")
               for i,name in NODES.items()]
        template=dict(id="paired",name="两台前置",driver="native",meter=True,allow=["127.0.0.0/8"],
                      protocol="both",paths=[dict(entry=name) for name in NODES.values()])
        initial=admin("state")
        pin=initial["fingerprint"]
        review=admin("plans",dict(revision=initial["revision"],catalog=dict(nodes=nodes,templates=[template])))
        assert admin("plans/"+review["id"]+"/apply",{})["job"]["status"]=="succeeded"
        for name in NODES.values():
            enroll(ctl,admin,name,False)
        wait(lambda: all(n["online"] for n in admin("state")["nodes"]), "initial mTLS")
        config=admin("management-traffic")["config"]
        admin("management-traffic",dict(action="override",revision=config["revision"],
                                        nodes=list(NODES.values()),policy=dict(mode="realtime")))
        (alice,own,first_auth),(bob,other,other_auth)=users(admin,client)
        identities={"alice":(alice,first_auth),"bob":(bob,other_auth)}

        def account_limit(value,version):
            return admin("account-limits",dict(account=alice,version=version,enabled=True,max_connections=5,max_ips=3,
                                               quota_bytes=value,direction="total",multiplier_milli=1500,cycle="monthly",
                                               reset_day=1))
        limits=account_limit(ACCOUNT,0)
        admin("commerce/action",dict(action="adjust",account=alice,text="测试余额",key=uid(),amount=1000))
        def grant(first,last,limit):
            return dict(limit=limit,destination_mode="custom",first=first,last=last,manual=True,auto=True,
                        templates=[dict(id="paired",label="双前置")],protocols=["both"],address_mode="allow",
                        addresses=[block+"3",block+"4"],target_ports="8448-8449")
        for who in (own,other):
            admin("selfservice",snapshot(who,"grant",grant=grant(20040,20089,1)))
        plan=dict(name="Ten combined rules",public=True,stock=1,price=150,days=31,
                  limits=dict(quota_bytes=GRANT,direction="total",multiplier_milli=1250,reset="never"),
                  selfservice=dict(grant=grant(20001,20030,10),reserve=10))
        offer=admin("commerce/action",dict(action="offer",plan=plan,revision=admin("state")["revision"]))["id"]
        buy=dict(account=alice,action="purchase",id=offer,subscription_version="0",key=uid())
        order=own("portal/action",buy)
        assert order["state"]=="completed" and own("portal/action",buy)["id"]==order["id"]
        assert not admin("state")["catalog"].get("services")

        def source(api,kind):
            return next(s for s in api(BASE)["sources"] if s["kind"]==kind and s["valid"])
        entitlement=source(own,"subscription")
        assert (entitlement["reserved_first"],entitlement["reserved_last"])==(20001,20010)
        controller_path="selfservice"
        def item(src,port,host,remote):
            return dict(name="Service "+str(port),port=port,protocol="both",template=src["templates"][0]["id"],
                        source=src["id"],destination_mode="custom",target_host=host,target_port=remote)
        def change(api,command,managed=False):
            post=lambda:admin(controller_path,command) if managed else api(BASE,command)
            row=post()
            assert row["status"] in ("succeeded","pending")
            assert post()["id"]==row["id"]
            wait(lambda:completed(api),"confirmed "+command["action"],60)
            return row["id"]
        managed=item(entitlement,20001,block+"3",8448)
        managed["template"]="paired"
        managed["managed"]=dict(up=0,down=0,limits=dict(quota_bytes=RULE,direction="download",multiplier_milli=1500,reset="never"))
        first_id=change(own,snapshot(own,"create",key=uid(),**managed),True)
        lines=[dict(line=i,rule=dict(action="create",**item(entitlement,20000+i,block+"3",8448))) for i in range(2,11)]
        batch=snapshot(own,"batch",key=uid(),batch=dict(version=1,rows=lines))
        approval=own(BASE,dict(batch,preview=True))
        assert approval["accepted"]==9,[v.get("message","") for v in approval["rows"]]
        batch["batch"]["ticket"]=approval["ticket"]
        assert own(BASE,batch)["accepted"]==9
        wait(lambda:completed(own),"nine ordinary rules",70)
        extra=change(own,snapshot(own,"create",key=uid(),**item(source(own,"manual"),20070,block+"3",8448)))
        outside=change(other,snapshot(other,"create",key=uid(),**item(source(other,"manual"),20080,block+"4",8449)))
        initial_rules={r["port"]:r["id"] for r in own(BASE)["rules"]}
        assert len(initial_rules)==11 and source(own,"subscription")["used"]==10
        second_id=initial_rules[20002]
        proof["inventory"]={"orders":1,"charged_cents":150,"ports":[20001,20010],"paid_rules":10,
                            "alice_entries":22,"bob_entries":2}

        def account():
            row=next(v for v in admin("account-limits") if v["account"]==alice)
            if row.get("gap") or row.get("unsupported"):raise AssertionError("account measurement unavailable")
            return row
        def budgets():
            rows={q["scope"]:q for q in admin("shared-quotas?service="+first_id)}
            assert set(rows)=={"rule","grant"}
            for key,total in (("rule",RULE),("grant",GRANT)):
                q=rows[key]
                assert q["quota"]==total and q["consumed"]<=q["held"]<=total and q["remaining"]==total-q["consumed"]
                assert not q.get("gap"),"unexpected quota gap"
            return rows
        def confirmed():
            status=account()
            return status["entries"]==22 and status.get("confirmed")==2 and not status["pending"]
        def ready():
            q=budgets()
            return confirmed() and q["rule"]["held"]==RULE and q["grant"]["held"]==GRANT
        wait(ready,"three levels active",75)
        print("PASS one purchase, ten paid rules with both entrances, manual grant, independent account, confirmed policies")
        record()
        # Read only sanitized measurement fields. These are independent:
        # A05 is downloads ×1.5 on rule one, U10 is both ×1.25 across ten,
        # the account is both ×1.5 across paid and manual entries.
        def snapshot_usage(label,rule_rx,paid_rx,alice_rx,account_max=ACCOUNT,paused=False):
            expected={"rule":rule_rx*3//2,"grant":paid_rx*2*5//4,"account":alice_rx*2*3//2}
            previous={}
            def settled():
                nonlocal previous
                levels=budgets()
                info=account()
                account_view=own(BASE)
                paid=next(s for s in account_view["sources"] if s["kind"]=="subscription" and s["valid"])
                observed={"rule":levels["rule"]["consumed"],"grant":levels["grant"]["consumed"],
                          "account":info["used"],"rx":info["rx"],"tx":info["tx"],
                          "paid_rx":paid["raw_usage"]["rx"],"paid_tx":paid["raw_usage"]["tx"]}
                previous=observed
                if any(observed[k]>v for k,v in expected.items()):
                    raise AssertionError((label,"unexpected overcount",observed,expected))
                if not all(observed[k]==v for k,v in expected.items()):return None
                if info["paused"]!=paused or info["pending"] or info.get("confirmed")!=2:return None
                if (observed["rx"],observed["tx"],observed["paid_rx"],observed["paid_tx"])!=(alice_rx,alice_rx,paid_rx,paid_rx):return None
                assert info["remaining"]==account_max-info["used"]
                assert paid["quota"]["consumed"]==levels["grant"]["consumed"]
                for k,q in levels.items():
                    raw_used=sum(x["used"][0] for x in q["entries"])
                    raw_held=sum(x["held"][0] for x in q["entries"])
                    weight=1500 if k=="rule" else 1250
                    assert raw_used*weight//1000==q["consumed"]
                    assert raw_held*weight//1000==q["held"]<=q["quota"]
                    for entry in q["entries"]:
                        assert entry["used"][0]<=entry["held"][0] and entry["used"][1]==entry["held"][1]==0
                selected={}
                for rule in account_view["rules"]:
                    if rule["id"] not in (first_id,second_id,extra):continue
                    reasons=set(rule.get("reasons") or [])
                    wanted=set()
                    if paused:wanted.add("account_quota")
                    if rule["id"]==first_id and expected["rule"]==RULE:wanted.add("rule_quota")
                    if rule["id"]!=extra and expected["grant"]==GRANT:wanted.add("grant_quota")
                    if reasons!=wanted or bool(rule.get("endpoints"))!=bool(not wanted):
                        return None
                    if wanted:assert rule["phase"]=="restricted" and not rule.get("live_allowed")
                    selected[rule["port"]]=sorted(reasons)
                assert len(selected)==3
                same=admin("shared-quotas?service="+second_id)
                assert len(same)==1 and same[0]["scope"]=="grant" and same[0]["consumed"]==levels["grant"]["consumed"]
                assert not admin("shared-quotas?service="+extra)
                portal=own("portal/account-limits")
                assert "node" not in str(portal["sessions"]).lower() and portal["used"]==info["used"]
                return dict(label=label,observed=observed,paused=paused,account_remaining=info["remaining"],reasons=selected,
                            pools={key:{k:v[k] for k in ("consumed","held","remaining","quota","entries")} for key,v in levels.items()})
            try:
                value=wait(settled,label,65)
            except AssertionError:
                print("Observed",label,previous,"expected",expected,flush=True)
                raise
            proof["states"].append(value)
            print("PASS",label,expected,flush=True)
            record()

        def measure(entry,port,source,count,expected,proto="tcp",handle=None):
            command=["node","-e",CLIENT,str(entry),str(port),str(source),str(count),proto]
            if handle:
                docker("exec","-d",ctl,*command,handle)
                raw=wait(lambda:docker("exec",ctl,"sh","-c",f"test ! -f /tmp/{handle} || cat /tmp/{handle}"),
                         "held stream reply",12)
            else:
                raw=docker("exec",ctl,*command)
            result=json.loads(raw)
            if expected is None:
                assert result["state"] in ("timeout","closed") and result["received"]==0,(entry,port,source,result)
            else:
                assert result==dict(state="ok",received=count,letter=expected),(entry,port,source,count,expected,result)
            proof["transfers"].append(dict(entry=NODES[entry],port=port,protocol=proto,source=source,expected=count,
                                           marker=expected,**result))
        def pair(port,size,mark):
            with ThreadPoolExecutor(max_workers=2) as executor:
                tests=[executor.submit(measure,entry,port,10,size,mark) for entry in NODES]
                for t in tests:t.result()
        def release(*numbers):
            for h in numbers:docker("exec",ctl,"touch","/tmp/stream"+str(h)+".close")
        def sessions(label,ips,connections,second=0):
            expected={"entry-a":(ips,connections,connections),"entry-b":(second,second,second)}
            actual={}
            def match():
                nonlocal actual
                row=account()
                actual={v["node"]:(v["ips"],v["connections"],v["confirmed"]) for v in row.get("sessions",[])}
                return actual==expected and not row["pending"]
            try:wait(match,label,35)
            except AssertionError:
                print("Observed sessions",actual,"expected",expected,flush=True)
                raise
            proof["sessions"].append(dict(label=label,counts=actual))
            print("PASS",label,actual,flush=True)
            record()
        snapshot_usage("initial",0,0,0)
        for index,source_ip in enumerate((10,10,11,12),1):
            measure(2,20001+index,source_ip,CHUNK,"A",handle="stream"+str(index))
        measure(3,20007,13,CHUNK,"A",handle="stream7")
        sessions("three IPs and four acknowledged streams",3,4,1)
        measure(2,20006,13,CHUNK,None)
        measure(2,20006,13,64,None,"udp")
        measure(2,20006,10,CHUNK,"A",handle="stream5")
        sessions("repeated source consumes only one IP",3,5,1)
        measure(2,20007,10,CHUNK,None)
        measure(2,20080,13,CHUNK,"b")
        release(3)
        sessions("released one source",2,4,1)
        measure(2,20008,13,CHUNK,"A",handle="stream6")
        sessions("new source after release",3,5,1)
        release(1,2,4,5,6,7)
        sessions("no residual sessions",0,0)
        measure(3,20009,10,5*CHUNK,"A")
        paid_bytes=12*CHUNK
        snapshot_usage("account admission",0,paid_bytes,paid_bytes)
        # Both nodes hold an equal part of both strict pools. Measure a
        # deterministic amount before any configuration or process change.
        pair(20001,32768,"A")
        rule_bytes=65536
        paid_bytes+=65536
        snapshot_usage("before retarget",rule_bytes,paid_bytes,paid_bytes)
        managed_change=dict(managed)
        managed_change.pop("managed")
        managed_change.update(target_host=block+"4",target_port=8449)
        assert change(own,snapshot(own,"update",id=first_id,key=uid(),**managed_change),True)==first_id
        assert change(own,snapshot(own,"update",id=second_id,key=uid(),**item(entitlement,20002,block+"4",8448)))==second_id
        assert {r["port"]:r["id"] for r in own(BASE)["rules"]}==initial_rules
        wait(ready,"same leases after editing",50)
        snapshot_usage("same IDs after retarget",rule_bytes,paid_bytes,paid_bytes)
        stop(ctl,NEW,"controller","/tmp/controller")
        pair(20001,32768,"b")
        pair(20002,8192,"B")
        measure(3,20080,13,CHUNK,"b")
        rule_bytes+=65536
        paid_bytes+=65536+16384
        admin=start_controller(ctl,NEW,client,password)
        (alice,own,_),(bob,other,_)=users(admin,client,identities)
        snapshot_usage("controller restart with buffered use",rule_bytes,paid_bytes,paid_bytes)
        stop(ctl,NEW,"node","/tmp/entry-a")
        measure(3,20080,13,CHUNK,"b")
        docker("exec","-d",ctl,NEW,"node","--controller","https://127.0.0.1:9810","--fingerprint",pin,
               "--id","entry-a","--data","/tmp/entry-a")
        def restarted():
            try:
                measure(2,20080,13,CHUNK,"b")
                return True
            except AssertionError:
                return None
        wait(restarted,"restarted entry served independent customer",45)
        wait(ready,"both budgets after node restart",60)
        snapshot_usage("node restart",rule_bytes,paid_bytes,paid_bytes)
        pair(20001,65536,"b")
        rule_bytes+=131072
        paid_bytes+=131072
        snapshot_usage("logical rule exhausted",rule_bytes,paid_bytes,paid_bytes)
        assert rule_bytes==262144 and paid_bytes==327680
        for entry in NODES: measure(entry,20001,10,CHUNK,None)
        pair(20002,32768,"B")
        paid_bytes+=65536
        snapshot_usage("other paid rule still works",rule_bytes,paid_bytes,paid_bytes)
        pair(20002,65536,"B")
        paid_bytes+=131072
        assert paid_bytes==524288
        snapshot_usage("subscription exhausted",rule_bytes,paid_bytes,paid_bytes)
        measure(2,20008,13,CHUNK,None)
        measure(3,20002,10,CHUNK,None)
        measure(2,20080,13,CHUNK,"b")
        pair(20070,32768,"A")
        total=paid_bytes+65536
        snapshot_usage("account exhausted",rule_bytes,paid_bytes,total,paused=True)
        for entry in NODES:
            measure(entry,20070,11,CHUNK,None)
            measure(entry,20080,11,CHUNK,"b")
        assert other(BASE)["rules"][0]["id"]==outside
        confirm_ownership(own,other,first_id,second_id,outside)
        if args.browser:
            capture(args,origin,auth=first_auth,folder=out)
        increased=ACCOUNT+98304
        account_limit(increased,limits["version"])
        snapshot_usage("account extended",rule_bytes,paid_bytes,total,account_max=increased)
        measure(2,20070,10,8192,"A","udp")
        measure(2,20003,10,CHUNK,None)
        measure(3,20001,10,CHUNK,None)
        snapshot_usage("only manual grant restored",rule_bytes,paid_bytes,total+8192,account_max=increased)
        state=admin("commerce/state")
        account_wallet=next(row for row in state["accounts"] if row["id"]==alice)
        assert account_wallet["cents"]==850 and len([o for o in state["orders"] if o["account"]==alice])==1
        assert other("portal/account-limits")["account"]==bob
        # Bob's two entries can flush on different heartbeats. Check both
        # durable counters against every successful echo before taking proof.
        expected=sum(t["received"] for t in proof["transfers"] if t["port"]==20080)
        assert expected==7*CHUNK
        def other_charges():
            usage=other(BASE)["rules"][0]["raw_usage"]
            assert not usage.get("incomplete") and max(usage["rx"],usage["tx"])<=expected
            return usage if usage["rx"]==usage["tx"]==expected else None
        independent_use=wait(other_charges,"all independent customer reports",70)
        proof["other"]=dict(independent_use)
        proof.update(passed=True,wallet_cents=850,finished=datetime.now(timezone.utc).isoformat())
        print("PASS independent customer raw uploads and downloads",expected,flush=True)
        record()
        print("PASS isolated account still receives replies, one charge for subscription, independent restrictions retained")


def confirm_ownership(own,other,first,second,outside):
    owner=own(BASE)
    neighbor=other(BASE)
    assert outside not in json.dumps(owner) and first not in json.dumps(neighbor)
    other("portal/service-live",dict(services=[first,second]),want=404)
    own("portal/service-live",dict(services=[outside]),want=404)


def capture(args,origin,auth,folder):
    from playwright.sync_api import sync_playwright,expect
    from test_ui import launch
    with sync_playwright() as pw:
        browser=launch(pw,args.browser)
        try:
            page=browser.new_page(ignore_https_errors=True,locale="zh-CN",viewport={"width":1280,"height":930},
                                  reduced_motion="reduce",service_workers="block")
            page.set_default_timeout(18000)
            page.route("**/*",lambda r:r.continue_() if r.request.url.startswith(origin+"/") else r.abort())
            loc=page.locator
            page.goto(origin+"/portal",wait_until="networkidle")
            if not loc("#portal-login").count():page.reload(wait_until="networkidle")
            for key in ("email","password"):loc(f"#portal-login [name={key}]").fill(auth[key])
            loc("#portal-login [type=submit]").click()
            loc("[data-do=tab][data-id=selfservice]").click()
            expect(loc(".self-rule")).to_have_count(11)
            def picture(name):
                assert not loc("input[type=password]:visible").count()
                assert page.evaluate("document.documentElement.scrollWidth<=innerWidth+1")
                page.screenshot(path=folder/(name+".png"))
            loc(".self-source").first.evaluate("e=>e.scrollIntoView({block:'center'})")
            picture("subscription")
            first=loc(".self-rule").filter(has_text="Service 20001")
            for hint in ("这条规则的共享额度已用尽","这份授权的共享额度已用尽","账户总额度已用尽"):
                expect(first).to_contain_text(hint)
            first.evaluate("e=>e.scrollIntoView({block:'center'})")
            picture("rule")
            loc("#portal-group-card").click()
            loc("[data-do=tab][data-id=account-limits]").first.click()
            expect(loc("#account-limits-portal")).to_contain_text("额度已耗尽")
            loc("#account-limits-portal").evaluate("e=>e.scrollIntoView({block:'center'})")
            picture("account")
        finally:
            browser.close()


if __name__=="__main__":
    os.umask(0o077)
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary",required=True,type=Path)
    parser.add_argument("--browser",choices=("chromium","webkit"))
    parser.add_argument("--work",type=Path,default=lab.ROOT/"bin/next-release/self")
    options=parser.parse_args()
    options.work=options.work.resolve()
    run(options)
