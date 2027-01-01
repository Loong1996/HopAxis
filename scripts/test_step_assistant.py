#!/usr/bin/env python3
"""D02 · controlled billing changes, rule creation in the portal and cross-channel veto."""
import secrets
import socket
import time
from urllib.parse import urlsplit

from playwright.sync_api import expect
from isolated_next import LOOP, roundtrip, eventually
from test_chat_channels import run, manage, point
from test_ui import menu_item


def submit(page):
    page.locator('#sheet [type=submit]').click()
    expect(page.locator('body.busy')).to_have_count(0)


def stage(page,value):
    expect(page.locator('#guide-flow')).to_have_attribute('data-stage',value)
    assert page.evaluate("document.documentElement.scrollWidth<=innerWidth+1")
    assert page.locator('#guide-flow').evaluate("el=>el.scrollWidth<=el.clientWidth+1")


def pick(page,i=0):
    page.locator('[data-guide=choice]').nth(i).click()
    expect(page.locator('body.busy')).to_have_count(0)


def accept(page):
    stage(page,'review')
    page.locator('#guide-flow [name=confirm]').check()
    submit(page)


def wait_for_receipt(page):
    for _ in range(30):
        if page.locator('#guide-flow').get_attribute('data-stage')!='waiting':
            break
        time.sleep(.35)
        submit(page)
    stage(page,'completed')


def journey(lab,send):
    p,q=point(lab)
    manage(lab,True)
    admin=lab.page
    creds=dict(email='guided@local.test',password=secrets.token_urlsafe(22))
    uid=lab.call('commerce/accounts',creds)['id']
    plan=lab.call('commerce/action',dict(action='offer',revision=lab.call()['revision'],
       plan=dict(name='三十天',template='tpl',destination='echo',days=30,price=2499,public=True)))['id']
    lab.call('commerce/action',dict(action='gift',account=uid,id=plan,key=secrets.token_hex(14),subscription_version="0",plan_version=1))
    customer=lab.new_page(360)
    lab.call('portal/login',creds,page=customer)
    def snapshot():
        return lab.call('portal/state',page=customer)
    def expiration():
        subs=snapshot()['subscriptions']
        return subs and subs[0]['expires']
    before=eventually(expiration,'subscription')
    grant={"first":min(p,q),"last":max(p,q),"limit":1,"templates":[{"id":"tpl","label":"个人授权"}],
           "destinations":[{"id":"echo","label":"回显"}]}
    lab.call("selfservice",dict(account=uid,version=0,revision=lab.call()["revision"],action="grant",grant=grant))
    assert snapshot()['assistant_steps'] is True
    admin.goto(lab.origin+'/admin#assistant')
    lab.button('guide-open')
    stage(admin,'idle')
    lab.field('instruction').fill("给测试账号调账并续期")
    submit(admin)
    stage(admin,'asking')
    pick(admin)
    lab.field('answer').fill("+100")
    submit(admin)
    lab.field('answer').fill("回环体验补偿")
    submit(admin)
    stage(admin,'review')
    lab.shot("guided-review")
    admin.keyboard.press("Escape")
    admin.reload()
    lab.button('guide-open')
    submit(admin)
    accept(admin)
    stage(admin,'ready')
    assert snapshot()['accounts'][0]['cents']==100
    submit(admin)
    stage(admin,'asking')
    pick(admin)
    accept(admin)
    wait_for_receipt(admin)
    assert expiration()==before+30*86400
    assert snapshot()['accounts'][0]['cents']==100
    admin.keyboard.press('Escape')

    customer.goto(lab.origin+'/portal',wait_until='networkidle')
    menu_item(customer, "guide", "#portal-nav").click()
    customer.locator('[data-do="guide-open"]').click()
    stage(customer,'idle')
    customer.locator('[name=instruction]').fill("创建一条自己的转发规则")
    submit(customer)
    customer.locator('[name=answer]').fill("客户自建")
    submit(customer)
    pick(customer)
    pick(customer)
    current=lab.call()
    allocated={v["port"] for v in current["plan"]["routes"]}
    free=next(x for x in (p,q) if x not in allocated)
    customer.locator('[name=answer]').fill(str(free))
    submit(customer)
    stage(customer,'asking')
    pick(customer)
    pick(customer)
    pick(customer)
    stage(customer,'review')
    if lab.out:
        customer.screenshot(path=lab.out/(lab.engine+'-guided-customer.png'))
    accept(customer)
    wait_for_receipt(customer)
    for proto in [socket.SOCK_STREAM,socket.SOCK_DGRAM]:
        assert roundtrip((LOOP,free),proto,2048)
    lab.call('portal/assistant/steps',{'account':uid,'action':'begin','text':'调账 '+uid+' +500 自动'},422,page=customer)
    outsider=lab.new_page()
    other=dict(email='unrelated@local.test',password=secrets.token_urlsafe(18))
    lab.call("commerce/accounts",other)
    lab.call("portal/login",other,page=outsider)
    lab.call("portal/assistant/steps",{"account":uid,"action":"status"},401,page=outsider)

    # The independently signed private commands have a separate plan cursor.
    for channel in ["telegram","discord"]:
        data=send(channel,'/ops ai ledger '+uid,900001)
        assert '确认只执行' in data
        credential=data.split('/ops ai confirm ')[1].split()[0]
        assert "全部步骤" in send(channel,'/ops ai confirm '+credential,900001)
        assert "身份" in send(channel,'/ops ai ledger '+uid,60001)
    lab.evidence("assistant",dict(ledger=100,delta_days=(expiration()-before)//86400,rule=free,echo_tcp=2048,echo_udp=2048,other_user=401,
                                 portal_billing_denied=422,web_recovery=True,ops=["telegram","discord"]))


if __name__=="__main__":
    run(journey)
