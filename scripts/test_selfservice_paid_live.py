#!/usr/bin/env python3
"""U04/U10, C06 and T04 across one portal purchase, renewals and real forwarding.

Only a one-run, signed merchant simulation is used. Each end of the data
path is inside the same egress-free Docker network as the test controller.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import tempfile

from playwright.sync_api import expect, sync_playwright

from test_commerce_self_journey import callback, fixtures
import test_selfservice_next as lab
from test_selfservice_upgrade import BASE, completed, monitor, route, snapshot, uid, usage
from test_ui import launch


def run(args):
    out = args.work / ("paid-live-" + args.browser)
    out.mkdir(parents=True, exist_ok=True)
    proof = {"passed": False, "binary": hashlib.sha256(args.binary.read_bytes()).hexdigest(), "events": [],
             "merchant": "signed simulation", "browser": args.browser, "history": [], "samples": []}
    with tempfile.TemporaryDirectory(dir=args.work) as folder:
        base = Path(folder)
        args.commerce_assets = fixtures(base)
        with lab.isolated(args) as (ctl, block, admin, client, port, _):
            (alice, own, creds), (bob, other, _) = lab.prepare(ctl, admin, client)
            admin("payments/settings", dict(direct=True, min_cents=100, max_cents=10000, enabled=["alipay"]))
            grant = dict(limit=2, first=20000, last=20099, destination_mode="custom", manual=True, auto=True,
                         templates=[dict(id="private-template", label="自助双协议")], protocols=["both"],
                         address_mode="allow", addresses=[block+"3", block+"4"], target_ports="443,8443-8445")
            admin("selfservice", snapshot(other, "grant", grant=grant))
            catalog = admin("state")
            assert not catalog["catalog"].get("destinations")
            plan = dict(name="Verified online access", days=30, price=150, public=True, stock=1,
                        limits=dict(quota_bytes=2**27, reset="daily", direction="total"),
                        selfservice=dict(grant=grant, reserve=2))
            plan_id = admin("commerce/action", dict(action="offer", plan=plan, revision=catalog["revision"]))["id"]
            origin = f"https://127.0.0.1:{port}"

            def competing(port):
                payload = snapshot(other, "create", name="第二账户", template=other(BASE)["grant"]["templates"][0]["id"],
                                   source="manual", protocol="both", port=port, destination_mode="custom",
                                   target_host=block+"4", target_port=443, key=uid())
                other(BASE, dict(payload, preview=True), want=409)
                other(BASE, payload, want=409)
                assert not other(BASE)["rules"]

            def subscription():
                sub, = [s for s in admin("commerce/state")["subscriptions"] if s["account"] == alice]
                assert sub["plan"] == plan_id and sub["selfservice"]
                return sub

            def source():
                data = own(BASE)
                assert "private-template" not in str(data) and "sg-" not in str(data)
                src, = [s for s in data["sources"] if s["valid"]]
                assert src["reserved_first"] == 20001 and src["reserved_last"] == 20002
                return src["id"]

            def balance():
                return next(a["cents"] for a in admin("commerce/state")["accounts"] if a["id"] == alice)

            def settle(purchase, payer):
                result = payer("portal/action" if payer is own else "commerce/action", purchase)
                assert result["state"] in ("pending", "completed")
                def acknowledged():
                    state = admin("commerce/state")
                    order = next(o for o in state["orders"] if o["id"] == result["id"])
                    assert order["state"] != "failed"
                    return order if order["state"] == "completed" else None
                lab.wait(acknowledged, "subscription assignment", 65)
                again = payer("portal/action" if payer is own else "commerce/action", purchase)
                assert again["id"] == result["id"] and again["state"] == "completed"

            with sync_playwright() as pw:
                engine = launch(pw, args.browser)
                try:
                    p = engine.new_page(ignore_https_errors=True, locale="zh-CN", viewport={"width": 1210, "height": 920},
                                        service_workers="block", reduced_motion="reduce")
                    p.set_default_timeout(18000)
                    p.route("**/*", lambda request: request.continue_() if request.request.url.startswith(origin+"/")
                            else request.abort())
                    errors = []
                    requests = []
                    p.on("pageerror", lambda e: errors.append(str(e)[:80]))
                    def record(response):
                        path = response.url.split("?", 1)[0].removeprefix(origin)
                        if path in ("/api/v2/portal/selfservice", "/api/v2/portal/service-live",
                                    "/api/v2/portal/action", "/api/v2/portal/payments"):
                            requests.append([response.request.method, path, response.status])
                    p.on("response", record)
                    p.on("requestfailed", lambda req: print("failed local request", req.url.split("?",1)[0].removeprefix(origin)[:85], (req.failure or "")[:55]))
                    loc = p.locator

                    def submit():
                        expect(loc("body.busy")).to_have_count(0)
                        loc("#sheet [type=submit]").click()
                        expect(loc("body.busy")).to_have_count(0)
                        if loc("#sheet-error:visible").count():
                            raise AssertionError(loc("#sheet-error").inner_text()[:100])

                    def picture(name):
                        expect(loc("input[type=password]:visible")).to_have_count(0)
                        assert p.evaluate("document.documentElement.scrollWidth<=innerWidth+1"), name
                        p.screenshot(path=out/(name+".png"))

                    p.goto(origin+"/portal", wait_until="networkidle")
                    if not loc("#portal-login").count():
                        assert not errors, errors
                        print("Initial portal navigation pending, reloading local origin")
                        p.reload(wait_until="networkidle")
                        assert not errors, errors
                    for field in ("email", "password"):
                        loc(f"#portal-login [name={field}]").fill(creds[field])
                    loc("#portal-login [type=submit]").click()
                    loc("[data-do=tab][data-id=plans]").click()
                    expect(loc("#portal-plans")).to_contain_text("自助双协议")
                    loc(f'[data-do=buy][data-id="{plan_id}"]').click()
                    loc("[data-do=pay-plan]").click()
                    submit()
                    expect(loc(".pay-pricing")).to_contain_text("CNY 1.50")
                    picture("01-confirm")
                    submit()
                    row = loc(".pay-row").first
                    expect(row).to_contain_text("等待付款")
                    order = row.get_attribute("id").removeprefix("order-")
                    assert not admin("state")["catalog"].get("services")
                    assert not [s for s in own(BASE)["sources"] if s["valid"]]
                    competing(20001)
                    competing(20002)
                    callback(client, base, order)
                    original, entitlement = subscription(), source()
                    assert not [e for e in admin("commerce/state")["ledger"] if e["account"] == alice]
                    assert not admin("state")["catalog"].get("services")
                    competing(20002)
                    proof["payment"] = {"accepted_events": 2, "subscriptions": 1, "wallet_movements": 0,
                                        "reserved_ports": [20001, 20002], "competitor_rejected": True}
                    print("PASS reservation before and after duplicate signed payment, no placeholder or wallet debit")
                    p.goto(origin+"/portal", wait_until="networkidle")
                    loc("[data-do=tab][data-id=selfservice]").click()
                    expect(loc("#selfservice-portal")).to_contain_text("自助双协议")
                    traffic = admin("management-traffic")
                    assert any(n.get("stream") and n["mode"] == "pulse" for n in traffic["nodes"])
                    before_id = None
                    for i, (ip, host, target) in enumerate(((block+"3","A",8443), (block+"3","A",443), (block+"4","B",443))):
                        if i == 2:
                            traffic = admin("management-traffic")
                            admin("management-traffic", dict(action="override", nodes=["front"], revision=traffic["config"]["revision"],
                                                             policy=dict(mode="realtime", poll_only=True)))
                            lab.wait(lambda: not admin("management-traffic?node=front")["stream"], "poll only")
                            p.set_viewport_size({"width": 390, "height": 844})
                        if i == 0:
                            loc("[data-do=self-create]").click()
                            loc("#sheet [name=name]").fill("Purchased forwarding")
                        else:
                            loc("[data-do=self-edit]").first.click()
                        loc("#sheet [name=target_host]:visible").fill(ip)
                        loc("#sheet [name=target_port]:visible").fill(str(target))
                        submit()
                        expect(loc("#sheet")).to_be_hidden()
                        def applied():
                            state = completed(own)
                            if not state or not state["rules"]:
                                return None
                            rule, = state["rules"]
                            return rule if rule["target_port"] == target and rule["target_host"] == ip else None
                        rule = lab.wait(applied, "actual customer rule assignment")
                        service = rule["id"]
                        assert not before_id or before_id == service
                        before_id = service
                        assert rule["port"] == 20001 and rule["source"] == entitlement and source() == entitlement
                        assert route(admin, service)["port"] == 20001
                        other("portal/service-live", dict(services=[service]), want=404)
                        def quota():
                            return next((q for q in admin("shared-quotas?service="+service) if q["scope"] == "grant"), {})
                        lab.wait(lambda: quota().get("held", 0), "shared quota lease", 45)
                        sample = lab.wait(lambda: monitor(own, service), "live sample", 35)
                        prior = usage(admin, service)
                        for proto in ("tcp", "udp"):
                            proof["events"].append(lab.echo(ctl, 20001, proto, f"{host}:{target}"))
                        def changed():
                            current = monitor(own, service)
                            if (current and current["at"] > sample["at"] and
                                    current["rx"] + current["tx"] >= sample["rx"] + sample["tx"] + 32768):
                                return current
                        live = lab.wait(changed, "fresh live sample", 35)
                        proof["samples"].append({key: live[key] for key in ("at", "state", "rx", "tx")})
                        total = lab.wait(lambda: usage(admin, service) if usage(admin, service) >= prior+32768 else None,
                                         "settled payload", 65)
                        assert not proof["history"] or total > proof["history"][-1]
                        proof["history"].append(total)
                        expect(loc(".self-rule")).to_have_count(1)
                        live_text = loc(".self-rule [data-live-usage]")
                        expect(loc(".self-rule")).to_contain_text(f"{ip}:{target}")
                        expect(loc(".self-rule [data-do=self-edit]")).to_have_count(1)
                        live_text.evaluate("e=>e.parentNode.scrollIntoView({block:'center',behavior:'instant'})")
                        expect(live_text).to_contain_text("实时读数", timeout=28000)
                        picture(f"0{i+2}-live")
                        print("PASS", f"{host}:{target}", "stream" if i < 2 else "polling", "total", total)
                    q = lab.wait(lambda: quota() if quota().get("consumed", 0) >= proof["history"][-1] else None,
                                 "quota debit", 50)
                    assert q["quota"] == 2**27 and q["consumed"] == proof["history"][-1]
                    proof["quota"] = {key: q[key] for key in ("quota", "held", "consumed", "remaining")}
                    assert sum(r[1].endswith("/service-live") and r[2] == 200 for r in requests) >= 3
                    assert not errors, errors
                    (out/"requests.json").write_text(json.dumps(requests, indent=2)+"\n")
                finally:
                    engine.close()
            purchase = dict(action="purchase", account=alice, id=plan_id, subscription_version=original["version"], key=uid())
            own("portal/action", purchase, want=409)
            assert subscription() == original and balance() == 0
            admin("commerce/action", dict(action="adjust", account=alice, amount=500, key=uid(), text="本地测试余额"))
            settle(dict(purchase, key=uid()), own)
            renewal = subscription()
            assert balance() == 350 and renewal["expires"] > original["expires"] and renewal["service"] == original["service"]
            assert source() == entitlement and route(admin, service)["port"] == 20001
            proof["events"].append(lab.echo(ctl, 20001, "tcp", "B:443"))
            own(BASE, snapshot(own, "stop", id=service, key=uid()))
            paused_state = lab.wait(lambda: completed(own), "customer stop")
            paused_source = next(s for s in paused_state["sources"] if s["id"] == entitlement)
            assert paused_source["quota"]["consumed"] >= proof["history"][-1]
            assert paused_source["raw_usage"]["rx"]+paused_source["raw_usage"]["tx"] >= proof["history"][-1]
            proof["pause_observed"] = paused_source["quota"]["consumed"]
            settle(dict(purchase, action="gift", key=uid(), subscription_version=renewal["version"]), admin)
            gift = subscription()
            assert gift["expires"] > renewal["expires"] and gift["service"] == renewal["service"]
            assert balance() == 350 and source() == entitlement
            paused, = own(BASE)["rules"]
            assert paused["disabled"] and "user" in paused["reasons"]
            own(BASE, snapshot(own, "start", id=service, key=uid()))
            lab.wait(lambda: completed(own), "customer resume")
            proof["events"].append(lab.echo(ctl, 20001, "udp", "B:443"))
            assert usage(admin, service) >= proof["history"][-1]
            proof["orders"] = {"insufficient_rejected": True, "renewed_once": True, "gift_once": True,
                               "self_stop_preserved": True, "balance": balance()}
            print("PASS insufficient balance, idempotent renewal, extension gift, independent manual suspension")
            settle(dict(purchase, action="stop", key=uid(), subscription_version=gift["version"]), admin)
            old = own(BASE)["rules"][0]
            assert old["disabled"] and "subscription" in old["reasons"]
            own("portal/service-live", dict(services=[service]), want=404)
            assert not [s for s in own(BASE)["sources"] if s["valid"]]
            reclaim = snapshot(other, "create", name="重新分配", template=other(BASE)["grant"]["templates"][0]["id"],
                               source="manual", protocol="both", port=20001, destination_mode="custom",
                               target_host=block+"3", target_port=443, key=uid())
            next_id = other(BASE, reclaim)["id"]
            lab.wait(lambda: completed(other), "new owner")
            assert next_id != service and usage(admin, next_id) == 0
            proof["events"].append(lab.echo(ctl, 20001, "tcp", "A:443"))
            proof["released"] = {"old_service_suspended": True, "old_live_revoked": True, "new_usage_at_start": 0}
            print("PASS stop revokes live access, releases reserved ports, new owner starts at zero")
            proof["passed"] = True
            (out/"results.json").write_text(json.dumps(proof, indent=2)+"\n")


if __name__ == "__main__":
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True, type=Path)
    parser.add_argument("--work", type=Path, default=lab.ROOT / "bin/next-release/self")
    parser.add_argument("--browser", choices=("chromium", "webkit"), default="chromium")
    options = parser.parse_args()
    options.work = options.work.resolve()
    run(options)
