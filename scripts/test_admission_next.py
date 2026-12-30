#!/usr/bin/env python3
"""Integrated A02–A07/B01. Disposable real Nodes and UI, no host permissions."""
import secrets
import socket

from playwright.sync_api import expect
from isolated_next import LOOP, run, eventually, roundtrip
from test_ui import spare_port


def available(address, text=b"hopaxis-local-check"):
    try:
        with socket.create_connection(address, 1.5) as s:
            s.sendall(text)
            return s.makefile("rb").read(len(text)) == text
    except (ConnectionError, TimeoutError):
        return False


def reveal(loc):
    loc.evaluate("el=>{for(let p=el.parentElement;p;p=p.parentElement)if(p.tagName==='DETAILS')p.open=true}")
    return loc


def exercise(lab):
    port = spare_port(socket.AF_INET, socket.AF_INET6)
    spare = spare_port(socket.AF_INET, socket.AF_INET6)
    target = lab.echo()
    addrs = [(LOOP, port), ("::1", port)]
    catalog = {"nodes":[dict(id=key, name=name, address=ip, bind=ip, pool=f"{port},{spare}")
                        for key, name, ip in (("gz", "广州", LOOP), ("sz", "深圳", "::1"))]}
    lab.commit(catalog)
    for k in ("gz","sz"):
        lab.node(k)
    lab.ready("entry-admission-v1")
    catalog.update(entry_groups=[dict(id="south", name="华南双入口", nodes=["gz","sz"])],
                   templates=[dict(id="via", name="两端同时计量", driver="native", protocol="both",
                              meter=True, entry_group="south",group_path={},allow=[LOOP,"::1"])],
                   services=[dict(id="live", name="多入口服务", template_id="via",target=target,port=port),
                             dict(id="paused", name="人工暂停", template_id="via",target=target,
                                  port=spare,disabled=True)])
    lab.commit(catalog)
    loc=lab.loc
    def visit(page):
        # A fresh admin page must reconstruct the entire view from durable state.
        if lab.loc("#sheet[open]").count():
            lab.page.keyboard.press("Escape")
        lab.page.goto("about:blank")
        lab.page.goto(lab.origin+"/admin#"+page)
        expect(loc("body.busy")).to_have_count(0)

    def submit(times=1):
        for _ in range(times):
            lab.submit()
            if loc("#sheet-error:visible").count():
                raise AssertionError(loc("#sheet-error").inner_text())

    def done():
        expect(loc("#sheet[open]")).to_have_count(0)
        def applied():
            last=(lab.call()["jobs"] or [{}])[0]
            assert last.get("status") not in ("failed","rolling_back"),last
            return last.get("status")=="succeeded"
        eventually(applied,"node acknowledgement")
    def gates(stop,quota):
        def check():
            g=lab.call("entry-gates?id=south")
            return (g["stop"] is stop and all(m["status"]=="confirmed" for m in g["members"])
                    and {m["node"] for m in g["members"] if m["quota"]}==set(quota))
        eventually(check,"group and quota acknowledgements",50)

    visit("routes")
    lab.button("select-service","live")
    lab.button("edit-services","live")
    reveal(lab.field("shared_gib")).fill("1")
    lab.field("shared_direction").select_option("total")
    submit(2)
    done()
    for address in addrs:
        eventually(lambda:available(address),"first strict lease")
        roundtrip(address,socket.SOCK_DGRAM,1024)
    used=eventually(lambda:(r if (r:=lab.call("shared-quotas?service=live")) and r[0]["consumed"]>=4096 else None),
                   "confirmed budget",90)[0]
    assert used["held"]<=2**30 and len(used["entries"])==2,used
    visit("routes")
    lab.button("select-service","live")
    reveal(loc("[data-do=shared-budget]")).click()
    expect(loc("#sheet")).to_contain_text("1 GiB")
    lab.shot("shared")
    lab.page.keyboard.press("Escape")
    # The strict lease receipt and persisted traffic batch travel independently.
    def counted():
        read=lab.call("logical-usage?kind=entry&id=south")
        return read if read["total"]>=4096 and read["rows"][0]["entries"]==2 else None
    volume=eventually(counted,"durable traffic confirmation from both Nodes",85)
    print(lab.engine,"confirmed quota and ledger bytes",used["consumed"],volume["total"],flush=True)
    visit("logical-usage")
    loc("#rule-usage-options [name=kind]").select_option("entry")
    loc("#rule-usage-options [name=id]").select_option("south")
    lab.button("usage-lookup")
    expect(loc("#logical-results")).to_contain_text("多入口服务")
    expect(loc("#logical-results")).to_contain_text("2 个计量入口")
    lab.shot("logical-usage")
    removed=loc("#rule-usage-options [name=removed]")
    expect(removed).not_to_be_visible()
    loc("#rule-usage-options [name=history]").select_option("1")
    removed.fill("missing-group")
    lab.button("usage-lookup")
    expect(loc("#logical-results")).to_contain_text("暂无关联线路")
    removed.fill("south")
    lab.button("usage-lookup")
    expect(loc("#logical-results")).to_contain_text("2 个计量入口")
    loc("#rule-usage-options [name=history]").select_option("0")
    expect(removed).not_to_be_visible()
    expect(loc("#rule-usage-options [name=id]")).to_be_enabled()
    visit("resources")
    lab.button("edit-nodes","gz")
    for key in ["block_http","block_socks","block_tls"]:
        reveal(lab.field(key)).check()
    submit(2)
    done()
    sample=b"GET /local HTTP/1.1\r\nHost: local.test\r\n\r\n"
    assert not available(addrs[0],sample)
    assert available(addrs[0]) and available(addrs[1],sample)
    assert not available(addrs[0],b"\x05\x01\x00")
    visit("dispatch-quota")
    lab.button("dispatch-edit","gz")
    lab.field("enabled").check()
    lab.field("include_entries").check()
    lab.field("quota").fill("650")
    lab.field("threshold").fill("100")
    lab.field("cycle").select_option("daily")
    submit(2)
    expect(loc("#dispatch-quota")).to_contain_text("入口组与动态出口")

    def correction(amount):
        lab.button("dispatch-correct","gz")
        lab.field("amount").fill(str(amount))
        lab.field("reason").fill("隔离账期核对")
        lab.field("unit").select_option("1000000000")
        submit()
        expect(loc("#sheet")).to_contain_text(str(amount*10**9))
        lab.shot(f"correction-{amount}")
        submit()
        expect(loc("#sheet[open]")).to_have_count(0)
        return next(d for d in lab.call("dispatch-quota") if d["node"]=="gz")
    with socket.create_connection(addrs[0], 3) as c:
        c.sendall(b"start")
        assert c.recv(5)==b"start"
        before=correction(800)
        assert before["excluded"],before
        gates(False,["gz"])
        assert not available(addrs[0]) and available(addrs[1])
        c.sendall(b"open")
        assert c.recv(4)==b"open"
        visit("routes")
        lab.button("select-service","live")
        expect(loc(".service")).to_contain_text("入口达到调度阈值")
        expect(loc(".service [data-do=copy-address]")).to_have_count(1)
        visit("groups")
        lab.button("entry-gates","south")
        expect(loc("#sheet")).to_contain_text("1 条原已停用")
        submit(2)
        gates(True,["gz"])
        loc("#sheet [data-do=entry-gates]").click()
        expect(loc("body.busy")).to_have_count(0)
        expect(loc("#sheet")).to_contain_text("组已停用")
        lab.shot("gate-quota")
        try:
            c.sendall(b"lost")
            assert c.recv(4)==b""
        except ConnectionError:
            pass
        lab.page.keyboard.press("Escape")
    visit("routes")
    lab.button("select-service","live")
    expect(loc(".service")).to_contain_text("入口组已停用")
    expect(loc(".service")).to_contain_text("入口达到调度阈值")
    expect(loc(".service [data-do=copy-address]")).to_have_count(0)
    lab.shot("dual-reasons")
    lab.node("sz")
    lab.ready("entry-admission-v1")
    assert not any(available(a) for a in addrs)
    visit("groups")
    lab.button("entry-gates","south")
    submit(2)
    gates(False,["gz"])
    assert not available(addrs[0]) and available(addrs[1])
    visit("dispatch-quota")
    after=correction(600)
    assert not after["excluded"] and after["used"]>=600*10**9,after
    gates(False,[])
    assert all(available(a) for a in addrs)
    assert not any(available((host,spare)) for host,_ in addrs)
    assert lab.call()["catalog"]["services"][1]["disabled"]

    visit("host-protection")
    lab.button("power-dry")
    expect(loc("#sheet")).to_contain_text("仅预演")
    lab.page.keyboard.press("Escape")
    expect(loc("[data-do=power-arm]")).to_have_count(0)
    lab.button("guard-edit")
    expect(loc("#toast")).to_contain_text("请先")
    assert not lab.call("host-power?node=gz")["enabled"]
    visit("updates")
    lab.button("updates-compat")
    expect(loc("#sheet")).to_contain_text("协议过滤")
    expect(loc("#sheet")).to_contain_text("跨入口")
    lab.shot("rollback-checks")
    lab.page.keyboard.press("Escape")

    visit("commerce")
    lab.button("biz-new")
    lab.field("email").fill("admission@example.test")
    lab.field("password").fill(secrets.token_urlsafe(22))
    submit()
    expect(loc("#commerce")).to_contain_text("admission@example.test")
    visit("account-limits")
    lab.button("account-limit-edit")
    lab.field("enabled").check()
    lab.field("max_ips").fill("3")
    lab.field("max_connections").fill("5")
    submit(2)
    rule=lab.call("account-limits")[0]
    assert rule["enabled"] and rule["max_ips"]==3 and rule["max_connections"]==5
    for key in ("routes","logical-usage","host-protection","account-limits","dispatch-quota","groups"):
        lab.page.set_viewport_size({"width":320,"height":820})
        visit(key)
        expect(loc("main h1").first).to_be_visible()
        lab.page.wait_for_timeout(250)
        assert lab.page.evaluate("document.documentElement.scrollWidth<=innerWidth+1"),key
    lab.evidence("admission",dict(nodes=2,v4_v6=True, TCP_UDP=True, confirmed=used["consumed"],
        group_stops=True, simultaneous_reasons=True, initial_gb=800, corrected_gb=600,
        manual_disabled=True, old_connection_survived_quota=True, restarted=True,
        account_ips=3,account_connections=5, local_previews=True))


if __name__=="__main__":
    run(exercise)
