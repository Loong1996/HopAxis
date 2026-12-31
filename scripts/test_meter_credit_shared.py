"""Two independent loopback nodes. Keep one disconnected during settlement."""
from concurrent.futures import ThreadPoolExecutor
from contextlib import closing
import json
import secrets
import socket
import sqlite3

from isolated_next import run, LOOP, eventually, roundtrip
from test_ui import spare_port
from test_continuity import stopped


def wallet(lab, name):
    with closing(sqlite3.connect((lab.root/name/"node.db").as_uri()+"?mode=ro",uri=True)) as db:
        row=db.execute("SELECT body FROM shared_wallet WHERE retained=1").fetchone()
        return json.loads(row[0]) if row else {}


def exercise(lab):
    p=spare_port(socket.AF_INET,socket.AF_INET6)
    hosts={"first":(LOOP,p),"late":("::1",p)}
    cfg=dict(nodes=[dict(id=k,bind=a,address=a,pool=str(p)) for k,(a,_) in hosts.items()],
        entry_groups=[dict(id="double",name="双入口",nodes=list(hosts))],
        templates=[dict(id="pass",driver="native",protocol="both",entry_group="double",
                        group_path={},meter=True,allow=[LOOP,"::1"])],
        services=[dict(id="shared",template_id="pass",target=lab.echo(),port=p,disabled=True)])
    lab.commit(cfg)
    processes={k:lab.node(k) for k in hosts}
    lab.ready("continuity-v1")
    uid=lab.call("commerce/accounts",dict(email="dual@local.test",password=secrets.token_urlsafe(24)))["id"]
    lab.call("commerce/action",dict(action="adjust",account=uid,amount=3,key=secrets.token_hex(20),text="loopback"))
    ref=lab.call("metered",dict(action="grant",account=uid,service="shared",revision=lab.call()["revision"],
        key=secrets.token_hex(20),rate=dict(price=65536,multiplier_milli=1000),offline_reserve_cents=2))
    unit=16384

    def bill():
        lab.call("metered",{"action":"reconcile"})
        item=lab.call("metered")["items"][0]
        assert item["due"]==0 and item["state"] not in ("review","failed")
        return item

    def charged():
        return sum(o["paid"] for o in bill()["orders"])

    def allocated():
        return bill()["state"]=="active" and all(wallet(lab,k).get("cap")==[unit,0] for k in hosts)
    eventually(allocated,"one funded cent per entry")
    lab.controller.kill()
    lab.controller.wait(10)

    def drain(address):
        roundtrip(address,socket.SOCK_STREAM,unit//4)
        roundtrip(address,socket.SOCK_DGRAM,unit//4)
        eventually(lambda:stopped(address),"entry cap",5)
        return True
    with ThreadPoolExecutor(max_workers=2) as pool:
        assert all(pool.map(drain,hosts.values()))
    processes["late"].terminate()
    processes["late"].wait(12)
    lab.restart_controller()
    eventually(lambda:charged()==1,"only the reconnected entry settled",45)
    # The remaining balance is two cents. One is still owed by the
    # disconnected node. Only one new cent can be released to 'first'.
    def next_allowance():
        row=wallet(lab,"first")
        assert row["cap"][0]<=unit*2, "borrowed unconfirmed bytes from another entry"
        if row["cap"][0]==unit*2:
            return True
        with socket.create_connection(hosts["first"],timeout=1):
            pass
        return False
    eventually(next_allowance,"incremental funded credit",30)
    drain(hosts["first"])
    eventually(lambda:charged()==2,"new allocation settled",45)
    assert bill()["offline_credit"]["held_cents"]==1
    assert stopped(hosts["first"])
    lab.node("late")
    lab.ready("continuity-v1")
    eventually(lambda:charged()==3,"late entry reconciliation",55)
    eventually(lambda:bill()["state"]=="paused","zero balance pause",50)
    row=bill()
    assert row["offline_credit"]["held_cents"]==0 and sum(o["rx"]+o["tx"] for o in row["orders"])==3*unit
    lab.call("metered",dict(action="stop",id=ref["id"]))
    eventually(lambda:bill()["offline_credit"]["released"],"all wallets returned",40)
    lab.evidence("shared-credit",dict(bytes=3*unit,offline_bytes=2*unit,paid=3,due=0,ipv4=True,ipv6=True))


if __name__=="__main__":
    run(exercise,{"HOPAXIS_MIRROR_ONLY":"1"})
