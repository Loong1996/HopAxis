#!/usr/bin/env python3
"""C01–C17 mixed-version fixture using the original v2.2.0 and a current build.

Only the new disposable Docker-internal network from test_selfservice_next
is used. All identities, mailbox addresses and balance codes are synthetic.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import time

import test_selfservice_next as lab
import test_selfservice_upgrade as old


def run(opts):
    path=opts.work/"commerce-upgrade.json"
    proof=dict(passed=False,echoes=[],original=hashlib.sha256(opts.previous.read_bytes()).hexdigest(),
               binary=hashlib.sha256(opts.binary.read_bytes()).hexdigest(),balances=[],usage=[])
    with lab.isolated(opts) as (ctl,block,admin,client,port,password):
        data=old.legacy_setup(ctl,block,admin,client,proof)
        account,creds=data["identities"]["alice"]
        other,guest=data["identities"]["bob"]
        plan=data["plan"]
        sid=data["paid_id"]
        alice=client()
        alice("portal/login",creds)
        session=alice.__self__.session
        def issue(kind,amount):
            item=admin("commerce/action",dict(action="issue",code=dict(kind=kind,amount=amount,remaining=1,
                                      expires=int(time.time())+3600)))
            return item["code"]
        credit=issue("credit",25)
        coupon=issue("discount",1000)
        admin("commerce/action",dict(action="settings",settings=dict(tickets=True)))
        admin("commerce/tickets",dict(action="attachments",enabled=True))
        ticket=alice("portal/tickets",dict(action="create",account=account,category="service",priority="normal",
                       subject="Original contract",text="Legacy ticket",key=old.uid(),plan=plan))["id"]
        expected=old.immutable_billing(admin,account,data)
        original=old.route(admin,sid)
        proof["usage"].append(lab.wait(lambda:old.usage(admin,sid),"original fixed traffic",70))
        old.stop(ctl,old.OLD,'controller','/tmp/controller')
        proof["echoes"].append(lab.echo(ctl,data["port"],"udp","A:8443"))
        admin=old.start_controller(ctl,old.NEW,client,password)
        old.fresh_node(admin,False)
        assert old.immutable_billing(admin,account,data)==expected
        assert old.route(admin,sid)["listener_ids"]==original["listener_ids"]
        assert admin("state")["fingerprint"]==data["fingerprint"]
        buyer=client()
        buyer.__self__.session=session
        customer=buyer('portal/state')
        assert customer["accounts"][0]["id"]==account and customer["accounts"][0]["cents"]==850
        assert any(v["id"]==ticket for v in customer["tickets"])
        assert all("binding" not in p["body"] and "destination" not in p["body"] for p in customer["plans"])
        config=admin("commerce/access")["policy"]
        assert config["captcha"]=="none" and not any(config[k] for k in
                ("single_session","require_email","recover_email","recover_telegram","support","google_registration"))
        assert not customer.get("direct")
        assert not admin("updates/compatibility")["blocking"]
        proof["old_session_retained"]=True
        print("PASS v2.2.0 controller to new controller with old Node. Identity, active listener, wallet, ticket and customer session preserved.",flush=True)
        def subscription():
            return next(v for v in admin("commerce/state")["subscriptions"] if v["account"]==account)
        def read_balance(expected):
            cents=next(a["cents"] for a in admin("commerce/state")["accounts"] if a["id"]==account)
            assert cents==expected,(cents,expected)
            proof["balances"].append(cents)
        read_balance(850)
        assert buyer("portal/action",data["order"])["id"]==data["purchase"]["id"]
        voucher=dict(action="redeem",account=account,coupon=credit)
        for _ in range(2):buyer("portal/action",voucher)
        read_balance(875)
        def renewal(cmd,amount):
            prior=subscription()["expires"]
            row=buyer("portal/action",cmd)
            assert row["charged"]==amount
            def settled():
                item=next(v for v in admin("commerce/state")["orders"] if v["id"]==row["id"])
                assert item["state"]!="failed"
                return item["state"]=="completed"
            lab.wait(settled,"confirmed subscription renewal",80)
            assert buyer("portal/action",cmd)["id"]==row["id"]
            assert subscription()["expires"]==prior+30*86400
            assert old.route(admin,sid)["port"]==data["port"]
        renewal(dict(data["order"],key=old.uid(),coupon=coupon,subscription_version=subscription()["version"]),135)
        read_balance(740)
        print("PASS legacy 25-fen credit, old 10% discount and old purchase form processed once. Port and account retained.",flush=True)
        raw=next(v for v in admin("commerce/state")["plans"] if v["id"]==plan)["body"]
        assert not raw.get("version")
        after=dict(raw,price=175,up=12,sales=dict(renew=True))
        payload=dict(plan=after,mode="future",key=old.uid(),revision=admin("state")["revision"])
        prefix="commerce/plans/"+plan+"/"
        review=admin(prefix+"preview",payload)
        assert review["next"]["version"]==2 and review["items"][0]["prior"]["version"]==1
        payload.update(confirm=True,confirm_impact=review["impact"],confirm_ports=review["ports"],preview=review["preview"])
        current=admin(prefix+"apply",payload)
        assert current["version"]==2 and current["retained"]==1
        stale=dict(data["order"],key=old.uid(),subscription_version=subscription()["version"])
        buyer("portal/action",stale,want=409)
        admin("commerce/action",dict(stale,action="gift",key=old.uid()),want=409)
        second=client()
        second("portal/login",guest)
        assert not any(p["id"]==plan for p in second("portal/state")["plans"])
        second("portal/action",dict(stale,key=old.uid(),account=other,plan_version=2,subscription_version="0"),want=409)
        read_balance(740)
        policy=dict(config,single_session=True)
        admin("commerce/access",dict(policy=policy),want=409)
        admin("commerce/access",dict(policy=policy,signout=True))
        buyer("portal/state",want=401)
        second("portal/state",want=401)
        buyer("portal/login",creds)
        renewal(dict(stale,key=old.uid(),plan_version=2),175)
        read_balance(565)
        assert not next(v for v in admin("state")["catalog"]["services"] if v["id"]==sid).get("up_mbps")
        warnings=admin("updates/compatibility")["blocking"]
        assert any("单设备" in s for s in warnings) and any("套餐" in s for s in warnings)
        proof.update(revision_after_first_edit=2,stale_price_rejected=True,permissions_block_downgrade=True)
        print("PASS first plan edit requires a fresh version, stale purchase and gift rejected, old resources preserved, single-session opt-in and downgrade guard.",flush=True)
        proof["echoes"].append(lab.echo(ctl,data["port"],"tcp","A:8443"))
        old.stop(ctl,old.OLD,'node','/tmp/front')
        old.start_front(ctl,old.NEW,data['fingerprint'])
        old.fresh_node(admin,True)
        proof["echoes"].append(lab.echo(ctl,data["port"],"tcp","A:8443"))
        proof["echoes"].append(lab.echo(ctl,data["port"],"udp","A:8443"))
        def observed():
            n=old.usage(admin,sid)
            if n>proof["usage"][0]:return n
        proof["usage"].append(lab.wait(observed,"usage after upgrade",80))
        assert len([r for r in admin("commerce/state")["orders"] if r["account"]==account])==3
        read_balance(565)
        statement=buyer("portal/statements/preview",dict(type="all",account=account))
        assert statement["count"]["orders"]==3 and statement["count"]["ledger"]==5
        assert statement["count"]["payments"]==0
        proof["statement_counts"]=statement["count"]
        proof["passed"]=True
        path.write_text(json.dumps(proof,indent=2))
        print("PASS actual updated Node, original listeners, ongoing traffic and 3 orders / 5 ledger entries / no duplicate payment.",flush=True)


if __name__=="__main__":
    os.umask(0o077)
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary",type=lambda p:Path(p).resolve(),required=True)
    parser.add_argument("--previous",type=lambda p:Path(p).resolve(),required=True)
    parser.add_argument("--work",type=lambda p:Path(p).resolve(),default=Path("bin/next-release/commerce").resolve())
    opts=parser.parse_args()
    opts.work.mkdir(mode=0o700,parents=True,exist_ok=True)
    run(opts)
