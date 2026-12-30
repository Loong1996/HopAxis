#!/usr/bin/env python3
"""D08. Actual multibranch GOST routes over loopback, plus a synthetic large catalog."""
import json
import secrets
import socket
from urllib.parse import urlsplit

from playwright.sync_api import expect
from isolated_next import run, eventually, LOOP, port, roundtrip
from test_large_lists import fixture


def check_layout(page):
    excess = page.evaluate("""()=>[...document.querySelectorAll('html,main,#geo-content,.hx-map-details,.hx-geo-items,.sheet-form,.sheet-foot')].filter(e=>e.clientWidth&&e.scrollWidth>e.clientWidth+2).map(e=>[e.className,e.clientWidth,e.scrollWidth])""")
    assert not excess, excess


def measure(lab):
    data=fixture()
    for i,node in enumerate(data["catalog"]["nodes"]):
        node["location"]={"latitude":(i*7)%119-55,"longitude":(i*33)%359-178}
    page=lab.new_page()
    page.route(lab.api+"state", lambda r:r.fulfill(json=data))
    page.goto(lab.origin+"/admin#map")
    expect(page.locator(".hx-geo-row")).to_have_count(50)
    page.locator("[data-do=map-mode][data-id=earth]").click()
    page.wait_for_function("()=>document.getElementById('geo-earth')?.width>300")
    count=page.locator(".fleet-map *").count()
    assert count<3500,count
    times=page.evaluate("""async()=>{
      const {ui}=await import('/assets/state.js')
      const input=document.getElementById('geo-query')
      const start=performance.now()
      const timings=[]
      for(const value of ['00001','entry-014','9999','ix2-249','42000','']) {
         const then=performance.now()
         input.value=value
         input.dispatchEvent(new Event('input'))
         document.querySelector('#geo-content').getBoundingClientRect()
         timings.push(Math.round((performance.now()-then)*10)/10)
      }
      const build=[]
      for(let i=0;i<4;++i){
        ui.state=structuredClone(ui.state)
        const then=performance.now()
        ui.redraw()
        document.querySelector('#geo-content').getBoundingClientRect()
        build.push(Math.round((performance.now()-then)*10)/10)
      }
      return {search_ms:timings,refresh_ms:build}
    }""")
    assert max(times["search_ms"]+times["refresh_ms"])<1500,times
    first=page.locator(".hx-geo-row").first
    service=first.get_attribute("data-id")
    assert service=="s10000",service
    first.click()
    page.locator("[data-do=geo-page][data-id='1']").click()
    assert first.get_attribute("data-id")!=service
    expect(page.locator("#geo-title")).to_have_text("线路 10000")
    page.locator("[data-do=edit-services]").first.click()
    expect(page.locator('#sheet [name=name]')).to_have_value("线路 10000")
    page.keyboard.press("Escape")
    page.locator("#geo-query").fill("cs-1")
    page.locator(".hx-geo-row").first.click()
    expect(page.locator(".hx-map-details [data-do=edit-services]")).to_have_count(0)
    check_layout(page)
    page.close()
    return {"nodes":1000,"services":10000,"dom":count,**times}


def exercise(lab):
    target=lab.echo()
    fr,second,busy,new=port(),port(),port(),port()
    entries=[("a","广州",23.13,113.26),("b","上海",31.2,121.47),
             ("relay","新加坡",1.3,103.8),("reserve","曼谷",13.8,100.5),
             ("e1","东京",35.7,139.7),("e2","首尔",37.57,126.98)]
    assert len(set([fr,second,busy,new]))==4
    nodes=[]
    for name,label,y,x in entries:
        pool=",".join(map(str,[fr,second,busy,new])) if name=="a" else ",".join(str(port()) for _ in range(6))
        item=dict(id=name,name=label,address=LOOP,bind=LOOP,pool=pool)
        if name!="reserve":
            item["location"]=dict(latitude=y,longitude=x)
        nodes.append(item)
    catalog={"nodes":nodes}
    lab.commit(catalog)
    for item in nodes:
        lab.node(item["id"])
    lab.ready()
    catalog.update(templates=[dict(id="t",name="亚洲专线",driver="gost",protocol="both",allow=[LOOP],
       meter=True,paths=[dict(entry="a",hops=["relay"],hop_candidates=[["reserve"]])],
       policy=dict(strategy="failover",exits=["e1","e2"]))],
       destinations=[dict(id="dest",name="悉尼",target=target,location=dict(latitude=-33.88,longitude=151.2))],
       services=[dict(id=key,template_id="t",destination_id="dest",target=target,port=p,name=label)
                 for key,p,label in [("main",fr,"华南 · 悉尼"),("peer",second,"第二入口端口")]])
    lab.commit(catalog)
    for typ in (socket.SOCK_STREAM,socket.SOCK_DGRAM):
        roundtrip((LOOP,fr),typ,2048)
    def metered():
        records=lab.call()["usage"] or []
        return next((row for row in records if row["service_id"]=="main" and row["role"]=="entry" and row["rx"]==row["tx"]==4096),None)
    eventually(metered,"live usage",80)
    lab.visit("map")
    loc=lab.loc
    expect(loc(".map-pin")).to_have_count(6)
    lab.button("map-zoom","2")
    expect(loc(".world.z2")).to_be_visible()
    lab.button("map-mode","earth")
    loc("#geo-query").fill("首尔 "+str(fr))
    expect(loc(".hx-geo-row")).to_have_count(1)
    lab.button("global-focus","main")
    expect(loc(".hx-geo-branch")).to_have_count(4)
    expect(loc(".hx-geo-live")).to_have_count(1)
    expect(loc(".hx-geo-paths")).to_contain_text("共享")
    expect(loc(".hx-map-totals strong")).to_have_text(["4 KiB","4 KiB"])
    expect(loc(".hx-geo-missing")).to_contain_text("曼谷")
    loc(".hx-geo-missing [data-do=geo-mark]").first.click()
    lab.button("edit-nodes","reserve")
    lab.field("latitude").evaluate("e=>e.closest('details').open=true")
    lab.field("latitude").fill("13.8")
    lab.field("longitude").fill("100.5")
    lab.submit()
    expect(loc("#sheet-title")).to_have_text("变更预览")
    lab.submit()
    expect(loc(".hx-geo-missing")).to_have_count(0)
    lab.button("geo-clear")
    lab.button("geo-home")
    lab.page.wait_for_function("()=>document.getElementById('geo-earth')?.width>300")
    check_layout(lab.page)
    lab.shot("route-earth")
    lab.page.set_viewport_size({"width":355,"height":790})
    check_layout(lab.page)
    # Full-document screenshots duplicate the sticky toolbar on some engines.
    expect(loc("#geo-earth")).to_be_visible()
    loc("#geo-earth").evaluate("el=>el.scrollIntoView({block:'center',behavior:'instant'})")
    if lab.out and lab.engine == "chromium":
        lab.page.evaluate("()=>new Promise(done=>requestAnimationFrame(()=>requestAnimationFrame(()=>requestAnimationFrame(done))))")
        lab.page.wait_for_timeout(300)
        lab.page.screenshot(path=lab.out/"route-mobile.png", animations="disabled")
        loc("#geo-title").evaluate("el=>el.scrollIntoView({block:'center',behavior:'instant'})")
        lab.page.screenshot(path=lab.out/"route-mobile-detail.png", animations="disabled")
    lab.page.set_viewport_size({"width":1340,"height":900})

    def change(number):
        lab.button("edit-services","main")
        lab.field("port").fill(str(number))
        lab.submit()
        expect(loc("#sheet-title")).to_have_text("变更预览")
    change(new)
    other=lab.call()["catalog"]
    other["services"][1]["name"]="其他管理员调整"
    lab.commit(other)
    lab.submit()
    expect(loc("#sheet-error")).to_be_visible()
    assert roundtrip((LOOP,fr),socket.SOCK_STREAM)
    lab.button("close")
    lab.button("refresh")
    with socket.socket() as sock:
        sock.bind((LOOP,busy))
        sock.listen()
        change(busy)
        lab.submit()
        expect(loc(".job-result[data-state=failed]")).to_be_visible(timeout=28000)
        assert roundtrip((LOOP,fr),socket.SOCK_DGRAM)
        lab.shot("route-rollback")
    change(new)
    lab.submit()
    expect(loc(".job-result[data-state=succeeded]")).to_be_visible(timeout=28000)
    expect(loc("#geo-title")).to_have_text("华南 · 悉尼")
    assert urlsplit(lab.page.url).fragment=="map"
    for typ in (socket.SOCK_STREAM,socket.SOCK_DGRAM):
        roundtrip((LOOP,new),typ)
        roundtrip((LOOP,second),typ)
    for role in ("observer","custom","auditor"):
        page=lab.new_page(390)
        act={"username":"staff-"+role,"password":secrets.token_urlsafe(24)}
        lab.call("staff",{**act,"role":role,"mfa":False,**({"permissions":["routes.read"]} if role=="custom" else {})})
        lab.call("login",act,page=page)
        page.goto(lab.origin+"/admin#map")
        if role=="auditor":
            expect(page.locator("#geo-content")).to_have_count(0)
            expect(page.locator(".feature-groups")).to_be_visible()
            continue
        page.locator(".hx-geo-row").first.click()
        expect(page.locator(".hx-map-details [data-do=edit-services]")).to_have_count(0)
        expect(page.locator("#geo-sort")).to_have_count(int(role=="observer"))
        expect(page.locator(".hx-map-totals")).to_have_count(int(role=="observer"))
        check_layout(page)
        lab.call("plans",{},403,page=page)
    lab.evidence("d08",{"nodes":6,"branches":4,"rule_port_changed":True,"shared_exit":True,"tcp_udp":True,
                         "conflict":True,"bind_rollback":True,"other_rule_active":True,"initial_rx_tx":[4096,4096],
                         "restricted":["observer","custom","auditor"],"simulated":measure(lab)})


if __name__=="__main__":
    run(exercise)
