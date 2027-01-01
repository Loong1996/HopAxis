"""D03 integration with two private, temporary controllers on loopback.

Pass a binary built from the v2.2.0 baseline as --source-binary. Nothing
outside the temporary fixture is read other than the specified executables.
"""
import argparse
import base64
from contextlib import contextmanager
import hashlib
import http.client
import json
import os
from pathlib import Path
import secrets
import socket
import ssl
import subprocess
import tempfile
import time

from test_ui import launch, running, spare_port


class Session:
    def __init__(self, port, root):
        self.port = port
        self.origin = f"https://127.0.0.1:{port}"
        self.conn = http.client.HTTPSConnection("127.0.0.1", port, timeout=80,
                                              context=ssl.create_default_context(cafile=str(root)))
        self.cookie = ""

    def request(self, path, obj=None, expected=200, binary=False):
        headers = {"Content-Type": "application/json"}
        if self.cookie:
            headers["Cookie"] = self.cookie
        self.conn.request("POST" if obj is not None else "GET", "/api/v2/"+path,
                          json.dumps(obj).encode() if obj is not None else None, headers)
        response = self.conn.getresponse()
        payload = response.read()
        assert response.status == expected, (path, response.status)
        if response.getheader("set-cookie"):
            self.cookie = response.getheader("set-cookie").split(";")[0]
        return payload if binary else json.loads(payload) if payload else {}


@contextmanager
def controller(binary, directory):
    directory.mkdir(mode=0o700)
    admin = directory/"local-secret"
    admin.write_text(secrets.token_urlsafe(30))
    port = spare_port(socket.AF_INET)
    with running(binary, ["controller","--listen",f"127.0.0.1:{port}","--data",directory,
                          "--password-file",admin], HOPAXIS_UNATTENDED_SETUP="1"):
        ca = directory/"controller-ca.pem"
        until = time.monotonic()+20
        while True:
            try:
                session = Session(port,ca)
                session.request("login",{"password":admin.read_text()})
                break
            except (OSError,http.client.HTTPException):
                if time.monotonic() >= until:
                    raise AssertionError("isolated controller did not start")
                time.sleep(.1)
        try:
            session.pin = session.request("handoff")["fingerprint"]
            session.admin = admin
            yield session
        finally:
            session.conn.close()


def populate(session, cents, with_files=False):
    call = session.request
    state = call("state")
    host = {"id":"edge","name":"Existing edge","address":"127.0.0.1","pool":"24000-24099"}
    catalog = {"nodes":[host],"mappings":[],"templates":[],"services":[]}
    preview = call("plans",dict(catalog=catalog, revision=state["revision"]))
    applied = call("plans/"+preview["id"]+"/apply",{})
    assert applied["job"]["status"]=="succeeded"
    customer = dict(email="same@example.test", password=secrets.token_urlsafe(28))
    account = call("commerce/accounts",customer)["id"]
    call("commerce/action",dict(action="adjust",account=account,key=secrets.token_hex(20),
                                amount=cents,text="isolated funding"))
    if with_files:
        call("commerce/action",dict(action="settings",settings=dict(tickets=True)))
        call("commerce/tickets",dict(action="attachments",enabled=True))
        shopper = Session(session.port, session.admin.parent/"controller-ca.pem")
        shopper.request("portal/login",customer)
        shopper.request("portal/tickets",dict(action="create",account=account,subject="QA ownership",
                        key=secrets.token_hex(20),category="service",priority="normal",text="test message",
                        file=dict(name="baseline.txt",data=base64.b64encode(b"controlled fixture").decode())))
        shopper.conn.close()
    return account


def invoke(new_binary, target, work, arguments):
    out = work/("result-"+secrets.token_hex(8)+".json")
    params = [new_binary,*arguments,"--controller",target.origin,"--fingerprint",target.pin,
              "--password-file",target.admin,"--out",out]
    env = {k:v for k,v in os.environ.items() if not k.startswith('HOPAXIS_')}
    proc = subprocess.run(params,capture_output=True,env=env,timeout=180)
    if proc.returncode:
        # Never print a multipart body or an authorization header.
        raise AssertionError(("CLI rejected the fixture",proc.returncode,proc.stderr.decode(errors='replace')[-240:]))
    assert out.stat().st_mode & 0o077 == 0
    result=json.loads(out.read_text())
    assert not result.get("preview")
    return result


def cli_case(new,target,source,work,plain,sealed,secret):
    plain_sha = hashlib.sha256(plain.read_bytes()).hexdigest()
    def base(encrypted):
        return (["merge","--from",sealed,"--passphrase-file",secret] if encrypted else
                ["restore","--merge","--from",plain,"--allow-plaintext","--sha256",plain_sha])+[
                "--source-fingerprint",source.pin]
    first=invoke(new,target,work,base(False))
    assert first["status"]=="blocked"
    decisions=[]
    for item in first["conflicts"]:
        if item["kind"]=="account":
            action,value="separate","historical@example.test"
        else:
            assert item["kind"]=="node"
            action,value="reuse",item["target"]
        decisions.append(dict(key=item["key"],action=action,target=value,reason="QA copy accepted in isolated target"))
    choices=work/"decisions.json"
    choices.write_text(json.dumps(decisions))
    plan=invoke(new,target,work,base(False)+["--decisions",choices])
    assert plan["status"]=="review" and plan["balance_delta_cents"]=="12345"
    applied=invoke(new,target,work,base(False)+["--decisions",choices,"--confirm",plan["digest"]])
    assert applied["status"]=="applied",applied["status"]
    before = target.request("commerce/state")
    assert sorted(r["cents"] for r in before["accounts"])==[789,12345]
    assert len(before["tickets"])==1
    assert not next(r["enabled"] for r in before["accounts"] if r["email"]=="historical@example.test")
    encrypted=invoke(new,target,work,base(True))
    assert encrypted["origin"]["encrypted"] and encrypted["balance_delta_cents"]=="0"
    applied=invoke(new,target,work,base(True)+["--confirm",encrypted["digest"]])
    assert applied["counts"]["account"]["created"]==0
    again=invoke(new,target,work,base(True))
    done=invoke(new,target,work,base(True)+["--confirm",again["digest"]])
    assert done["status"]=="unchanged"
    after=target.request("commerce/state")
    assert before["accounts"]==after["accounts"] and before["ledger"]==after["ledger"]
    assert before["tickets"]==after["tickets"]
    assert hashlib.sha256(plain.read_bytes()).hexdigest()==plain_sha
    print("PASS baseline SQLite, encrypted archive, explicit account and node review, two repeats, unchanged balances, attachment ownership and source bytes",flush=True)
    incoming=dict(nodes=[dict(id="migration",name="Legacy",address="192.0.2.54",pool="20800-20820")],
                  services=[dict(id="old",name="Service",owner="legacy-old",template_id="template",target="192.0.2.55:8080",port=20801)],
                  templates=[dict(id="template",name="Template",driver="native",protocol="tcp",allow=["192.0.2.50"],paths=[dict(entry="migration")])])
    catalog=work/"catalog.json"
    catalog.write_text(json.dumps(incoming))
    convert=["migrate","--merge","--from",catalog,"--source","legacy-site"]
    preview=invoke(new,target,work,convert)
    assert preview["status"]=="review"
    catalog_receipt=invoke(new,target,work,convert+["--confirm",preview["digest"]])
    assert catalog_receipt["status"]=="applied"
    state=target.request("state")
    assert len(state["catalog"]["nodes"])==2 and state["catalog"]["services"][0]["disabled"]
    assert not state["plan"]["listeners"]
    print("PASS migrate --merge preserved the target and staged the legacy catalogue without activating a listener",flush=True)
    legacy=work/"legacy-offline"
    legacy.mkdir(mode=0o700)
    statefile=legacy/"state.json"
    statefile.write_text(json.dumps(dict(version=1,settings=dict(entry_host="192.0.2.72",firewall="nft",
        api_listen="127.0.0.1:8686",token="synthetic-stays-on-source"),
        rules=[dict(id="offline",enabled=True,listen_addr="0.0.0.0",listen_port=9001,remote_host="example.test",
                 remote_port=443,tcp=True,udp=False)],
        allows=[dict(id="x",kind="ip",value="198.51.100.12",enabled=True)])))
    original=statefile.read_bytes()
    convert=["migrate","--merge","--legacy-data",legacy,"--node","old-edge","--source","read-only-legacy"]
    preview=invoke(new,target,work,convert)
    assert preview["status"]=="review"
    applied=invoke(new,target,work,convert+["--confirm",preview["digest"]])
    assert applied["status"]=="applied" and statefile.read_bytes()==original
    current=target.request("state")
    assert len(current["catalog"]["services"])==2 and not current["plan"]["listeners"]
    assert all(x["disabled"] for x in current["catalog"]["services"])
    old_rule=next(x for x in current["catalog"]["services"] if x["port"]==9001)
    old_template=next(x for x in current["catalog"]["templates"] if x["id"]==old_rule["template_id"])
    assert old_template["allow"]==["198.51.100.12/32"]
    assert "synthetic-stays-on-source" not in json.dumps([preview,applied,current])
    print("PASS realmctl v0.12.0 data fixture, read-only local conversion, credentials omitted, ACL retained, all services disabled",flush=True)


def browser_case(opts, target, source, plain, sealed, secret):
    from playwright.sync_api import expect, sync_playwright

    before = hashlib.sha256(sealed.read_bytes()).digest()
    with sync_playwright() as playwright:
        browser = launch(playwright, opts.browser)
        try:
            context = browser.new_context(ignore_https_errors=True, reduced_motion="reduce",
                      color_scheme="dark" if opts.english else "light",
                      locale="zh-CN", viewport={"width":opts.width,"height":880})
            if opts.english:
                context.add_init_script("localStorage.setItem('hopaxis-language','en')")
            name,value=target.cookie.split("=",1)
            context.add_cookies([dict(name=name,value=value,url=target.origin+"/",secure=True,httpOnly=True,
                                      sameSite="Strict")])
            errors=[]
            uploads=[]
            def only_current(route):
                if route.request.url.startswith(target.origin+"/"):
                    if route.request.method=="POST" and "/merge/" in route.request.url:
                        uploads.append(route.request.url.split("/")[-1])
                    route.continue_()
                else:
                    errors.append("unexpected cross-origin request")
                    route.abort()
            context.route("**/*",only_current)
            page=context.new_page()
            page.on("pageerror",lambda error:errors.append(str(error)))
            page.on("console",lambda msg:errors.append("CSP violation") if "Content Security Policy" in msg.text else None)
            page.set_default_timeout(12000)
            loc=page.locator
            def check(label):
                layout=page.evaluate("""() => {
                  const doc=document.documentElement, dialog=document.querySelector('#sheet[open] .sheet-body')
                  return [doc.scrollWidth-innerWidth,dialog?dialog.scrollWidth-dialog.clientWidth:0]
                }""")
                assert max(layout)<=2,(label,layout)
                assert not errors,(label,errors)
                if opts.browser=="chromium" and not loc("#sheet [type=password]").count():
                    label=("en-" if opts.english else "")+label
                    page.screenshot(path=opts.work/f"merge-{opts.browser}-{opts.width}-{label}.png",caret="initial")

            def submit():
                loc('#sheet [type="submit"]').click()
                page.wait_for_selector("body:not(.busy)",state="attached",timeout=90000)
                if loc("#sheet-error:visible").count():
                    raise AssertionError(loc("#sheet-error").text_content())

            page.goto(target.origin+"/admin#merge-panel")
            loc("#merge-target dd").first.wait_for()
            if opts.english:
                expect(loc("main h1")).to_have_text("Merge data")
            check("start")
            loc('[data-do="merge-start"]').click()
            loc("#sheet [name=source_file]").set_input_files(plain)
            loc("#sheet [name=fingerprint]").fill(source.pin)
            loc("#sheet [name=passphrase]").fill(secret.read_text())
            check("upload")
            loc('#sheet [type="submit"]').click()
            loc("#sheet-error:visible").wait_for()
            assert not uploads,"plaintext bytes left the browser unexpectedly"
            loc("#sheet [name=source_file]").set_input_files(sealed)
            submit()
            rows=loc("#sheet .merge-conflict")
            assert rows.count()==2,(loc("#sheet-title").text_content(),rows.count())
            check("conflicts")
            account=rows.locator('xpath=self::*[@data-kind="account"]')
            assert "same@example.test" in account.inner_text()
            assert not account.locator('option[value=link]').count()
            account.locator('[name=decision]').select_option('separate')
            account.locator('[name=target]').fill("historical@example.test")
            node=rows.locator('xpath=self::*[@data-kind="node"]')
            node.locator('[name=decision]').select_option('reuse')
            node.locator('[name=target]').fill("edge")
            loc("#sheet [name=reason]").fill("Independent synthetic identity and node verification")
            submit()
            digest=loc("#sheet [data-merge-digest]").text_content()
            assert len(digest)==64
            assert "123.45" in loc(".merge-summary").inner_text()
            check("review")
            loc("#sheet [name=checked]").check()
            loc("#sheet [name=digest]").fill("xxxxxxxx")
            loc('#sheet [type="submit"]').click()
            loc("#sheet-error:visible").wait_for()
            assert not target.request("merge")["batches"]
            loc("#sheet [name=digest]").fill(digest[-8:])
            submit()
            expect(loc("#sheet-title")).to_have_text("Merge receipt" if opts.english else "增量合并回执")
            assert uploads==["preview","preview","apply"]
            assert not loc("#sheet [name=passphrase]").count()
            notes=loc("#sheet .merge-summary details").filter(has_text="Independent synthetic identity")
            assert notes.count()==1
            notes.locator("summary").click()
            assert "historical@example.test" in notes.inner_text()
            check("receipt")
            loc('#sheet [data-do=back]').click()
            loc('[data-do="merge-detail"]').first.click()
            loc("#sheet .merge-summary").wait_for()
            check("history")
            result=target.request("commerce/state")
            assert sorted(r["cents"] for r in result["accounts"])==[789,12345]
            new=next(item for item in result["accounts"] if item["email"]=="historical@example.test")
            assert not new["enabled"] and len(result["tickets"])==1
            assert len(target.request("merge")["batches"])==1
            assert hashlib.sha256(sealed.read_bytes()).digest()==before
            print("PASS",opts.browser,opts.width,"baseline encrypted source, manual account and node decisions, incorrect digest refused, approval, history and totals",flush=True)
            if opts.pages:
                loc('#sheet [data-do=back]').click()
                incoming=dict(nodes=[dict(id="catalog-edge",name="Catalog edge",address="192.0.2.64",pool="4100-4120")],
                    destinations=[dict(id=f"fixture-{n}",name=f"Destination {n}",target=f"192.0.2.67:{2400+n}") for n in range(504)])
                raw=json.dumps(incoming).encode()
                loc('[data-do="merge-start"]').click()
                loc('#sheet select[name=format]').select_option('catalog')
                loc('#sheet [name=source]').fill('device-archive')
                loc('#sheet [name=source_file]').set_input_files(dict(name='catalog.json',mimeType='application/json',buffer=raw))
                loc('#sheet [name=sha256]').fill(hashlib.sha256(raw).hexdigest())
                submit()
                def inspect_rows(label):
                    loc('#sheet details:has(.merge-page-box)>summary').click()
                    assert loc("#sheet .merge-map").count()==500
                    loc('#sheet [data-do=merge-page][data-id="2"]').click()
                    loc('#sheet [data-do=merge-page][data-id="1"]').wait_for(timeout=90000)
                    assert loc("#sheet .merge-map").count()==5
                    assert "fixture-503" in loc("#sheet .merge-page-box").text_content()
                    check(label)
                inspect_rows("catalog-preview")
                digest=loc("#sheet [data-merge-digest]").text_content()
                loc("#sheet [name=checked]").check()
                loc("#sheet [name=digest]").fill(digest[-8:])
                submit()
                inspect_rows("catalog-receipt")
                assert len(target.request("merge")["batches"])==2
                print("PASS 505 mappings kept the initial digest across both preview and receipt pages",flush=True)
        finally:
            browser.close()


def run(opts):
    opts.work.mkdir(mode=0o700,parents=True,exist_ok=True)
    with tempfile.TemporaryDirectory(dir=opts.work) as tmp:
        root=Path(tmp)
        with controller(opts.source_binary,root/"source") as source, controller(opts.binary,root/"target") as target:
            populate(source,12345,True)
            populate(target,789)
            secret=root/"backup-secret"
            secret.write_text(secrets.token_urlsafe(30))
            plain=root/"source.db"
            plain.write_bytes(source.request("backup",binary=True))
            sealed=root/"source.age"
            sealed.write_bytes(source.request("backup/encrypted",dict(passphrase=secret.read_text()),binary=True))
            assert sealed.read_bytes().startswith(b"age-encryption.org/")
            if opts.browser:
                browser_case(opts,target,source,plain,sealed,secret)
            else:
                cli_case(opts.binary,target,source,root,plain,sealed,secret)


if __name__=="__main__":
    os.umask(0o077)
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source-binary",type=Path,required=True)
    parser.add_argument("--binary",type=Path,required=True)
    parser.add_argument("--work",type=Path,default=Path("bin/next-release/commerce"))
    parser.add_argument("--browser",choices=["webkit","chromium"])
    parser.add_argument("--width",type=int,default=1360)
    parser.add_argument("--english",action="store_true",help="Exercise English labels in dark mode")
    parser.add_argument("--pages",action="store_true",help="Review 505 catalog mappings before and after commit")
    run(parser.parse_args())
