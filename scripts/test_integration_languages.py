#!/usr/bin/env python3
"""New control workflows in both languages. All services run on loopback."""
import re

from playwright.sync_api import expect
from isolated_next import LOOP, run, port, roundtrip
import socket


def exercise(lab):
    p,loc=lab.page,lab.loc
    alias="主机保护"
    policy={"HOPAXIS_ALLOW_MANAGED_WG":"1","HOPAXIS_MANAGED_WG_PEERS":LOOP}
    entry=port()
    target=lab.echo()
    catalog=dict(nodes=[
        dict(id="entry",name=alias,address=LOOP,bind=LOOP,pool=str(entry),
             location=dict(latitude=23.13,longitude=113.26)),
        dict(id="exit",name="我的服务",address=LOOP,bind=LOOP,pool=str(port()),
             location=dict(latitude=1.29,longitude=103.83))])
    lab.commit(catalog)
    lab.node("entry",**policy)
    lab.node("exit",**policy)
    lab.ready("wg-managed-v1")
    catalog.update(entry_groups=[dict(id="cn",name="公开首页",nodes=["entry"])],
                   templates=[dict(id="tpl",name="普通线路",protocol="both",driver="gost",
                          meter=True,entry_group="cn",group_path={"hops":["exit"]},allow=[LOOP])],
                   services=[dict(id="s",template_id="tpl",name="主机台账",target=target,port=entry)])
    lab.commit(catalog)
    assert roundtrip((LOOP,entry),socket.SOCK_STREAM)
    requests=[]
    p.on("request",lambda req:requests.append(req.url.split(lab.origin)[-1].split("?")[0]))
    def nav(key):
        p.goto("about:blank")
        p.goto(lab.origin+"/admin#"+key)
        expect(loc("main h1").first).to_be_visible()
    def lang(lang):
        p.evaluate("async l=>(await import('/assets/i18n.js')).setLanguage(l)",lang)
        expect(loc("html")).to_have_attribute("lang",lang)
    def palette(v):
        p.evaluate("async v=>(await import('/assets/i18n.js')).setTheme(v)",v)
        expect(loc("html")).to_have_attribute("data-dark",str(v=="dark").lower())
    pending=[]
    overflow=[]
    def inspect(tag):
        p.wait_for_timeout(90)
        seen=p.evaluate("""()=>{const root=document.querySelector('#sheet[open]')||document.querySelector('main')
          const nodes=document.createTreeWalker(root,NodeFilter.SHOW_TEXT)
          const left=[]
          while(nodes.nextNode()){
            const e=nodes.currentNode, p=e.parentElement
            if(!p?.getClientRects().length||p.closest('code,pre,[translate=no],[data-no-i18n],[data-i18n-skip]'))continue
            if(/[一-鿿]/u.test(e.data))left.push([p.tagName,e.data.trim().slice(0,110)])
          }
          return {left,overflow:[...document.querySelectorAll('html,main,dialog[open],.sheet-body,#geo-content,#site-draft,.guide-options,#notification-center,#support-area,#wg-preflight')]
            .filter(el=>el.clientWidth&&el.scrollWidth>el.clientWidth+2)
            .map(el=>[el.id||el.tagName,el.clientWidth,el.scrollWidth])}
          }""")
        if seen["left"]:
            pending.append((tag,seen["left"][:16]))
        if seen["overflow"]:
            overflow.append((tag,seen["overflow"]))
    def shot(tag):
        if lab.out:
            lab.out.mkdir(parents=True,exist_ok=True)
            p.screenshot(path=lab.out/(f"{tag}-{lab.engine}.png"),animations="disabled")

    checks=[
        ("logical-usage","线路用量","#logical-results"),
        ("host-protection","主机保护","[data-do=power-dry]"),
        ("managed-wg","WireGuard 专网","#managed-wg .empty"),
        ("stream-profiles","Nginx Stream","#stream-list .empty"),
        ("support-pack","诊断包","#support-area [data-do=support-preview]"),
        ("website","首页与导航","#site-editor h2"),
        ("bot-hub","私聊与助手权限","#bot-hub h2"),
        ("map","线路地图","#geo-sort"),
        ("dispatch-quota","节点调度额度","[data-do=dispatch-edit]"),
        ("notifications","通知与日报","[data-do=notice-panel]"),
        ("updates","更新中心","[data-do=updates-compat]"),
        ("assistant","AI 运维助手","[data-do=guide-open]"),
    ]
    nav("logical-usage")
    lang("en")
    palette("dark")
    for key,zh,selector in checks:
        p.set_viewport_size({"width":1360,"height":880})
        nav(key)
        expect(loc(selector).first).to_be_visible()
        expect(loc("main h1").first).not_to_contain_text(re.compile("[一-鿿]"))
        if key=="host-protection":
            expect(loc("[name=guard-node] option:checked")).to_have_text(alias)
        if key=="map":
            lab.button("map-mode","earth")
            lab.button("global-focus","s")
            expect(loc("#geo-title")).to_have_text("主机台账")
            shot("earth-night")
        inspect(key)
        if key=="notifications":
            for panel,sel in (("hosts","#bill-rows"),("daily","[data-do=ops-preview]")):
                lab.button("notice-panel",panel)
                expect(loc(sel)).to_be_visible()
                inspect(key+"."+panel)
        p.set_viewport_size({"width":320,"height":800})
        inspect(key+"-mobile")
        if key=="logical-usage":
            assert loc("#rule-usage-options [name=history]").evaluate("e=>e.getBoundingClientRect().height>=44")
            shot("usage-mobile")
        if key in {"bot-hub","host-protection","support-pack"}:shot(key)
        dialog={
            "website":"site-edit","bot-hub":"bot-edit","managed-wg":"wg-new","stream-profiles":"stream-new",
            "dispatch-quota":"dispatch-edit","host-protection":"power-dry","updates":"updates-compat",
            "notifications":"ops-settings"
        }.get(key)
        if dialog:
            lab.button(dialog)
            expect(loc("#sheet")).to_be_visible()
            if key=="website":
                lab.field("title").fill("主机台账")
                lab.button("site-add")
                lab.field("name").fill(alias)
            if key=="managed-wg":
                lab.field("wg-transport").select_option("mimic")
            inspect(key+".dialog")
            if key=="website":
                lang("zh-CN")
                expect(loc("#sheet-title")).to_have_text("编辑首页与导航")
                lang("en")
                expect(loc("#sheet-title")).to_have_text("Edit home and navigation")
                expect(lab.field("title")).to_have_value("主机台账")
                expect(lab.field("name")).to_have_value(alias)
            p.keyboard.press("Escape")
        lang("zh-CN")
        expect(loc("main h1").first).to_have_text(zh)
        lang("en")
    palette("light")
    nav("resources")
    expect(loc(".inventory")).to_contain_text(alias)
    assert not any(x.startswith("/api/v2/public/widgets") for x in requests)
    lab.evidence("languages",dict(pages=len(checks),themes=2,widths=[320,1360],reserved_names=True,
                     remaining=pending,overflow=overflow))
    assert not overflow,overflow
    assert not pending,pending


if __name__=="__main__":
    run(exercise, {"HOPAXIS_MIRROR_ONLY": "1"})
