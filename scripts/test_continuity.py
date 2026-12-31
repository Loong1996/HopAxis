"""Real loopback Node, authenticated controller loss, hard restart and replay.

Only disposable processes and data created by Lab are affected. No external
connections or system settings are required.
"""
from contextlib import closing
import json
import socket
import sqlite3
import time

from playwright.sync_api import expect

from isolated_next import run, LOOP, eventually, port, roundtrip
from test_ui import running


def queues(lab):
    return {v["id"]: v.get("usage_queue", {}) for v in lab.call("management-traffic")["nodes"]}


def persisted(lab):
    with closing(sqlite3.connect((lab.root/"front"/"node.db").as_uri()+"?mode=ro", uri=True)) as db:
        db.execute("begin")
        pending = db.execute("select coalesce(sum(rx+tx),0) from pending where role='entry'").fetchone()[0]
        batch = db.execute("select payload from outbox where seq=1").fetchone()
        if batch:
            pending += sum(r.get("rx", 0)+r.get("tx", 0) for r in json.loads(batch[0])["usage"] if r["role"]=="entry")
        return pending


def resumed(address):
    try:
        with socket.create_connection(address, .45) as s:
            s.sendall(b"!")
            return s.recv(1) == b"!"
    except OSError:
        return False


def stopped(address):
    # Require the process to be listening. A failed process is not a pass.
    try:
        s = socket.create_connection(address, .4)
    except OSError:
        return False
    with s:
        try:
            s.sendall(b".")
            return s.recv(1) == b""
        except (BrokenPipeError, ConnectionResetError):
            return True
        except TimeoutError:
            return False


def exercise(lab):
    p = port()
    address = (LOOP, p)
    cfg = dict(nodes=[dict(id=k, address=LOOP, bind=LOOP, pool=str(p)) for k in ("front", "extra")])
    lab.commit(cfg)
    node = lab.node("front")
    lab.node("extra")
    lab.ready("continuity-v1")
    cfg.update(templates=[dict(id="tcpudp", name="回环", driver="native", protocol="both", meter=True,
                               allow=[LOOP], paths=[dict(entry="front")])],
               services=[dict(id="test", template_id="tcpudp", target=lab.echo(), port=p)])
    lab.commit(cfg)
    eventually(lambda: all(q.get("policy", {}).get("mode") == "continue" for q in queues(lab).values()),
               "negotiated policy")
    lab.visit("management-traffic")
    lab.loc("#mt-all").check()
    lab.button("traffic-offline")
    lab.field("offlineMode").select_option("limit")
    lab.field("offlineAfter").fill("90")
    lab.field("offlineMbps").fill("8")
    lab.field("checkpoint").select_option("2")
    lab.submit()
    expect(lab.loc("#sheet")).not_to_be_visible()
    eventually(lambda: all(q.get("policy", {}).get("mbps") == 8 for q in queues(lab).values()),
               "batched offline limits")
    lab.button("traffic-offline", "front")
    lab.field("offlineMode").select_option("stop")
    expect(lab.field("offlineMbps")).to_be_disabled()
    lab.field("offlineAfter").fill("30")
    lab.field("checkpoint").select_option("0")
    for loc, width in (("zh-CN", 320), ("en", 390), ("zh-CN", 1320)):
        lab.page.set_viewport_size(dict(width=width, height=750))
        lab.page.evaluate("async lang=>(await import('/assets/i18n.js')).setLanguage(lang)", loc)
        expect(lab.loc("#sheet")).to_contain_text("Offline policy" if loc=="en" else "失联保护")
        for el in ("#sheet .sheet-body", "body"):
            assert lab.loc(el).evaluate("e=>e.scrollWidth-e.clientWidth") <= 2, (el, width)
        lab.shot("offline-policy-"+str(width))
    lab.submit()
    expect(lab.loc("#sheet")).not_to_be_visible()
    def protected():
        q = queues(lab)
        return q["front"].get("policy", {}).get("mode") == "stop" and q["front"]["checkpoint_seconds"] == 1 and q["extra"]["policy"]["mbps"] == 8
    eventually(protected, "confirmed faster checkpoint")
    lab.button("traffic-info", "front")
    expect(lab.loc("#sheet .mt-queue")).to_contain_text("暂停入口")
    expect(lab.loc("#sheet .mt-queue")).to_contain_text("已确认")
    lab.button("close")
    lab.evidence("offline-ui", dict(nodes=2, widths=[320,390,1320]))
    if lab.engine != "chromium":
        return
    lab.page.goto("about:blank")
    lab.controller.kill()
    lab.controller.wait(10)
    start = time.monotonic()
    size = 128 * 1024
    roundtrip(address, socket.SOCK_STREAM, size)
    roundtrip(address, socket.SOCK_DGRAM, 512)
    expected = 2*(size+512)
    eventually(lambda: persisted(lab)==expected, "durable bytes during partition", 8)
    checkpoint = time.monotonic()-start
    # Do not generate any extra business traffic while waiting for protection.
    while time.monotonic()-start < 30.2:
        assert node.poll() is None
        time.sleep(.2)
    eventually(lambda: stopped(address), "closed ingress", 4)
    node.kill()
    node.wait(10)
    node = lab.node("front")
    eventually(lambda: stopped(address), "cold start restriction")
    assert persisted(lab)==expected and node.poll() is None
    lab.controller = lab.enter_context(running(lab.binary, ["controller", "--data", lab.root/"controller",
        "--listen", lab.origin.split("//")[1]], HOPAXIS_ADMIN_PASSWORD=lab.secret, **lab.controller_env))
    def up():
        assert lab.controller.poll() is None
        try:
            with socket.create_connection((LOOP, int(lab.origin.rsplit(":",1)[1])), .2):
                return True
        except OSError:
            return False
    eventually(up, "controller restart")
    lab.call("login", {"password":lab.secret})
    lab.ready("continuity-v1")
    def total():
        return sum(r["rx"]+r["tx"] for r in lab.call()["usage"] or [] if r["role"]=="entry")
    eventually(lambda: total()==expected and not persisted(lab), "reconciled exactly once", 50)
    eventually(lambda: queues(lab)["front"].get("last_ack"), "persisted receipt")
    assert resumed(address)
    roundtrip(address, socket.SOCK_DGRAM, 134)
    eventually(lambda: total()==expected+270 and not persisted(lab), "new bytes after recovery", 40)
    lab.evidence("offline-replay", dict(offered=expected, checkpoint_s=round(checkpoint,3), confirmed=total(),
                                      restricted=True, hard_restart=True))


if __name__=="__main__":
    run(exercise, {"HOPAXIS_MIRROR_ONLY":"1"})
