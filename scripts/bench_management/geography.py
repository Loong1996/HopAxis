#!/usr/bin/env python3
"""Local geolocation, consent, shared source accounting, masking and rollback."""
import argparse
from contextlib import ExitStack
import datetime as dt
import gzip
import hashlib
import os
from pathlib import Path
import tempfile
from playwright.sync_api import expect
from cluster import Cluster,wait
from plugin_actions import open_browser,button,confirm
from portal import user,denied
from run import write,DEFAULT
from transport import check

ROOT=Path(__file__).resolve().parents[2]


def test_update(dst):
    # Synthetic version only. The original pinned lookup sections are intact.
    # Never publish the resulting fixture or use it as a dataset release.
    raw=gzip.decompress((ROOT/"internal/geodata/regions.hx.gz").read_bytes())
    previous=dt.date.fromisoformat(raw[8:18].decode())
    current=(previous+dt.timedelta(days=1)).isoformat()
    packed=gzip.compress(raw[:8]+current.encode()+raw[18:],mtime=0)
    dst.write_bytes(packed)
    return current,hashlib.sha256(packed).hexdigest()


def test(args):
    out=args.out
    out.mkdir(parents=True,exist_ok=False)
    with ExitStack() as stack:
        lab=stack.enter_context(Cluster(args.bin))
        lab.register({"edge":"next","quiet":"next"})
        lab.echo()
        lab.catalog.update(templates=[dict(id="private-template",name="隔离模板",driver="native",allow=["127.0.0.1"],meter=True,
                                            protocol="tcp",paths=[dict(entry="edge")])],
                           destinations=[dict(id="private-target",name="受控服务",target="127.0.0.1:23000")])
        lab.apply(lab.catalog)
        a,_,alice,first=user(lab,"sample-one",22000)
        b,_,bob,second=user(lab,"sample-two",22001)
        path="sources/geography"
        denied(lambda:alice(path,{}),401)
        denied(lambda:bob(path,{"owner":a}),401)
        denied(lambda:lab.api(path,{"lookup":"223.5.5.5"}),409)
        checks=[]
        initial=lab.api(path,{})
        assert not initial["enabled"] and not initial["total"]
        builtin=initial["data"]["sha256"]
        page=open_browser(stack,lab)
        failures=[]
        page.on("pageerror",lambda exc:failures.append(str(exc)[:130]))
        page.goto(lab.origin+"/admin#sources",wait_until="networkidle")
        def snap(name):page.screenshot(path=str(out/(name+".png")))
        def passed(name):
            print("PASS",name,flush=True)
            checks.append(name)
            write(out/"result.json",dict(checks=checks,errors=failures))
        def view():
            return lab.api(path,{})
        try:
            button(page,"sources-start").click()
            page.locator("[name=hours]").fill("8")
            page.locator("[name=regions]").fill("127.0.0.0/8 local-wide\n127.0.0.0/24 local-echo")
            confirm(page)
            expect(page.locator("#sheet-title")).to_contain_text("确认采集")
            confirm(page)
            page.locator("[data-province=ZJ]").wait_for()
            assert page.locator("[data-province]").count()==31
            passed("prior confirmation, unauthenticated and cross-customer denial, 31 offline paths")
            for address,expectation in [("223.5.5.5","浙江"),("2400:3200::1","浙江"),("240c::6666","北京"),
                                        ("8.8.8.8","美国"),("fd00::1","私网"),("192.0.2.10","保留地址"),("127.0.0.1","local-echo")]:
                field=page.locator("[name=geoLookup]")
                field.fill(address)
                with page.expect_response(lambda v:v.url.endswith("/"+path)):
                    button(page,"geo-lookup").click()
                expect(page.locator(".geo-lookup-result")).to_contain_text(expectation)
            passed("local IPv4/IPv6 known samples, private, reserved and longest custom prefix")
            # Ensure the collection ticket had time to reach the entry before
            # the exact sum under test. Pre-existing idle flows do not count.
            page.wait_for_timeout(2900)
            for _ in range(7):check(lab,22000)
            for _ in range(3):check(lab,22001)
            wait(lambda:view()["rx"]==5120 and view()["tx"]==5120,timeout=25,why="observed echo and response")
            data=view()
            assert data["total"]==1 and data["shared"]==1 and data["matched"]==1
            assert data["sources"][0]["address"]=="127.0.0.0/24" and data["sources"][0]["custom"]=="local-echo"
            assert not lab.api(path,dict(owner=a,service=second))["total"]
            assert not lab.api(path,dict(owner=b,service=first))["total"]
            assert lab.api(path,dict(owner=a))["rx"]==3584 and lab.api(path,dict(owner=b))["rx"]==1536
            passed("same source IP, two distinct owners; 3584 + 1536 bytes each direction")
            button(page,"sources-refresh").click()
            opt=page.locator(f'[name=geoOwner] option[value="{a}"]')
            opt.wait_for(state="attached")
            snap("summary")
            page.locator("[name=geoOwner]").select_option(a)
            button(page,"geo-filter").click()
            expect(page.locator(".geo-rank")).to_have_count(1)
            expect(page.locator(".geo-rank")).to_contain_text("1 线路")
            snap("filtered")
            button(page,"geo-detail").click()
            confirm(page)
            expect(page.locator("#geo-exact")).to_contain_text("127.0.0.1")
            button(page,"back").click()
            page.set_viewport_size({"width":390,"height":850})
            snap("mobile")
            assert page.evaluate("document.documentElement.scrollWidth<=innerWidth+1")
            page.set_viewport_size({"width":1320,"height":900})
            passed("masked default, confirmed details, account filter and mobile")
            stage=Path(stack.enter_context(tempfile.TemporaryDirectory(dir=out)))/"fixture.hx.gz"
            version,digest=test_update(stage)
            button(page,"geo-upload").click()
            page.locator("[name=geoBundle]").set_input_files(stage)
            page.locator("[name=geoPermission]").check()
            page.locator("[name=geoDigest]").fill("f"*64)
            confirm(page)
            expect(page.locator("#sheet-error")).to_contain_text("摘要不匹配")
            assert view()["data"]["sha256"]==builtin
            page.locator("[name=geoDigest]").fill(digest)
            confirm(page)
            page.locator("#sheet").wait_for(state="hidden",timeout=35000)
            expect(page.locator(".geo-data summary")).to_contain_text(version)
            assert view()["data"]["sha256"]==digest and view()["total"]==1
            button(page,"geo-rollback").click()
            confirm(page)
            page.locator("#sheet").wait_for(state="hidden",timeout=25000)
            assert view()["data"]["sha256"]==builtin
            passed("bad digest keeps current index, synthetic same-data upgrade, retained samples and rollback")
            page.locator('[data-do=page][data-id=settings]:visible').first.click()
            page.locator("button[data-language]:visible").first.click()
            page.locator('#language-picker input[name=language][value=en]').check()
            page.locator('#language-picker input[name=theme][value=dark]').check()
            page.locator("#language-picker [type=submit]").click()
            page.wait_for_function("document.documentElement.lang==='en'")
            page.locator('[data-do=page][data-id=sources]:visible').first.click()
            page.locator("[data-province=ZJ]").wait_for()
            page.locator("[name=geoLookup]").fill("2400:3200::1")
            button(page,"geo-lookup").click()
            expect(page.locator(".geo-lookup-result")).to_contain_text("Zhejiang")
            expect(page.locator(".geo-province")).to_contain_text("Zhejiang")
            snap("english-dark")
            passed("English, dark mode and local map lookup")
            button(page,"sources-stop").click()
            confirm(page)
            button(page,"sources-start").wait_for()
            result=view()
            assert not result["enabled"] and not result["total"]
            assert not failures,failures
            passed("consent withdrawn; all volatile source details removed")
        except BaseException:
            if page.locator("#sheet-error:visible").count():print("UI",page.locator("#sheet-error").inner_text()[:110])
            print("browser errors",failures,flush=True)
            snap("failure")
            raise


if __name__=="__main__":
    os.umask(0o077)
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--bin",type=Path,default=DEFAULT/"geo")
    p.add_argument("--out",type=Path,required=True)
    test(p.parse_args())
