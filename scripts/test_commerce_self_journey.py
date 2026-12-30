#!/usr/bin/env python3
"""C01 / C06 / U04: one real portal, controller, Linux Node and two echoes.

Only the private SMTP receiver and the merchant's signed event are fixtures.
No provider network requests, user contact, credential arguments or real funds.
"""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import tempfile
from urllib.parse import urlencode

from playwright.sync_api import expect, sync_playwright

import test_selfservice_next as lab
from test_ui import launch


INBOX = r"""
const fs=require('node:fs'),tls=require('node:tls'),net=require('node:net')
const context=tls.createSecureContext({key:fs.readFileSync('/commerce-qa/server.pem'),cert:fs.readFileSync('/commerce-qa/ca.pem')})
function smtp(s,secure){
  if(secure)s.setEncoding('utf8')
  s.setTimeout(15000,()=>s.destroy())
  s.on('error',()=>s.destroy())
  let buffer='',message='',body=false,mail=false
  function receive(chunk){
    buffer+=chunk
    if(buffer.length>16384)return s.destroy()
    for(;;){
      const at=buffer.indexOf('\r\n')
      if(at<0)return
      const line=buffer.slice(0,at);buffer=buffer.slice(at+2)
      if(body){
        if(line!=='.'){message+=line+'\n';continue}
        const match=message.match(/验证码 ([0-9]{8})/)
        if(mail&&match)fs.writeFileSync('/tmp/qa-inbox',match[1],{mode:0o600})
        s.write('250 Stored\r\n');body=false;continue
      }
      if(/^EHLO /.test(line)){
        s.write('250-qa.test\r\n'+(secure?'250 AUTH PLAIN\r\n':'250 STARTTLS\r\n'))
      }else if(line==='STARTTLS'&&!secure){
        s.removeListener('data',receive)
        s.write('220 Ready for TLS\r\n',()=>smtp(new tls.TLSSocket(s,{isServer:true,secureContext:context}),true))
        return
      }else if(secure&&line.startsWith('AUTH PLAIN ')){
        s.write('235 authenticated\r\n')
      }else if(secure&&line.startsWith('MAIL FROM:')){s.write('250 accepted\r\n')
      }else if(secure&&line.startsWith('RCPT TO:')){
        mail=line==='RCPT TO:<shopper@example.test>'
        s.write('250 accepted\r\n')
      }else if(secure&&line==='DATA'){body=true;message='';s.write('354 start\r\n')
      }else if(line==='QUIT'){s.end('221 bye\r\n')
      }else{s.end('503 unavailable\r\n')}
    }
  }
  s.on('data',receive)
}
net.createServer(s=>{smtp(s,false);s.write('220 qa mail receiver\r\n')}).listen(1465,'127.0.0.1',()=>{
  fs.writeFileSync('/tmp/qa-mail-ready','ok',{mode:0o600})
})
"""


def openssl(cwd, *args, payload=None):
    return subprocess.run(["openssl", *args], cwd=cwd, input=payload, capture_output=True,
                          check=True, timeout=30).stdout


def fixtures(base):
    public = base / "fixture"
    public.mkdir(mode=0o755)
    public.chmod(0o755)
    openssl(public, "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
            "-subj", "/CN=127.0.0.1", "-addext", "subjectAltName=IP:127.0.0.1",
            "-keyout", "server.pem", "-out", "ca.pem")
    for name in ("seller", "platform"):
        openssl(base, "genrsa", "-out", name + ".pem", "2048")
    gateway = dict(origin="https://checkout.invalid", channels={"alipay": {
        "merchant": "20881000", "app": "10001", "live": True,
        "private_pem": (base / "seller.pem").read_text(),
        "public_pem": openssl(base, "pkey", "-in", "platform.pem", "-pubout").decode()}})
    (public / "payment.json").write_text(json.dumps(gateway))
    # The host's parent directory is private. Only this test's unprivileged
    # Linux controller sees these throw-away assets through a read-only mount.
    for f in public.iterdir():
        f.chmod(0o444)
    return public


def callback(client, base, order):
    assert re.fullmatch(r"HA[0-9a-f]{28}", order)
    fields = dict(app_id="10001", seller_id="20881000", out_trade_no=order,
                  trade_no="fixture-" + secrets.token_hex(8), trade_status="TRADE_SUCCESS",
                  total_amount="1.50", notify_type="trade_status_sync")
    raw = "&".join(f"{key}={fields[key]}" for key in sorted(fields))
    sig = openssl(base, "dgst", "-sha256", "-sign", "platform.pem", payload=raw.encode())
    fields.update(sign_type="RSA2", sign=base64.b64encode(sig).decode())
    conn = client().__self__.conn
    for _ in range(2):
        conn.request("POST", "/api/v2/pay/hook/alipay", body=urlencode(fields).encode(),
                     headers={"Content-Type": "application/x-www-form-urlencoded"})
        response = conn.getresponse()
        assert response.status == 200 and response.read() == b"success", "signed receipt rejected"


def publish(ctl, block, admin, bonus=False):
    lab.docker("exec", "-d", ctl, "node", "-e", INBOX)
    lab.wait(lambda: lab.docker("exec", ctl, "sh", "-c", "test ! -s /tmp/qa-mail-ready || echo up"), "test inbox")
    destination = dict(kind="smtp", server="127.0.0.1:1465", user="sender@example.test",
                       recipient="operator@example.test", secret=secrets.token_urlsafe(22))
    admin("notifications", dict(channels=[dict(enabled=True, destination=destination)], threshold=90))
    admin("commerce/action", dict(action="settings", settings=dict(registration=True)))
    policy = admin("commerce/access")["policy"]
    policy.update(domains=["example.test"], require_email=True, recover_email=True)
    admin("commerce/access", dict(policy=policy))
    admin("payments/settings", dict(direct=True, min_cents=100, max_cents=10000, enabled=["alipay"]))
    catalog = admin("state")
    assert not catalog["catalog"].get("destinations")
    grant = dict(limit=2, first=20000, last=20099, destination_mode="custom", manual=True, auto=True,
                 templates=[dict(id="private-template", label="自助双协议")], protocols=["both"],
                 address_mode="allow", addresses=[block+"3", block+"4"], target_ports="443,8443-8445")
    plan = dict(name="Verified online access", days=30, price=150, public=True, stock=1,
                selfservice=dict(grant=grant, reserve=2))
    if bonus:
        plan["limits"] = dict(quota_bytes=65536, reset="daily")
    plan_id = admin("commerce/action", dict(action="offer", plan=plan, revision=catalog["revision"]))["id"]
    if bonus:
        admin("commerce/renewals",dict(plan=plan_id, checkin_validity="months", checkin_months=2,
                                      checkin_tiers=[dict(min_bytes=1024,max_bytes=2048,weight=0),
                                                     dict(min_bytes=1048576,max_bytes=1048576,weight=1)]))
    return plan_id



def run(args):
    evidence = {"passed": False, "browser": args.browser, "runtime": "Linux ARM64, private Docker network",
                "binary_sha256": hashlib.sha256(args.binary.read_bytes()).hexdigest(), "events": []}
    with tempfile.TemporaryDirectory(dir=args.work) as tmp:
        base = Path(tmp)
        args.commerce_assets = fixtures(base)
        with lab.isolated(args) as (ctl, block, admin, client, port, _):
            lab.prepare(ctl, admin, client)
            plan = publish(ctl, block, admin, args.bonus)
            origin = f"https://127.0.0.1:{port}"
            print("PASS isolated real mTLS Node and published entitlement, no fixed destinations", flush=True)
            with sync_playwright() as pw:
                browser = launch(pw, args.browser)
                try:
                    page = browser.new_page(ignore_https_errors=True, service_workers="block", locale="zh-CN",
                                            viewport={"width": 1180, "height": 860})
                    page.set_default_timeout(18000)
                    page.route("**/*", lambda r: r.continue_() if r.request.url.startswith(origin+"/") else r.abort())
                    errors = []
                    page.on("pageerror", lambda err: errors.append(str(err)[:80]))
                    loc = page.locator

                    def action(name):
                        expect(loc("body.busy")).to_have_count(0)
                        loc(f'[data-do="{name}"]:visible').first.click()

                    def confirm():
                        expect(loc("body.busy")).to_have_count(0)
                        loc("#sheet [type=submit]").click()
                        expect(loc("body.busy")).to_have_count(0)
                        assert not loc("#sheet-error:visible").count(), "confirmation failed"

                    def screenshot(name):
                        assert not loc("input[type=password]:visible").count()
                        assert page.evaluate("document.documentElement.scrollWidth<=innerWidth+1"), name
                        page.screenshot(path=str(args.work / (args.browser+"-journey-"+name+".png")), full_page=True)

                    page.goto(origin+"/portal", wait_until="networkidle")
                    action("switch")
                    form = loc("#portal-login")
                    creds = dict(email="shopper@example.test", password=secrets.token_urlsafe(20))
                    for key, value in creds.items():
                        form.locator(f"[name={key}]").fill(value)
                    action("access-code")
                    def mail():
                        value = lab.docker("exec", ctl, "sh", "-c",
                                           "if test -s /tmp/qa-inbox; then cat /tmp/qa-inbox; fi")
                        return value if re.fullmatch(r"[0-9]{8}", value) else None
                    code = lab.wait(mail, "private STARTTLS inbox", 18)
                    form.locator("[name=verification_code]").fill(code)
                    form.locator("[type=submit]").click()
                    expect(form.locator("h1")).to_contain_text("用户登录")
                    for key, value in creds.items():
                        form.locator(f"[name={key}]").fill(value)
                    form.locator("[type=submit]").click()
                    expect(loc(".portal-identity")).to_contain_text(creds["email"])
                    uid, = [a["id"] for a in admin("commerce/state")["accounts"] if a["email"] == creds["email"]]
                    evidence["registered_via_starttls"] = True
                    print("PASS verified customer email through isolated STARTTLS, actual browser login", flush=True)
                    loc('[data-do="tab"][data-id="plans"]').click()
                    expect(loc("#portal-plans")).to_contain_text("自助双协议")
                    loc(f'[data-do="buy"][data-id="{plan}"]').click()
                    action("pay-plan")
                    confirm()
                    expect(loc(".pay-pricing")).to_contain_text("CNY 1.50")
                    screenshot("checkout")
                    confirm()
                    row = loc(".pay-row").first
                    expect(row).to_contain_text("等待付款")
                    order = row.get_attribute("id").removeprefix("order-")
                    callback(client, base, order)
                    action_state = admin("commerce/state")
                    sub, = [s for s in action_state["subscriptions"] if s["account"] == uid]
                    assert sub["plan"] == plan and sub["selfservice"]
                    assert not [e for e in action_state["ledger"] if e["account"] == uid]
                    assert not admin("state")["catalog"].get("services")
                    evidence["receipts"] = {"signed_events": 2, "subscriptions": 1, "balance_movements": 0,
                                            "placeholder_services": 0}
                    print("PASS signed online purchase confirmed twice, one entitlement, no balance movement", flush=True)
                    page.goto(origin+"/portal", wait_until="networkidle")
                    if args.bonus:
                        loc('[data-do="tab"][data-id="renewals"]').click()
                        action("renewal-checkin")
                        confirm()
                        expect(loc("#checkin-history")).to_contain_text("1 MiB")
                        assert loc('[data-do=renewal-checkin]').count()==0
                        screenshot("bonus-claim")
                        evidence["grant_bytes"]=1048576
                    loc('[data-do="tab"][data-id="selfservice"]').click()
                    expect(loc("#selfservice-portal")).to_contain_text("自助双协议")
                    action("self-create")
                    editor = loc("#sheet")
                    editor.locator("[name=name]").fill("Purchased forwarding")
                    editor.locator("[name=target_host]:visible").fill(block+"3")
                    editor.locator("[name=target_port]:visible").fill("8443")
                    screenshot("target")
                    confirm()
                    expect(editor).to_be_hidden()
                    def rule(expected):
                        state = admin("selfservice?account="+uid)
                        assert state["status"] not in ("failed", "rolling_back"), "rule application rolled back"
                        if state["status"] != "succeeded" or len(state["rules"]) != 1:
                            return None
                        current = state["rules"][0]
                        return current if current["target_port"] == expected else None
                    initial = lab.wait(lambda: rule(8443), "authenticated original assignment")
                    assert initial["port"] == 20001
                    if args.bonus:
                        def pool():
                            state=admin("shared-quotas?service="+initial["id"])
                            return next((p for p in state if p["scope"]=="grant"), {})
                        lab.wait(lambda:pool().get("held",0)>=65536,"shared base lease",40)
                        assert pool()["quota"]==65536+1048576
                    for proto in ("tcp", "udp"):
                        evidence["events"].append(lab.echo(ctl, 20001, proto, "A:8443"))
                    def usage():
                        info = admin("selfservice?account="+uid)["rules"][0]["usage"]
                        return info["rx"] + info["tx"]
                    before = lab.wait(usage, "authenticated usage sample", 75)
                    evidence["before_bytes"] = before
                    if args.bonus:
                        lab.wait(lambda:pool().get("held",0)>65536,"new lease after demand",55)
                    expect(loc("#selfservice-portal .self-rule")).to_have_count(1)
                    action("self-edit")
                    editor.locator("[name=target_port]:visible").fill("443")
                    confirm()
                    final = lab.wait(lambda: rule(443), "authenticated replacement assignment")
                    assert final["port"] == initial["port"] and final["id"] == initial["id"]
                    assert usage() >= before, "changed target erased original usage"
                    for proto in ("tcp", "udp"):
                        evidence["events"].append(lab.echo(ctl, 20001, proto, "A:443"))
                    lab.wait(lambda: usage() > before, "new target usage", 75)
                    evidence["after_bytes"] = usage()
                    action("self-refresh")
                    expect(loc("#selfservice-portal")).to_contain_text(":443")
                    page.set_viewport_size({"width": 375, "height": 835})
                    expect(loc("#toast.visible")).to_have_count(0)
                    screenshot("mobile")
                    if args.bonus:
                        lab.wait(lambda:pool().get("consumed",0)>65536,"metered bonus consumption",65)
                        loc('[data-do="tab"][data-id="renewals"]').click()
                        expect(loc("#checkin-history")).to_contain_text("剩余赠量")
                        history=page.evaluate("async()=> (await (await fetch('/api/v2/portal/renewals')).json()).checkin_history")
                        assert len(history)==1 and history[0]["shared"] and history[0]["state"]=="completed"
                        actual=pool()
                        assert 0<history[0]["remaining"]<1048576
                        assert history[0]["remaining"]==actual["remaining"],(history[0]["remaining"],actual["remaining"])
                        evidence.update(shared_used=actual["consumed"],gift_remaining=history[0]["remaining"])
                        screenshot("bonus-debit")
                        print("PASS C14 signed-in daily claim, real shared base usage and bonus debit",evidence["shared_used"],evidence["gift_remaining"],flush=True)
                    assert not errors, errors
                    evidence.update(passed=True, unchanged_rule=True, unchanged_entry=True)
                    print("PASS browser changed destination port, real TCP and UDP echoes from 8443 and 443 at entry 20001", flush=True)
                finally:
                    browser.close()
    (args.work / (args.browser+"-journey.json")).write_text(json.dumps(evidence, ensure_ascii=False, indent=2)+"\n")


if __name__ == "__main__":
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--work", type=Path, default=lab.ROOT / "bin/next-release/commerce")
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--bonus", action="store_true", help="Check independent dated credit and real shared quota usage")
    parser.add_argument("--browser", choices=("chromium", "webkit"), default="webkit")
    opts = parser.parse_args()
    opts.work = opts.work.resolve()
    opts.work.mkdir(mode=0o700, parents=True, exist_ok=True)
    run(opts)
