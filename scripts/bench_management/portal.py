#!/usr/bin/env python3
"""Two independent customer sessions, one real meter and authorized, filtered live reads."""
import argparse
import base64
from contextlib import ExitStack
import copy
import http.cookiejar
import secrets
import ssl
import time
import urllib.request
from pathlib import Path
from playwright.sync_api import sync_playwright, expect
from cluster import Cluster,wait
from run import DEFAULT,write
from transport import check,policy


def denied(fn,expected):
    try:
        fn()
    except RuntimeError as e:
        assert e.args[1]==expected,e.args
    else:
        raise AssertionError("unauthorized request accepted")


def user(lab,label,port):
    login={"email":label+"@traffic.example","password":secrets.token_urlsafe(20)}
    account=lab.api("commerce/accounts",login)["id"]
    session=copy.copy(lab)
    session.opener=urllib.request.build_opener(urllib.request.ProxyHandler({}),
        urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()),
        urllib.request.HTTPSHandler(context=ssl.create_default_context(cadata=lab.ca)))
    api=session.api
    api("portal/login",login)
    path="portal/selfservice"
    current=api(path)
    lab.api("selfservice",{"action":"grant","account":account,"revision":current["revision"],"version":current["version"],
        "grant":{"first":port,"last":port,"limit":1,"templates":[{"id":"private-template","label":"入口"}],
                 "destinations":[{"id":"private-target","label":"回显服务"}]}})
    current=api(path)
    rule=api(path,{"account":account,"action":"create","revision":current["revision"],"version":current["version"],
          "name":label+" 回显","template":current["grant"]["templates"][0]["id"],
          "destination":current["grant"]["destinations"][0]["id"],"port":port})
    wait(lambda:api(path)["status"]=="succeeded",why="authorized service")
    return account,login,api,rule["id"]


def run(args):
    out=args.out
    out.mkdir(parents=True,exist_ok=True)
    with ExitStack() as stack:
        lab=stack.enter_context(Cluster(args.bin))
        lab.register({"edge":"next","quiet":"next"})
        lab.echo()
        lab.catalog.update(templates=[dict(id="private-template",name="隔离模板",driver="native",allow=["127.0.0.1"],meter=True,
                                            protocol="tcp",paths=[dict(entry="edge")])],
                           destinations=[dict(id="private-target",name="受控服务",target="127.0.0.1:23000")])
        lab.apply(lab.catalog)
        a,first,alice,first_rule=user(lab,"alice",22000)
        _,second,bob,second_rule=user(lab,"bob",22001)
        for _ in range(10):check(lab,22000)
        for _ in range(4):check(lab,22001)
        path="portal/service-live"
        denied(lambda:alice(path,{"services":[second_rule]}),404)
        denied(lambda:bob(path,{"services":[second_rule,first_rule]}),404)
        denied(lambda:bob("management-traffic/live",{"nodes":["edge"]}),401)
        policy(lab,"legacy")
        wait(lambda:lab.traffic()["mode"]=="legacy",why="legacy handoff")
        legacy=alice(path,{"services":[first_rule]})["services"]
        assert legacy[0]["state"]=="unavailable" and not lab.traffic()["live"]
        policy(lab,"adaptive")
        wait(lambda:lab.traffic()["mode"]=="pulse" and lab.traffic()["stream"],why="authenticated re-negotiation")
        print("PASS deliberate legacy policy avoids a useless live lease",flush=True)
        assert not lab.traffic("quiet")["live"]
        print("PASS two accounts, unauthorized and mixed-scope requests rejected",flush=True)
        pw=stack.enter_context(sync_playwright())
        spki=base64.b64encode(bytes.fromhex(lab.pin)).decode()
        browser=pw.chromium.launch(headless=True,chromium_sandbox=True,
            channel=None if Path(pw.chromium.executable_path).exists() else "chrome",
            args=["--no-proxy-server","--disable-background-networking",
                  "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
                  "--ignore-certificate-errors-spki-list="+spki])
        stack.callback(browser.close)

        def open_customer(creds,width):
            page=browser.new_page(viewport={"width":width,"height":950},locale="zh-CN",reduced_motion="reduce",service_workers="block")
            page.set_default_timeout(15000)
            page.route("**/*",lambda r:r.continue_() if r.request.url.startswith(lab.origin+"/") else r.abort())
            page.goto(lab.origin+"/portal",wait_until="networkidle")
            page.locator("#portal-login [name=email]").fill(creds["email"])
            page.locator("#portal-login [name=password]").fill(creds["password"])
            page.locator("#portal-login [type=submit]").click()
            page.locator("[data-do=tab][data-id=selfservice]").click()
            page.locator("[data-live-service]").scroll_into_view_if_needed()
            expect(page.locator("[data-live-usage]")).to_contain_text("实时读数",timeout=18000)
            return page
        p1=open_customer(first,1280)
        p2=open_customer(second,390)
        assert lab.traffic()["live"] and not lab.traffic("quiet")["live"]
        def sample(api,rule,nbytes):
            v=api(path,{"services":[rule]})
            assert set(v)=={"services","lease_seconds"}
            row,=v["services"]
            assert set(row)<={"service","state","rx","tx","at","incomplete"}
            assert row["service"]==rule and row["state"]=="live" and row["rx"]==row["tx"]==nbytes,row
            return {k:y for k,y in row.items() if k!="service"}
        v1=sample(alice,first_rule,5120)
        v2=sample(bob,second_rule,2048)
        for i,p in enumerate([p1,p2]):
            assert p.evaluate("document.documentElement.scrollWidth<=innerWidth+1")
            p.screenshot(path=str(out/f"customer-{i}.png"))
        print("PASS shared sampler, customer-only payload counters",v1,v2,flush=True)
        current=alice("portal/selfservice")
        lab.api("selfservice",dict(account=a,action="disable",version=current["version"],revision=current["revision"]))
        denied(lambda:alice(path,{"services":[first_rule]}),404)
        expect(p1.locator("[data-live-usage]")).to_contain_text("已暂停",timeout=10000)
        p1.close()
        assert sample(bob,second_rule,2048)["state"]=="live"
        p2.close()
        start=time.monotonic()
        wait(lambda:not lab.traffic()["live"],timeout=20,interval=.5,why="portal lease expiry")
        state=lab.api("state")
        expected={first_rule:5120,second_rule:2048}
        for rule,amount in expected.items():
            usage=[v for v in state["usage"] if v["service_id"]==rule and v["role"]=="entry"]
            assert sum(v["rx"] for v in usage)==sum(v["tx"] for v in usage)==amount
        write(out/"result.json",dict(first=v1,second=v2,denied=["wrong_owner","mixed","whole_node","withdrawn"],
              expired_after=round(time.monotonic()-start,3),billing_matches=True))
        print("PASS withdrawal, TTL, no new charges",flush=True)

if __name__=="__main__":
    p=argparse.ArgumentParser()
    p.add_argument("--bin",default=DEFAULT,type=Path)
    p.add_argument("--out",required=True,type=Path)
    run(p.parse_args())
