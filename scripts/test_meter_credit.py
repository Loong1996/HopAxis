"""Real local ingress, rolling funds reservation and offline exhaustion."""
import secrets
import socket

from playwright.sync_api import expect

from isolated_next import run, LOOP, eventually, port, roundtrip
from test_ui import menu_item
from test_continuity import stopped, persisted


def exercise(lab):
    p = port()
    address = (LOOP,p)
    cfg = dict(nodes=[dict(id="front", address=LOOP, bind=LOOP, pool=str(p))],
        templates=[dict(id="pass",name="私有回环",driver="native",protocol="both",meter=True,
                        paths=[dict(entry="front")],allow=[LOOP])],
        services=[dict(id="meter",name="测试入口",template_id="pass",target=lab.echo(),port=p,disabled=True)])
    lab.commit(cfg)
    lab.node("front")
    lab.ready("continuity-v1")
    creds = {"email":"reserve@local.test", "password":secrets.token_urlsafe(20)}
    uid = lab.call("commerce/accounts",creds)["id"]
    def move(amount,status=200):
        lab.call("commerce/action",dict(action="adjust", account=uid,amount=amount,
                 key=secrets.token_hex(16),text="回环预留验证"),status)
    move(3)
    lab.visit("metered")
    lab.button("metered-grant")
    lab.field("account").select_option(uid)
    lab.field("service").select_option("meter")
    lab.field("price").fill("524288")
    lab.field("offline_reserve_cents").fill("2")
    lab.submit()
    expect(lab.loc("#sheet .meter-credit")).to_contain_text("¥0.02")
    lab.submit()
    expect(lab.loc("#sheet")).to_be_hidden()
    def bill():
        lab.call("metered",dict(action="reconcile"))
        item=lab.call("metered")["items"][0]
        assert item["state"] not in ("failed","review"), item["state"]
        return item
    eventually(lambda:bill()["state"]=="active" and bill()["offline_credit"]["unreported"]==4096,
               "2 cents must authorize exactly 4096 bytes")
    move(-2,409)
    client=lab.new_page(390)
    lab.call("portal/login",creds,page=client)
    client.goto(lab.origin+"/portal")
    expect(client.locator("#portal-balance")).to_have_text("¥0.03")
    expect(client.locator("#portal-held")).to_contain_text("¥0.01")
    menu_item(client,"metered","#portal-nav").click()
    panel=client.locator("#metered-portal .meter-credit")
    panel.locator("summary").click()
    expect(panel).to_contain_text("4 KiB")
    expect(panel).to_contain_text("¥0.02")
    for lang,w in (("en",320),("zh-CN",390)):
        client.evaluate("async lang=>(await import('/assets/i18n.js')).setLanguage(lang)",lang)
        client.set_viewport_size(dict(width=w,height=820))
        assert client.evaluate("document.documentElement.scrollWidth-innerWidth")<=2
    client.goto("about:blank")
    lab.page.goto("about:blank")
    lab.controller.kill()
    lab.controller.wait(10)
    roundtrip(address,socket.SOCK_STREAM,1024)
    roundtrip(address,socket.SOCK_DGRAM,1024)
    eventually(lambda:stopped(address),"unfunded TCP blocked without controller",4)
    with socket.socket(socket.AF_INET,socket.SOCK_DGRAM) as udp:
        udp.settimeout(.5)
        udp.sendto(b"!",address)
        try:
            udp.recv(8)
        except TimeoutError:
            pass
        else:
            raise AssertionError("unfunded UDP forwarded")
    eventually(lambda:persisted(lab)==4096,"metered data on disk")
    # A graceful restart must retain the spent wallet, including while offline.
    lab.node("front")
    eventually(lambda:stopped(address),"no second allowance on restart",6)
    lab.restart_controller()
    lab.ready("continuity-v1")
    def paid_once():
        row=bill()
        return sum(d["paid"] for d in row["orders"])==2 and row["offline_credit"]["held_cents"]==1
    eventually(paid_once,"settlement and new hold",45)
    for _ in range(2):
        assert paid_once()
    move(-1,409)
    def ok():
        with socket.socket(socket.AF_INET,socket.SOCK_DGRAM) as udp:
            udp.settimeout(.35)
            udp.sendto(bytes(1024),address)
            try:
                return len(udp.recv(2048))==1024
            except TimeoutError:
                return False
    eventually(ok,"authorized final cent",32)
    def settled():
        row=bill()
        return row["state"]=="paused" and row["due"]==0 and sum(d["paid"] for d in row["orders"])==3
    eventually(settled,"zero balance and no debt",45)
    move(4)
    eventually(lambda:bill()["state"]=="active" and bill()["offline_credit"]["held_cents"]==2,"resumed after top-up")
    eventually(lambda:bill()["offline_credit"]["unreported"]>0,"top-up reallocated")
    roundtrip(address,socket.SOCK_STREAM,1024)
    eventually(lambda:sum(d["paid"] for d in bill()["orders"])==4,"recharged usage",35)
    lab.call("metered",{"action":"stop","id":bill()["id"]})
    eventually(lambda:bill()["offline_credit"]["released"],"settled hold released",50)
    account=next(a for a in lab.call("commerce/state")["accounts"] if a["id"]==uid)
    assert account["cents"]==3 and not account.get("reserved_cents"),account["cents"]
    lab.evidence("meter-credit",dict(cents_paid=4, offline_bytes=4096, total_bytes=8192, balance=3,
        hold_released=True, debt=0, widths=[320,390]))


if __name__=="__main__":
    run(exercise,{"HOPAXIS_MIRROR_ONLY":"1"})
