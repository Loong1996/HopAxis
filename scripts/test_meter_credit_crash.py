"""Unclean exit between a wallet reservation and the next usage checkpoint."""
from contextlib import closing
import json
import secrets
import socket
import sqlite3
import time

from playwright.sync_api import expect
from isolated_next import run, LOOP, eventually, port, roundtrip


def exercise(lab):
    p=port()
    lab.commit(dict(nodes=[dict(id="front",address=LOOP,bind=LOOP,pool=str(p))],
        templates=[dict(id="t",driver="native",protocol="both",meter=True,
                        paths=[dict(entry="front")],allow=[LOOP])],
        services=[dict(id="web",name="本地断电复核",template_id="t",target=lab.echo(),port=p,disabled=True)]))
    node=lab.node("front")
    lab.ready("continuity-v1")
    uid=lab.call("commerce/accounts",dict(email="power@local.test",password=secrets.token_urlsafe(22)))["id"]
    lab.call("commerce/action",dict(action="adjust",account=uid,amount=5,key=secrets.token_hex(18),text="local"))
    grant=lab.call("metered",dict(action="grant",service="web",account=uid,key=secrets.token_hex(16),
        revision=lab.call()["revision"],rate={"price":1024,"multiplier_milli":1000},offline_reserve_cents=2))["id"]

    def info():
        lab.call("metered",{"action":"reconcile"})
        return lab.call("metered")

    def ready():
        row=info()["items"][0]
        return row["state"]=="active" and row["offline_credit"]["unreported"]==2<<20

    eventually(ready,"wallet funded")
    lab.controller.kill()
    lab.controller.wait(10)
    # Let the immediate disconnect notification settle. Never patch the
    # database or disable SQLite fsync to manufacture an inconsistency.
    time.sleep(1.6)
    roundtrip((LOOP,p),socket.SOCK_STREAM,1024)
    node.kill()
    node.wait(10)
    with closing(sqlite3.connect((lab.root/"front"/"node.db").as_uri()+"?mode=ro",uri=True)) as db:
        before=json.loads(db.execute("SELECT body FROM shared_wallet WHERE retained=1").fetchone()[0])
    assert before["High"][0] > before["Used"][0], "expected a partially spent journal reservation"
    lab.node("front")
    lab.restart_controller()
    lab.ready("continuity-v1")
    eventually(lambda:info()["items"][0]["offline_credit"]["gap"],"conservative recovery")
    assert not info().get("credit_reviews")
    lab.call("metered",dict(action="stop",id=grant))
    review=eventually(lambda:info().get("credit_reviews"),"all entries returned",40)[0]
    assert review["held_cents"]==2 and review["recorded"]==before["High"][0]
    assert review["metered"]<=2048
    lab.visit("metered")
    lab.button("meter-credit-review",grant)
    expect(lab.loc("#sheet")).to_contain_text("永久放弃")
    lab.page.set_viewport_size(dict(width=360,height=800))
    assert lab.loc("#sheet .sheet-body").evaluate("e=>e.scrollWidth-e.clientWidth")<=2
    # The screenshot precedes entering credentials.
    lab.shot("credit-review")
    lab.field("confirm").check()
    assert lab.field("password").count() == 0
    lab.submit()
    expect(lab.loc("#sheet")).not_to_be_visible()
    assert not info().get("credit_reviews")
    customer=next(a for a in lab.call("commerce/state")["accounts"] if a["id"]==uid)
    assert customer["cents"]==5 and not customer.get("reserved_cents")
    item=info()["items"][0]
    assert item["waived_at"]>0 and item["offline_credit"]["released"]
    assert not any(o["paid"] for o in item["orders"])
    lab.evidence("credit-crash",dict(transferred=2048, wallet_bound=review["recorded"],
        metered=review["metered"],charged_cents=0,balance=5))


if __name__=="__main__":
    run(exercise,{"HOPAXIS_MIRROR_ONLY":"1"})
