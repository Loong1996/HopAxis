#!/usr/bin/env python3
"""Import disabled ny rules against a real loopback-only HTTPS controller."""
import argparse
import contextlib
import json
from pathlib import Path
import secrets
import socket
import tempfile
import time

from playwright.sync_api import expect, sync_playwright
from test_ui import launch, running, spare_port


def check_batch_limits(page, fixture):
    # Exercise the browser's draft builder, without sending a large test plan.
    results = page.evaluate("""async catalog => {
        const {buildBatch,exportPayload}=await import('/assets/batch-data.js')
        const cfg={op:'add',template:'a',state:'disabled',nyProtocol:'tcp',nyConfirm:'on',addFormat:'ny'}
        const row={listen_port:0,dest:'127.0.0.1:443'}
        const text=JSON.stringify(row)
        const services=Array.from({length:12000},(_,i)=>({
          id:'line-'+i,template_id:'a',port:0,disabled:true,target:row.dest
        }))
        const attempt=run=>{try{return run()} catch(e){return e.message}}
        const add=(n,options={})=>attempt(()=>buildBatch({...catalog,services:services.slice(0,n)},
          [],{...cfg,text,...options},new Map()).draft.services.length)
        return {
          allowed:add(11999),
          full:add(12000),
          insufficient:add(11999,{text:JSON.stringify([row,row])}),
          copy:attempt(()=>buildBatch({...catalog,services},[services[0]],{op:'copy'},new Map())),
          ny:add(0,{text:JSON.stringify(Array(5001).fill(row))}),
          txt:add(0,{addFormat:'regular',text:'1-5001 -> 127.0.0.1:443'}),
          json:add(0,{addFormat:'regular',text:JSON.stringify(services.slice(0,5001))}),
          protected:catalog.services.map(item=>[
            attempt(()=>exportPayload([item],'json',new Map())),
            attempt(()=>buildBatch(catalog,[{id:item.id}],{op:'delete'},new Map()))
          ])
        }
    }""", fixture["catalog"])
    assert results["allowed"] == 12000
    for key in ("full", "insufficient", "copy"):
        assert "12000" in results[key], key
    for key in ("ny", "txt", "json"):
        assert "5000" in results[key], key
    for label, messages in zip(("订阅线路", "自助线路", "按量线路"), results["protected"]):
        assert all(label in message for message in messages), messages


def verify(binary, engine, pw):
    with contextlib.ExitStack() as stack:
        root = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-ny-")))
        port = spare_port(socket.AF_INET)
        addr = f"127.0.0.1:{port}"
        url = "https://" + addr
        password = secrets.token_urlsafe(20)
        server = stack.enter_context(running(binary, ["controller", "--data", root, "--listen", addr],
                                             HOPAXIS_ADMIN_PASSWORD=password))
        browser = launch(pw, engine)
        stack.callback(browser.close)
        page = browser.new_page(ignore_https_errors=True, locale="zh-CN", reduced_motion="reduce")
        page.set_default_timeout(5000)
        errors, requests = [], []
        page.on("pageerror", lambda exc: errors.append(str(exc)))
        page.route("**/*", lambda route: route.continue_() if route.request.url.startswith(url+"/")
                   else route.abort())
        for _ in range(100):
            assert server.poll() is None
            try:
                with socket.create_connection(("127.0.0.1", port), timeout=.2):
                    break
            except OSError:
                time.sleep(.05)

        def api(path, body=None):
            response = page.request.fetch(url+"/api/v2/"+path, method="GET" if body is None else "POST", data=body)
            assert response.ok, response.text()
            return response.json()

        api("login", {"password": password})
        initial = {"id": "cs-reserved", "owner": "portal-test", "name": "订阅", "template_id": "a",
                   "target": "127.0.0.1:444", "port": 15001, "disabled": True}
        base = {"id": "a", "name": "测试", "driver": "native", "protocol": "tcp",
                "paths": [{"entry": "n"}], "allow": ["127.0.0.1"]}
        proxy = {"proxy_receive": True, "proxy_trusted": ["127.0.0.2"], "proxy_send": "v2"}
        managed = [initial, dict(initial, id="ss-test", owner="selfservice-test", name="自助", port=15009),
                   dict(initial, id="usage", owner="metered-test", name="按量", port=15010)]
        catalog = {"nodes": [{"id": "n", "address": "127.0.0.1", "pool": "15000-15010", "excluded": [15002]},
                             {"id": "ix", "address": "127.0.0.2", "pool": "15900-15910"}],
                   "templates": [base, dict(base, id="proxy", driver="gost", paths=[{"entry": "n", "hops": ["ix"]}],
                                            transport=proxy),
                                 dict(base, id="v1", transport={"proxy_send": "v1"}),
                                 dict(base, id="external", driver="realm"),
                                 dict(base, id="udp", protocol="udp")],
                   "services": [initial]}
        plan = api("plans", {"revision": 0, "catalog": catalog})
        assert api("plans/"+plan["id"]+"/apply", {})["job"]["status"] == "succeeded"
        page.on("request", lambda r: requests.append(r.post_data_json) if r.url.endswith("/api/v2/plans") else None)
        # Only the picker uses simulated ownership. Never create reserved IDs
        # through a plan or submit any part of this simulated catalog.
        fixture = api("state")
        fixture["catalog"]["services"] = managed
        page.route(url+"/api/v2/state", lambda route: route.fulfill(json=fixture), times=1)
        page.goto(url + "/admin")
        page.wait_for_load_state("networkidle")
        check_batch_limits(page, fixture)
        loc = page.locator

        def field(key):
            return loc(f'#batch [name="{key}"]')

        def submit():
            loc("#sheet button[type=submit]").click()
            expect(loc("body.busy")).to_have_count(0)

        def reject(reason):
            submit()
            expect(loc("#sheet-error")).to_contain_text(reason)

        loc('[data-do="batch"]:visible').first.click()
        expect(loc("#batch-rows [data-item]:disabled")).to_have_count(3)
        expect(loc('[data-batch="all"]')).to_be_disabled()
        for selector, text in [("[data-do=biz-subscriptions]", "订阅管理"),
                               ("[data-do=page][data-id=selfservice]", "自助转发"),
                               ("[data-do=page][data-id=metered]", "按流量计费")]:
            expect(loc("#batch-protected "+selector)).to_have_text(text)
        page.reload()
        page.wait_for_load_state("networkidle")
        loc('[data-do="batch"]:visible').first.click()
        expect(loc("#batch-rows [data-item]")).to_have_count(1)
        loc('[data-batch="add"]').click()
        field("state").select_option("enabled")
        field("addTemplate").select_option("a")
        row = {"name": "香港", "listen_port": 15000, "dest": ["hk.example.org:443", "[::1]:8443"],
               "dest_policy": "round", "speed_limit": 250000}
        raw = "\n".join(json.dumps(v, ensure_ascii=False) for v in [
            row, dict(row, name="重复"), {"listen_port": 0, "dest": ["[2001:db8::1]:443"]}])
        loc("#batch-file").set_input_files({"name": "rules.jsonl", "mimeType": "text/plain", "buffer": raw.encode()})
        expect(field("text")).to_have_value(raw)
        expect(field("addFormat")).to_have_value("ny")
        expect(field("state")).to_be_hidden()
        field("nyProtocol").select_option("udp")
        reject("协议")
        field("nyProtocol").select_option("tcp")
        reject("确认全部停用")
        for change, error in [
            ({"listen_port": 15100}, "端口池"), ({"listen_port": 15001}, "已占用"),
            ({"listen_port": 15002}, "已排除"), ({"listen_port": -1}, "listen_port"),
            ({"connection_limit": 1}, "connection_limit"), ({"id": "cs-reserved"}, "字段"),
            ({"disabled": False}, "字段"), ({"speed_limit": 125001}, "speed_limit"),
            ({"dest": ["ONE:01", "one.:1"]}, "重复"), ({"dest": ["[::1]:1", "[0::1]:1"]}, "重复"),
            ({"dest": ["one:1", "two:65536"]}, "第 2 个 dest"), ({"dest": []}, "1 至 11"),
            ({"dest": [f"one:{i+1}" for i in range(12)]}, "1 至 11"),
            ({"proxy_protocol": 3}, "proxy_protocol"), ({"proxy_protocol": 2}, "UDP PROXY"),
            ({"accept_proxy_protocol": True}, "accept_proxy_protocol"), ({"ip_limit": 1}, "ip_limit"),
            ({"dest_policy": "least_load"}, "dest_policy"), ({"dest_policy": ""}, "dest_policy"),
            ({"allow": ["0.0.0.0/0"]}, "字段"), ({"tls_sni": "host"}, "字段"),
        ]:
            field("text").fill(json.dumps(dict(row, **change)))
            field("nyConfirm").check()
            reject(error)
        for change in [{"dest": [row["dest"][0], "other.test:80"]}, {"dest_policy": "random"},
                       {"dest": row["dest"][::-1]}, {"speed_limit": 125000}]:
            field("text").fill(json.dumps([row, dict(row, **change)]))
            field("nyConfirm").check()
            reject("第 2 项")
        for template, protocol, change, error in [
            ("external", "tcp", {}, "native"),
            ("udp", "udp", {"proxy_protocol": 1}, "仅适用于 TCP"),
            ("proxy", "tcp", {}, "accept_proxy_protocol"),
            ("proxy", "tcp", {"accept_proxy_protocol": 1, "proxy_protocol": 1}, "proxy_protocol"),
            ("v1", "tcp", {}, "proxy_protocol"),
        ]:
            field("addTemplate").select_option(template)
            field("nyProtocol").select_option(protocol)
            field("text").fill(json.dumps(dict(row, **change)))
            field("nyConfirm").check()
            reject(error)
        field("addTemplate").select_option("a")
        expect(field("nyConfirm")).not_to_be_checked()
        field("text").fill(raw+"\n{")
        field("nyConfirm").check()
        reject("第 4 行")
        field("text").fill('{"listen_port":15001,"listen_port":15000,"dest":"example.org:443"}')
        field("nyConfirm").check()
        reject("重复字段")
        assert not requests
        field("text").fill(raw)
        field("nyConfirm").check()
        for width in [320, 390, 1220]:
            page.set_viewport_size({"width": width, "height": 780})
            assert page.evaluate("""() => {
              const b = document.querySelector('#sheet .sheet-body')
              return b.scrollWidth<=b.clientWidth+2
            }"""), width
        submit()
        expect(loc("#sheet-title")).to_have_text("变更预览")
        expect(loc(".batch-review>div")).to_have_count(2)
        expect(loc(".batch-review")).to_contain_text("2 Mbit/s")
        expect(loc(".batch-review")).to_contain_text("round_robin")
        expect(loc(".batch-review")).to_contain_text("[::1]:8443")
        expect(loc("#sheet")).to_contain_text("已合并 1 条")
        loc('#sheet [data-do=back]').click()
        expect(field("text")).to_have_value(raw)
        submit()
        submit()
        expect(loc("#sheet[open]")).to_have_count(0)
        assert requests and all(all(s["disabled"] for s in r["catalog"]["services"]) for r in requests)
        state = api("state")
        assert state["revision"] == 2 and not state["plan"]["listeners"] and not state["plan"]["routes"]
        items = state["catalog"]["services"]
        assert len(items) == 3 and all(s["disabled"] for s in items)
        assert items[0]["id"] == initial["id"] and items[0]["owner"] == initial["owner"]
        assert items[1]["name"] == "香港" and items[1]["up_mbps"] == items[1]["down_mbps"] == 2
        assert items[1]["targets"] == {"strategy": "round_robin", "addresses": row["dest"]}
        assert items[2]["port"] == 0 and items[2]["target"] == "[2001:db8::1]:443"

        for template, send, receive, strategy, count in [
            ("proxy", 3, 1, "ip_hash", 11), ("v1", 1, 0, "failover", 2), ("udp", 0, 0, "random", 2)
        ]:
            loc('[data-do="batch"]:visible').first.click()
            loc('[data-batch="add"]').click()
            field("addFormat").select_option("ny")
            field("addTemplate").select_option(template)
            field("nyProtocol").select_option("udp" if template == "udp" else "tcp")
            addresses = [f"127.0.0.1:{20000+i}" for i in range(count)]
            field("text").fill(json.dumps(dict(row, listen_port=0, dest=addresses, dest_policy=strategy,
                                               proxy_protocol=send, accept_proxy_protocol=receive)))
            field("nyConfirm").check()
            submit()
            expect(loc(".batch-review")).to_contain_text(addresses[-1])
            expect(loc(".batch-review")).to_contain_text(strategy)
            if receive:
                expect(loc("#sheet")).to_contain_text("可信代理 127.0.0.2")
                expect(loc("#sheet")).to_contain_text("PROXY 发送 v2")
            submit()
            expect(loc("#sheet[open]")).to_have_count(0)
            saved = api("state")
            assert saved["catalog"]["templates"] == state["catalog"]["templates"]
            assert saved["catalog"]["services"][:-1] == state["catalog"]["services"]
            item = saved["catalog"]["services"][-1]
            assert item["target"] == addresses[0] and item["template_id"] == template
            assert item["targets"] == {"strategy": strategy, "addresses": addresses}
            assert item["disabled"] and not saved["plan"]["listeners"] and not saved["plan"]["routes"]
            state = saved
        assert all(all(s["disabled"] for s in r["catalog"]["services"]) for r in requests)
        assert not errors, errors
        print(f"PASS {engine} ny targets, PROXY, ACL preservation, managed rows, limits, merge and disabled plans")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="both")
    opts = parser.parse_args()
    with sync_playwright() as playwright:
        for name in (["chromium", "webkit"] if opts.browser == "both" else [opts.browser]):
            verify(opts.binary.resolve(strict=True), name, playwright)
