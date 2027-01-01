#!/usr/bin/env python3
"""U09. Real managed-rule limits and local expiry during a controller outage.

The client, Node, control plane and both echoes run in one disposable lab.
The unrelated customer's live rule is the control for every negative check.
"""
from datetime import datetime, timezone, timedelta
import hashlib
import json
import time

from playwright.sync_api import expect

from test_health_probes import browsers, click, submit, parse_options
import test_selfservice_next as lab
from test_selfservice_upgrade import BASE, NEW, completed, monitor, snapshot, start_controller, stop, uid, users


DENY = r"""
const protocol=process.argv[1], timeout=setTimeout(()=>{console.log('timeout');process.exit(0)},1800)
function denied(){clearTimeout(timeout);console.log('denied');process.exit(0)}
function received(b){if(b.length)process.exit(7)}
if(protocol==='tcp'){
  const client=require('node:net').createConnection(20001,'127.0.0.1',()=>{
    const body=Buffer.alloc(32768);body.write('CHECK:0123456789abcdef0123456789abcdef');client.write(body)
  })
  client.on('error',denied);client.on('data',received);client.on('end',denied)
}else{
  const client=require('node:dgram').createSocket('udp4')
  client.on('error',denied);client.on('message',received);client.send('test',20001,'127.0.0.1')
}
"""


def run(args):
    proof = {"passed": False, "browser": args.browser, "binary": hashlib.sha256(args.binary.read_bytes()).hexdigest(),
             "echoes": [], "after_expiry": {}}
    args.capture = "managed-"
    out = args.work/(args.capture+args.browser)
    args.restartable = True
    with lab.isolated(args) as (ctl, block, admin, client, port, password):
        (alice, own, auth), (bob, other, auth2) = lab.prepare(ctl, admin, client)
        grant = dict(limit=2, first=20001, last=20019, destination_mode="custom", manual=True, auto=True,
                     templates=[dict(id="private-template", label="独立授权")], protocols=["both"],
                     address_mode="allow", addresses=[block+"3", block+"4"], target_ports="443,8443")
        for who in (own, other):
            admin("selfservice", snapshot(who, "grant", grant=grant))
        other(BASE, snapshot(other, "create", name="对照服务", template=other(BASE)["grant"]["templates"][0]["id"],
                             source="manual", protocol="both", port=20002, destination_mode="custom",
                             target_host=block+"4", target_port=443, key=uid()))
        lab.wait(lambda: completed(other), "independent control rule")
        origin = f"https://127.0.0.1:{port}"

        def login_user(page):
            page.goto(origin+"/portal", wait_until="networkidle")
            if not page.locator("#portal-login").count():
                page.reload(wait_until="networkidle")
            for field in ("email", "password"):
                page.locator(f"#portal-login [name={field}]").fill(auth[field])
            page.locator("#portal-login [type=submit]").click()
            page.locator("[data-do=tab][data-id=selfservice]").click()

        def operator(panel):
            panel.goto(origin+"/admin#selfservice", wait_until="networkidle")
            select = panel.locator("#self-admin [name=self-account]")
            if select.input_value() != alice:
                select.select_option(alice)
            expect(panel.locator("#self-admin [name=self-account]")).to_have_value(alice)

        with browsers(args, origin, password) as (panel, page, picture):
            operator(panel)
            user = page()
            login_user(user)
            click(panel, "self-admin-create")
            modal = panel.locator("#sheet")
            modal.locator("[name=name]").fill("代建服务")
            modal.locator("[name=target_host]:visible").fill(block+"3")
            modal.locator("[name=target_port]:visible").fill("8443")
            modal.locator("details summary").click()
            for field, value in dict(up=5, down=3, ips=3, connections=8, quota=2**24, multiplier=1500, day=7).items():
                modal.locator(f"[name=managed_{field}]").fill(str(value))
            modal.locator("[name=managed_direction]").select_option("upload")
            modal.locator("[name=managed_reset]").select_option("monthly")
            expires = datetime.now(timezone.utc)+timedelta(seconds=35)
            modal.locator("[name=managed_until]").fill(expires.isoformat(timespec="seconds"))
            picture(panel, "limits")
            submit(panel)
            rule, = lab.wait(lambda: completed(own), "confirmed managed rule")["rules"]
            assert rule["readonly"] and "managed" not in rule and rule["port"] == 20001
            assert rule["limits"]["max_ips"] == 3 and rule["limits"]["max_connections"] == 8
            assert [rule["up"], rule["down"]] == [5,3]
            service = rule["id"]
            for op in ("start","restart","stop","delete","copy","update"):
                own(BASE, snapshot(own, op, id=service, key=uid()), want=403)
            other("portal/service-live", dict(services=[service]), want=404)
            lab.wait(lambda: monitor(own, service), "authorized sample")
            for proto in ("tcp", "udp"):
                proof["echoes"].append(lab.echo(ctl, 20001, proto, "A:8443"))
            def charged():
                row = own(BASE)["rules"][0]
                q = row["rule_usage"]
                if q["consumed"] and row["raw_usage"]["rx"]:
                    return row
            row = lab.wait(charged, "weighted usage", 22)
            quota, raw = row["rule_usage"], row["raw_usage"]
            assert raw["rx"] == 32800 and quota["consumed"] == raw["rx"] * 1500 // 1000
            assert quota["remaining"] == 2**24-quota["consumed"]
            proof["charge"] = dict(raw=raw, bytes=quota["consumed"], remaining=quota["remaining"])
            click(user, "self-refresh")
            expect(user.locator(".self-rule")).to_contain_text("管理员代建")
            expect(user.locator(".self-rule [data-do=self-edit]")).to_have_count(0)
            expect(user.locator(".self-rule [data-do=self-delete]")).to_have_count(0)
            user.set_viewport_size({"width":390, "height":844})
            user.locator(".self-rule").evaluate("el=>el.scrollIntoView({block:'center'})")
            picture(user, "read-only")
            print("PASS administrator form and read-only portal, 32,800 upload bytes charged at 1.5x", flush=True)
        stop(ctl, NEW, "controller", "/tmp/controller")
        assert time.time() + 2 < expires.timestamp()
        proof["echoes"].append(lab.echo(ctl, 20001, "tcp", "A:8443"))
        proof["echoes"].append(lab.echo(ctl, 20002, "udp", "B:443"))
        time.sleep(max(0, expires.timestamp()+.5-time.time()))
        for protocol in ("tcp","udp"):
            result = lab.docker("exec", ctl, "node", "-e", DENY, protocol)
            assert result in ("denied","timeout")
            proof["after_expiry"][protocol] = result
            proof["echoes"].append(lab.echo(ctl, 20002, protocol, "B:443"))
        print("PASS local expiry with controller down, unrelated account still forwards TCP and UDP", flush=True)
        admin = start_controller(ctl, NEW, client, password)
        (alice, own, _), (bob, other, _) = users(admin, client, {"alice":(alice,auth),"bob":(bob,auth2)})
        own("portal/service-live", dict(services=[service]), want=404)
        def retired():
            item = own(BASE)["rules"][0]
            if item["disabled"] and "expired" in item["reasons"] and not item.get("endpoints"):
                return item
        historical = lab.wait(retired, "expired listener retirement", 80)
        assert historical["rule_usage"]["consumed"] >= 49200 and not historical.get("live_allowed")
        proof["retired"] = historical["rule_usage"]["consumed"]
        args.request_log = "recovery-requests.json"
        with browsers(args, origin, password) as (panel, page, picture):
            operator(panel)
            click(panel, "self-admin-rule-edit")
            modal = panel.locator("#sheet")
            modal.locator("details summary").click()
            expect(modal.locator("[name=managed_multiplier]")).to_have_value("1500")
            expect(modal.locator("[name=managed_ips]")).to_have_value("3")
            modal.locator("[name=managed_until]").fill("")
            modal.locator("[name=managed_quota]").fill("0")
            submit(panel)
            changed, = lab.wait(lambda: completed(own), "operator update")["rules"]
            assert changed["readonly"] and changed["disabled"] and "admin" in changed["reasons"]
            assert "shared_quota" not in changed and "rule_usage" not in changed
            own(BASE, snapshot(own, "start", id=service, key=uid()), want=403)
            click(panel, "self-admin-rule-start")
            submit(panel)
            current, = lab.wait(lambda: completed(own), "operator restored rule")["rules"]
            assert current["readonly"] and not current["disabled"]
            own(BASE, snapshot(own, "delete", id=service, key=uid()), want=403)
            proof["echoes"].append(lab.echo(ctl, 20001, "tcp", "A:8443"))
            print("PASS recovered historical debit, clearing one limit leaves management and suspension intact")
        proof["passed"] = True
        (out/"results.json").write_text(json.dumps(proof, indent=2)+"\n")


if __name__ == "__main__":
    run(parse_options())
