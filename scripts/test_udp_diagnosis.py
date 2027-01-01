#!/usr/bin/env python3
"""Real UDP-only route on loopback with two adjacent IX nodes and a silent endpoint."""
import json
import socket
import socketserver
import threading
import time

from playwright.sync_api import expect
from isolated_next import LOOP, port, run, roundtrip, eventually
from test_modules import check_layout


def exercise(lab):
    # A protocol-aware server ignores an empty diagnostic datagram but
    # responds to regular traffic. It must never be labelled unreachable.
    business = []
    class Service(socketserver.BaseRequestHandler):
        def handle(self):
            data, sock = self.request
            business.append(len(data))
            if data:
                sock.sendto(data, self.client_address)

    target = lab.enter_context(socketserver.UDPServer((LOOP, 0), Service))
    threading.Thread(target=target.serve_forever, daemon=True).start()
    lab.callback(target.shutdown)
    numbers=set()
    while len(numbers)<10:
        numbers.add(port())
    edge,first,second,reserved1,reserved2,measure1,measure2,*_ = sorted(numbers)
    def node(key, listen, check=None):
        row=dict(id=key, name="回环 "+key, address=LOOP, bind=LOOP, pool=str(listen))
        if check:
            row.update(pool=f"{listen},{check}",ix_probe_port=check)
        return row
    nodes=[node("edge",edge),node("first",first,reserved1),node("second",second,reserved2)]
    lab.commit(dict(nodes=nodes))
    lab.node("edge")
    for key,number in [('first',measure1),('second',measure2)]:
        lab.node(key,HOPAXIS_OBSERVE_PORT=str(number))
    lab.ready("observe-route-v1")
    path=dict(entry="edge",hops=["first","second"])
    tpl=dict(id="udp",driver="native",protocol="udp",allow=[LOOP],paths=[path])
    service=dict(id="test",name="仅数据报",port=edge,template_id="udp",
                 target=f"{LOOP}:{target.server_address[1]}")
    lab.commit(dict(nodes=nodes,templates=[tpl],services=[service]))
    def echo():
        return roundtrip((LOOP,edge),socket.SOCK_DGRAM,n=240)
    def hops():
        return lab.call("route-health?entry=edge&service=test")["hops"]
    echo()
    eventually(lambda: len(hops())==3 and all(any(c.get("down_packets") for c in h.get('counters',[])) for h in hops()),"packet counters")
    lab.visit("routes")
    loc=lab.loc
    if not loc('[data-do=route-health]:visible').count():
        lab.button("select-service","test")
    lab.button("route-health")
    start=time.monotonic()
    loc('[data-rh=run]').click()
    expect(loc('.rh-alert')).to_contain_text("分段检查已完成",timeout=35000)
    expect(loc('[data-tcp-result]')).to_have_count(0)
    expect(loc('[data-udp-result=send]')).to_have_count(2)
    for section in loc('[data-udp-result=send]').all():
        expect(section).to_contain_text("8 / 8")
        expect(section).to_contain_text("0.0%")
    expect(loc('[data-udp-result=target]')).to_contain_text("无响应，无法判断")
    assert business==[240,0],business
    echo()
    expect(loc(".rh-overview")).to_contain_text("各跳均有回传",timeout=19000)
    assert all(c.get("up_packets")==2 and c.get("down_packets")==2 for h in hops() for c in h["counters"])
    with lab.page.expect_download() as download:
        loc('[data-rh=export]').click()
    raw=download.value.path().read_text()
    item=json.loads(raw)
    assert len(item["hops"])==3 and item["hops"][2]["udp"]["out"]["verdict"]=="silent"
    assert not any(x in raw for x in [LOOP, "回环", "仅数据报", "secret", "ticket", "fingerprint", "operation"])
    for w in (390,320,1270):
        lab.page.set_viewport_size({"width":w,"height":820})
        check_layout(lab.page)
        assert loc(".sheet-body").evaluate("e=>e.scrollWidth<=e.clientWidth+2")
    lab.shot("udp-only")
    print("PASS",lab.engine,"pure UDP, 3 nodes, 2 measured edges, no TCP, silent external, business traffic and redaction",round(time.monotonic()-start,1),"s")
    lab.page.keyboard.press("Escape")
    lab.visit("observe")
    lab.button("observe-view", "link")
    expect(loc('#observe-results')).to_contain_text("无响应，无法判断")
    assert len(lab.call("observe/tests"))==1


if __name__=="__main__":
    run(exercise,{"HOPAXIS_AUTO_CHECK":"0","HOPAXIS_MIRROR_ONLY":"1"})
