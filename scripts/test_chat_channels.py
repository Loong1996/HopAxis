#!/usr/bin/env python3
"""D01. Only an isolated TLS controller contacts Nodes. Bot inputs use local keys."""
import argparse
import itertools
import json
import os
import secrets
import socket
import subprocess
import tempfile
import time
from pathlib import Path

from playwright.sync_api import expect, sync_playwright
from test_ui import menu_item
from isolated_next import Lab, LOOP, port, launch, eventually, roundtrip


def private_file(base,name,value):
    file=base/name
    file.write_text(value)
    file.chmod(0o600)
    return str(file)


def synthetic(base):
    key=base/'signing.pem'
    subprocess.run(['openssl','genpkey','-algorithm','ED25519','-out',key],check=True)
    public=subprocess.check_output(['openssl','pkey','-in',key,'-pubout','-outform','DER'])[-32:].hex()
    tg=secrets.token_hex(32)
    config={"HOPAXIS_TELEGRAM_USER_WEBHOOK_SECRET_FILE":private_file(base,"tg",tg),
            "HOPAXIS_DISCORD_PUBLIC_KEY":public,"HOPAXIS_DISCORD_APPLICATION_ID":"8546464"}
    for channel in ['DISCORD','TELEGRAM']:
        token=("14000:" if channel=="TELEGRAM" else "")+secrets.token_hex(24)
        config.update({'HOPAXIS_'+channel+'_BOT_TOKEN_FILE':private_file(base,channel,token),
                       'HOPAXIS_'+channel+'_USER_ALLOW_WRITES':'1',
                       'HOPAXIS_'+channel+'_ADMIN_ID':'900001','HOPAXIS_'+channel+'_ADMIN_ALLOW_ACTIONS':'1'})
    return config,tg,key


def send_to(lab,tg,key):
    turn=itertools.count(99)

    def send(channel,command,user=60001):
        number=next(turn)
        now=int(time.time())
        headers={'content-type':'application/json'}
        if channel=='telegram':
            raw={"update_id":number,"message":{"message_id":number,"date":now,"chat":{"id":user,"type":"private"},
                     "from":{"id":user,"is_bot":False},"text":command}}
            headers["X-Telegram-Bot-Api-Secret-Token"]=tg
        else:
            cmd,_,tail=command[1:].partition(' ')
            fields=[] if not tail else [dict(name='code' if cmd=='bind' else 'command',type=3,value=tail)]
            raw={"type":2,"id":str(number),"application_id":"8546464","context":1,"channel":{"type":1},"user":{"id":str(user)},
                 "data":{"name":cmd,"type":1,"options":fields}}
            signed=key.parent/'update'
            signed.write_bytes((str(now)+json.dumps(raw)).encode())
            sig=subprocess.check_output(['openssl','pkeyutl','-sign','-inkey',key,'-rawin','-in',signed])
            signed.unlink()
            headers.update({'X-Signature-Timestamp':str(now),'X-Signature-Ed25519':sig.hex()})
        response=lab.page.request.post(lab.api+'bots/'+channel,headers=headers,data=json.dumps(raw))
        assert response.ok,(channel,response.status)
        result=response.json()
        if channel=='telegram':
            assert result['protect_content'] and result['chat_id']==user
            return result['text']
        assert result['data']['flags']==64
        return result['data']['content']

    return send


def point(lab):
    dest=lab.echo()
    p,q=sorted({port(),port()})
    cat={"nodes":[dict(id="front",address=LOOP,bind=LOOP,pool=f"{p},{q}")],
         "destinations":[dict(id="echo",name="仅内部测试的落地",target=dest)],
         "templates":[dict(id="tpl",name="仅管理员可见的模板",driver="native",protocol="both",meter=True,allow=[LOOP],paths=[dict(entry="front")])]}
    lab.commit(cat)
    lab.node("front");lab.ready()
    return p,q


def manage(lab,guide=False):
    lab.visit("bot-hub")
    lab.button("bot-edit")
    for k in ["discord","telegram"]:
        for field in ["personal","writes","login","operations","updates"]+(["guide"] if guide else []):
            lab.field(k+"-"+field).check()
    if guide:
        for name in ["user_guide","admin_guide","scope-routes","scope-adjust","scope-subscriptions","scope-ledger"]:
            lab.field(name).check()
        lab.field("max_cents").fill("500")
    lab.field("confirm").check()
    assert lab.field("password").count() == 0
    lab.submit()
    expect(lab.loc("#sheet")).not_to_be_visible()
    expect(lab.loc("#bot-hub")).to_contain_text("已允许")
    lab.shot("settings")


def confirm_message(send,channel,text):
    preview=send(channel,text)
    assert "90 秒" in preview,preview[:86]
    confirmation="/hx ok "+preview.split("/hx ok ")[1].split()[0]
    message=send(channel,confirmation)
    return message,confirmation


def check(lab,send):
    a,b=point(lab)
    manage(lab)
    records=[]
    for k,p in [("telegram",a),("discord",b)]:
        ident={"email":k+"@channels.test","password":secrets.token_urlsafe(20)}
        uid=lab.call("commerce/accounts",ident)["id"]
        grant={"enabled":True,"first":min(a,b),"last":max(a,b),"limit":1,
               "templates":[{"id":"tpl","label":"个人模板"}],"destinations":[{"id":"echo","label":"回显"}]}
        lab.call("selfservice",dict(account=uid,version=0,revision=lab.call()["revision"],action="grant",grant=grant))
        customer=lab.new_page(390)
        lab.call("portal/login",ident,page=customer)
        customer.goto(lab.origin+"/portal")
        menu_item(customer, k, "#portal-nav").click()
        if k=="telegram":
            customer.locator("[data-do=tg-issue]").click()
            command=customer.locator("#tg-command").input_value()
        else:
            customer.locator("[data-do=discord-issue]").click()
            customer.locator("#sheet [name=password]").fill(ident["password"])
            customer.locator("#sheet [type=submit]").click()
            command="/bind "+customer.locator("#discord-code").input_value()
            customer.keyboard.press("Escape")
        assert "绑定成功" in send(k,command)
        customer.locator("[data-do="+("tg" if k=="telegram" else k)+"-refresh]").click()
        customer.locator("[data-do=bot-login-"+k+"]").click()
        customer.locator("#sheet [name=password]").fill(ident["password"])
        customer.locator("#sheet [type=submit]").click()
        expect(customer.locator("#sheet")).not_to_be_visible()
        expect(customer.locator("[data-do=bot-login-"+k+"]")).to_contain_text("关闭")
        if lab.out:
            customer.screenshot(path=lab.out/(k+"-"+lab.engine+".png"),caret="initial")
        link,_=confirm_message(send,k,"/hx login")
        url=link.splitlines()[-1].strip("<>")
        assert url.startswith(lab.origin+"/portal#one-time=")
        mobile=lab.new_page(345)
        mobile.goto(url)
        expect(mobile.locator("#sheet-title")).to_have_text("一次性网页登录")
        assert '#' not in mobile.url
        mobile.locator("#sheet [type=submit]").click()
        expect(mobile.locator(".portal-identity")).to_contain_text(ident["email"])
        fields=send(k,"/hx grants")
        assert "仅管理员" not in fields and "仅内部" not in fields
        template=fields.split("模板 ")[1].split()[0]
        dest=fields.split("固定 #")[1].split()[0]
        msg,ok=confirm_message(send,k,f"/hx create test manual {template} {p} #{dest} both inherit")
        assert "已提交" in msg,msg
        assert "已处理" in send(k,ok)
        def installed():
            st=lab.call()
            return any(x["port"]==p for x in st["plan"]["routes"] or [])
        eventually(installed,"deployment")
        for typ in (socket.SOCK_STREAM,socket.SOCK_DGRAM):
            assert roundtrip((LOOP,p),typ)
        assert "已完成" in send(k,"/hx result")
        assert "核对当前" in send(k,"/ops users")
        assert uid in send(k,"/ops users",900001)
        assert "已解绑" in confirm_message(send,k,"/hx unlink")[0]
        assert "身份" in send(k,"/hx rules")
        records.append({"channel":k,"local_webhook":True,"signed":k=="discord","one_time_portal":True,
                        "port":p,"echo_tcp":1024,"echo_udp":1024,"isolated":True,"unlinked":True})
    lab.evidence("private",records)


def run(test=check):
    args=argparse.ArgumentParser()
    args.add_argument("--binary",type=Path,default=Path("bin/hopaxis"))
    args.add_argument("--browser",choices=["chromium","webkit","both"],default="both")
    args.add_argument("--out",type=Path)
    opts=args.parse_args()
    with tempfile.TemporaryDirectory() as tmp,sync_playwright() as pw:
        env,tg,key=synthetic(Path(tmp))
        for engine in ["chromium","webkit"] if opts.browser=="both" else [opts.browser]:
            browser=launch(pw,engine)
            try:
                instance=Lab(browser,opts.binary.resolve(),engine,opts.out,dict(env))
                instance.controller_env["HOPAXIS_PORTAL_URL"]=instance.origin
                with instance as lab:
                    test(lab,send_to(lab,tg,key))
                    assert not lab.errors, lab.errors
            finally:
                browser.close()


if __name__=="__main__":
    run()
