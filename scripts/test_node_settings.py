#!/usr/bin/env python3
"""Two genuine loopback Nodes, a disposable controller and no external services."""
import socket
import time

from playwright.sync_api import expect
from isolated_next import LOOP, eventually, port, roundtrip, run


def exercise(lab):
    ports = set()
    while len(ports) < 5:
        ports.add(port())
    entry, second, temp, fixed, replacement = sorted(ports)
    node_rows = [dict(id=k, name=name, address=LOOP, bind=LOOP, egress_ip=LOOP, pool=str(p))
                 for k, name, p in [('first', '甲', entry), ('second', '乙', second)]]
    lab.commit(dict(nodes=node_rows))
    lab.node("first")
    lab.node("second", HOPAXIS_OBSERVE_PORT=str(fixed), HOPAXIS_OBSERVE_TRACE="off")
    lab.ready("node-settings-v1")

    def state(node_id="first"):
        return lab.call("node-settings/"+node_id)

    def row(node_id="first"):
        return next(x for x in lab.call()["nodes"] if x["id"] == node_id)

    def save(value=None, node_id="first", action="save", result="applied"):
        view=state(node_id)
        payload=dict(review=view["review"], action=action, confirm=True, password=lab.secret)
        if value is not None:
            payload["value"]=value
        change=lab.call("node-settings/"+node_id,payload)
        assert change["revision"] == view["revision"]+1 and change["state"] == "pending"
        fresh=eventually(lambda: (x if (x:=state(node_id))["state"] != "pending" else None),
                         "node settings "+node_id+" "+action)
        assert fresh["state"]==result and fresh["revision"]==change["revision"], fresh
        return fresh

    target = lab.echo()
    config=dict(probe_port=temp, no_trace=True, wg_peers=["192.0.2.30","2001:db8::/48"],
                ingress=["tcp/"+str(entry), "udp/"+str(entry)], no_sources=True, no_kernel_sources=True,
                transports=[dict(name="local", target="example.test:443", local=target, protocol="both", health="tcp")])
    assert state()["state"]=="default"
    accepted=save(config)
    assert accepted["applied"]==config
    eventually(lambda: row()["resources"]["probe_port"] == temp and "external" in row()["drivers"],
               "confirmed port and transport")
    assert row("second")["resources"]["probe_port"]==fixed
    result=save(dict(probe_port=replacement),"second",result="rejected")
    assert result["confirmed"]==0 and row("second")["resources"]["probe_port"]==fixed
    assert save(None,"second","withdraw")["applied"]=={}
    print("PASS primary settings applied, second local port ceiling and withdrawal",flush=True)
    lab.node("first")
    lab.ready("node-settings-v1")
    eventually(lambda: row()["resources"]["probe_port"]==temp and "external" in row()["drivers"],
               "restart settings")
    tpl=dict(id="external",name="授权回环",driver="external",external_profile="local",protocol="both",
             allow=[LOOP+"/32"],paths=[dict(entry="first")])
    service=dict(id="test",name="本机受管服务",template_id="external",target="example.test:443",port=entry)
    lab.commit(dict(nodes=node_rows,templates=[tpl],services=[service]))
    for protocol in (socket.SOCK_STREAM,socket.SOCK_DGRAM):
        roundtrip((LOOP,entry),protocol)
    refused=save(action="reset",result="rejected")
    assert refused["applied"]==config
    roundtrip((LOOP,entry),socket.SOCK_STREAM)
    print("PASS restart, approved external TCP/UDP loopback and in-use binding guard",flush=True)
    lab.commit(dict(nodes=node_rows))
    assert save(action="reset")["applied"]=={}
    eventually(lambda: row()["resources"].get("probe_port")!=temp and "external" not in row()["drivers"],"defaults")
    print("PASS non-destructive reset after listener removal",flush=True)

    if BROWSER:
        lab.visit("features")
        loc=lab.loc
        lab.button("node-settings")
        loc('[name=settings_node]').select_option('first')
        lab.submit()
        expect(loc("#node-settings")).to_contain_text('甲')
        loc('[name=probe_mode]').select_option('fixed')
        loc('[name=probe_port]').fill(str(replacement))
        loc('#node-settings summary').nth(2).click()
        loc('[name=no_sources]').check()
        loc('#node-settings summary').nth(3).click()
        add=loc('[data-node-setting=add]')
        add.click()
        loc('[name^=service_name_]').fill('web')
        loc('[name^=target_]').fill('example.test:443')
        loc('[name^=local_]').fill(target)
        loc('[name^=health_]').check()
        loc('[name^=protocol_]').select_option('udp')
        expect(loc('[name^=health_]')).to_have_count(0)
        loc('[name^=protocol_]').select_option('both')
        expect(loc('[name^=health_]')).not_to_be_checked()
        for width in (390,320):
            lab.page.set_viewport_size(dict(width=width,height=740))
            assert loc('#sheet .sheet-body').evaluate('e=>e.scrollWidth <= e.clientWidth+1')
        lab.shot('settings-service')
        loc('[data-node-setting=remove]').click()
        expect(loc('[data-transport]')).to_have_count(0)
        lab.submit()
        expect(loc('#sheet-title')).to_have_text('核对节点参数')
        expect(loc('#sheet')).to_contain_text(str(replacement))
        loc('[data-do=back]').last.click()
        expect(loc('[name=probe_port]')).to_have_value(str(replacement))
        expect(loc('[name=no_sources]')).to_be_checked()
        lab.submit()
        assert loc('#sheet [name=password]').count() == 0
        loc('#sheet [name=confirm]').check()
        lab.submit()
        expect(loc('#node-settings-receipt')).to_contain_text('节点已确认',timeout=24000)
        assert state()["applied"]==dict(probe_port=replacement,no_sources=True)
        lab.shot("settings-receipt")
        lab.button("close")
        loc('#ability-scope').select_option('second')
        lab.button('node-settings','second')
        expect(loc('#node-settings')).to_contain_text('乙')
        lab.button("close")
        lab.page.evaluate("async ()=>(await import('/assets/i18n.js')).setLanguage('en')")
        loc('[data-section=nodes]').click()
        loc('#ability-scope').select_option('first')
        lab.button('node-settings','first')
        expect(loc('#node-settings')).to_contain_text('Confirmed revision')
        expect(loc('#node-settings')).to_contain_text('Measurement port')
        expect(loc('[name=probe_port]')).to_have_value(str(replacement))
        assert loc('#sheet .sheet-body').evaluate('e=>e.scrollWidth <= e.clientWidth+1')
        lab.button("close")
        lab.visit("external-services")
        loc('#external-services [data-configure=host]').first.click()
        expect(loc('[name=host_group]')).to_have_value('source')
        lab.button("close")
        print("PASS",lab.engine,"preview, back, authorization, receipt and effective settings",flush=True)


if __name__=="__main__":
    import sys
    BROWSER="--backend-only" not in sys.argv
    if not BROWSER:
        sys.argv.remove("--backend-only")
    run(exercise,{"HOPAXIS_AUTO_CHECK":"0","HOPAXIS_MIRROR_ONLY":"1"})
