#!/usr/bin/env python3
"""C11/C12 real two-entry plan revision, restart and compensation exercise.

Only the private, --internal Docker lab is used. Both temporary node processes
and the controller are in that new isolated container. No real payment is made.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import secrets
from playwright.sync_api import expect, sync_playwright
import test_selfservice_next as lab
from test_selfservice_egress import enroll
from test_selfservice_upgrade import stop, start_controller, usage, NEW
from test_ui import launch


def key():
    return secrets.token_hex(20)


def run(args):
    out=args.work/("plan-live-"+args.browser)
    out.mkdir(mode=0o700,parents=True,exist_ok=True)
    evidence={"passed":False,"binary_sha256":hashlib.sha256(args.binary.read_bytes()).hexdigest(),
              "browser":args.browser,"environment":"two Linux mTLS Node processes, Docker internal network",
              "events":[],"order_states":[],"actual_bytes":[]}
    args.restartable=True
    with lab.isolated(args) as (ctl,block,admin,client,port,password):
        (user,buyer,credentials),(second,other,other_credentials)=lab.prepare(ctl,admin,client)
        first=admin("state")
        fingerprint=first["fingerprint"]
        catalog=first["catalog"]
        catalog["nodes"].append(dict(id="second",name="Independent entry",address="127.0.0.2",
                                     bind="127.0.0.2",pool="20001-20099"))
        fixed=next(t for t in catalog["templates"] if t["id"]=="private-template")
        fixed["paths"].append(dict(entry="second"))
        catalog["destinations"]=[dict(id="echo",name="Approved echo",target=block+"3:8443")]
        staged=admin("plans",dict(revision=first["revision"],catalog=catalog))
        assert admin("plans/"+staged["id"]+"/apply",{})["job"]["status"]=="succeeded"
        enroll(ctl,admin,"second",False)
        lab.wait(lambda:all(n["online"] for n in admin("state")["nodes"]),"both nodes enrolled")
        admin("commerce/action",dict(action="adjust",account=user,amount=700,key=key(),text="Test credit"))
        product=dict(name="Fixed dual entry",template="private-template",destination="echo",days=7,price=150,
                     public=True,stock=1,limits=dict(quota_bytes=2**27,direction="total",reset="daily"),up=8,down=8)
        plan=admin("commerce/action",dict(action="offer",plan=product,revision=admin("state")["revision"]))["id"]
        action=dict(action="purchase",account=user,id=plan,key=key(),subscription_version="0")
        purchase=buyer("portal/action",action)
        def order_ok():
            orders=admin("commerce/state")["orders"]
            row=next(o for o in orders if o["id"]==purchase["id"])
            assert row["state"]!="failed"
            return row["state"]=="completed"
        lab.wait(order_ok,"real initial purchase",65)
        assert buyer("portal/action",action)["id"]==purchase["id"]
        def sub():
            return next(v for v in admin('commerce/state')['subscriptions'] if v["account"]==user and v["plan"]==plan)
        expiry=sub()["expires"]
        def service():
            return next(x for x in admin("state")["catalog"]["services"] if x["owner"]=="portal-"+user)
        service_id=service()["id"]
        def ports():
            return {r["entry"]:r["port"] for r in admin("state")["plan"]["routes"] if r["service_id"]==service_id}
        assigned=ports()
        assert set(assigned)=={"front","second"} and len(set(assigned.values()))==1
        evidence["ports"]=assigned
        def balance():
            return next(row["cents"] for row in admin('commerce/state')['accounts'] if row["id"]==user)
        assert balance()==550 and service()["up_mbps"]==8
        def verify(label):
            assert ports()==assigned and service()["id"]==service_id
            for entry,p in assigned.items():
                for protocol in ("tcp","udp"):
                    if entry=="front":
                        result=lab.echo(ctl,p,protocol,"A:8443")
                    else:
                        nonce=secrets.token_hex(16)
                        sender=lab.TRAFFIC.replace("127.0.0.1","127.0.0.2")
                        reply=lab.docker("exec",ctl,"node","-e",sender,str(p),protocol,nonce)
                        assert reply=="A:8443"+(":" if protocol=="udp" else "::")+nonce
                        result={"entry_port":p,"protocol":protocol,"target_label":"A:8443","nonce_matched":True}
                    evidence["events"].append({**result,"entry":entry,"step":label})
            previous=evidence["actual_bytes"][-1] if evidence["actual_bytes"] else 0
            observed=lab.wait(lambda:(v if (v:=usage(admin,service_id))>=previous+65000 else None),
                              "both entry counters",80)
            evidence["actual_bytes"].append(observed)
            assert balance()==550 and sub()["expires"]==expiry
            print("PASS",label,"TCP + UDP at both original entries. Usage",observed,"balance",balance(),flush=True)
        verify("purchased")
        origin=f"https://127.0.0.1:{port}"
        route="commerce/plans/"+plan+"/batches"
        def progress():
            result=admin(route)
            assert len(result["items"])==1
            receipt=result["items"][0]
            return receipt["item"]["state"],receipt.get("order",""),result["batch"]["id"]
        def record(stage):
            state,order,batch=progress()
            evidence["order_states"].append(dict(stage=stage,state=state,order=order,batch=batch))
            return state,order,batch
        with sync_playwright() as playwright:
            browser=launch(playwright,args.browser)
            try:
                errors=[]
                def open_page():
                    context=browser.new_context(ignore_https_errors=True,service_workers="block",
                                reduced_motion="reduce",locale="zh-CN",viewport={"width":1240,"height":850})
                    name,value=admin.__self__.session.split('=',1)
                    context.add_cookies([dict(name=name,value=value,url=origin+"/",secure=True,httpOnly=True,sameSite="Strict")])
                    context.route("**/*",lambda r:r.continue_() if r.request.url.startswith(origin+"/") else r.abort())
                    page=context.new_page()
                    page.on('pageerror',lambda e:errors.append(str(e)[:80]))
                    page.set_default_timeout(20000)
                    page.goto(origin+"/admin#commerce",wait_until="networkidle")
                    page.locator('[data-do=biz-section][data-id=plans]').click()
                    return page
                page=open_page()
                def submit():
                    page.locator("#sheet [type=submit]").click()
                    page.wait_for_selector("body:not(.busy)",state="attached")
                    if page.locator("#sheet-error:visible").count():
                        raise AssertionError(page.locator("#sheet-error").inner_text()[:156])
                def photo(name):
                    assert not errors,errors
                    page.screenshot(path=out/(name+".png"),caret="initial")
                def edit(mode,speed):
                    page.locator(f'[data-do=plan-edit][data-id="{plan}"]').click()
                    page.locator('#sheet [name=up]').fill(str(speed))
                    page.locator('#sheet [name=edit_mode]').select_option(mode)
                    page.locator('#sheet [name=sales_policy]').check()
                    page.locator('#sheet [name=sale_store]').uncheck()
                    page.locator('#sheet [name=sale_new]').uncheck()
                    submit()
                    expect(page.locator("#sheet-title")).to_contain_text('核对套餐变更')
                    page.locator('.plan-impact summary').click()
                    photo("preview-"+mode)
                    if page.locator('[name=impact]').count():page.locator('[name=impact]').check()
                    assert not page.locator('[name=ports]').count()
                edit("future",12)
                submit()
                expect(page.locator("#sheet-title")).to_contain_text("同步进度")
                assert record("retained")[0]=="retained" and service()["up_mbps"]==8
                page.locator("#sheet [data-do=close]").click()
                assert all(p["id"]!=plan for p in other('portal/state')['plans'])
                other("portal/action",dict(action,account=second,key=key(),plan_version=2),want=409)
                edit("sync",16)
                stop(ctl,NEW,"node","/tmp/second")
                submit()
                expect(page.locator("#sheet-title")).to_contain_text("同步进度")
                lab.wait(lambda:progress()[0]=="pending","pending sync while the second node is offline",26)
                pending=record("offline")
                page.locator("#sheet [data-do=plan-progress]").first.click()
                expect(page.locator('.plan-record')).to_contain_text("等待节点确认")
                photo("pending-second")
                page.context.close()
                print("PASS future-only contract and renewal-only storefront. Sync held without a second-node acknowledgement.",flush=True)
                stop(ctl,NEW,"controller","/tmp/controller","SIGKILL")
                admin=start_controller(ctl,NEW,client,password)
                assert admin("state")["fingerprint"]==fingerprint
                assert record("recovered-pending")==pending
                lab.docker("exec","-d",ctl,NEW,"node","--controller","https://127.0.0.1:9810",
                           "--fingerprint",fingerprint,"--id","second","--data","/tmp/second",
                           "--token-file","/tmp/second.token")
                lab.wait(lambda:progress()[0]=="completed","reconnected mTLS assignment",95)
                completed=record("delivered")
                assert completed[1:]==pending[1:] and completed[1] and service()["up_mbps"]==16
                verify("reconnected")
                page=open_page()
                page.locator(f'[data-do=plan-progress][data-id="{plan}"]').click()
                expect(page.locator(".plan-record")).to_contain_text("已生效")
                photo("restored-connection")
                page.locator("#sheet [data-do=plan-action]").click()
                page.locator("#sheet [name=impact]").check()
                submit()
                lab.wait(lambda:progress()[0]=="restored","restore original benefits",85)
                record("compensated")
                assert service()["up_mbps"]==8
                page.locator("#sheet [data-do=plan-progress]").first.click()
                expect(page.locator(".plan-record")).to_contain_text("已补偿")
                photo("compensated")
                verify("compensated")
                state=admin("commerce/state")
                posted=[o for o in state["orders"] if o["account"]==user]
                assert len(posted)==3 and sum(o["charged"] for o in posted)==150
                assert len([o for o in posted if o["kind"]=="sync"])==2
                assert len([r for r in state["ledger"] if r["account"]==user and r["kind"]=="order"])==1
                assert not errors,errors
                evidence["passed"]=True
                evidence["up_mbps"]=[8,8,16,8]
                evidence["balance_after"]=balance()
                evidence["charged_once"]=True
                evidence["expiry_preserved"]=True
                print("PASS C11/C12 controller restart, original pending ID, compensation, expiry, one charge and real traffic",flush=True)
            finally:
                browser.close()
                (out/"result.json").write_text(json.dumps(evidence,indent=2))


if __name__=="__main__":
    os.umask(0o077)
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--binary",type=lambda x:Path(x).resolve(),required=True)
    p.add_argument("--work",type=lambda x:Path(x).resolve(),default=Path("bin/next-release/commerce").resolve())
    p.add_argument("--browser",choices=["chromium","webkit"],default="chromium")
    options=p.parse_args()
    options.work.mkdir(mode=0o700,parents=True,exist_ok=True)
    run(options)
