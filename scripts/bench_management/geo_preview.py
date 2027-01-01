#!/usr/bin/env python3
"""Render fixed diagnostic reports on a loopback Go test controller only."""
import base64
import json
import os
from pathlib import Path
import sys
import urllib.parse
from playwright.sync_api import sync_playwright,expect


def render():
    origin,pin,key,value=json.load(sys.stdin)
    address=urllib.parse.urlsplit(origin)
    assert address.scheme=="https" and address.hostname=="127.0.0.1" and address.port>1023
    spki=base64.b64encode(bytes.fromhex(pin)).decode()
    folder=Path(os.environ["HOPAXIS_GEO_SCREENSHOTS"]).resolve() if os.getenv("HOPAXIS_GEO_SCREENSHOTS") else None
    if folder:folder.mkdir(parents=True,exist_ok=True)
    with sync_playwright() as test:
        browser=test.chromium.launch(headless=True,chromium_sandbox=True,
            channel=None if Path(test.chromium.executable_path).exists() else "chrome",
            args=["--no-proxy-server","--disable-background-networking",
                  "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
                  "--ignore-certificate-errors-spki-list="+spki])
        page=browser.new_page(viewport={"width":1440,"height":1030},locale="zh-CN",reduced_motion="reduce",service_workers="block")
        page.context.add_cookies([{"name":key,"value":value,"url":origin,"httpOnly":True,"secure":True,"sameSite":"Strict"}])
        page.set_default_timeout(12000)
        offsite=[]
        def route(req):
            if req.request.url.startswith(origin+"/"):req.continue_()
            else:
                offsite.append(True)
                req.abort()
        page.route("**/*",route)
        page.goto(origin+"/admin#sources",wait_until="networkidle")
        expect(page.locator(".geo-summary")).to_contain_text("80.0%")
        expect(page.locator("path[data-province]")).to_have_count(31)
        expect(page.locator("path[data-province]:not(.g0)")).to_have_count(3)
        expect(page.locator(".geo-side")).to_contain_text("美国")
        expect(page.locator(".geo-side")).to_contain_text("内部演练")
        for address in ("223.5.5.5", "2400:3200::1"):
            page.locator("[name=geoLookup]").fill(address)
            page.locator("[data-do=geo-lookup]").click()
            expect(page.locator(".geo-lookup-result")).to_contain_text("Hangzhou")
            expect(page.locator(".geo-lookup-result")).to_contain_text("AS45102")
            expect(page.locator(".geo-lookup-result")).to_contain_text("ALIBABA-CN-NET")
        page.locator("path[data-province=ZJ]").focus()
        page.keyboard.press("Enter")
        expect(page.locator(".geo-province")).to_contain_text("浙江")
        expect(page.locator(".geo-province")).to_contain_text("2 IP")
        assert not offsite
        if folder:page.screenshot(path=str(folder/"sample-map.png"))
        page.set_viewport_size({"width":390,"height":844})
        page.locator(".geo-chart").scroll_into_view_if_needed()
        assert page.evaluate("document.documentElement.scrollWidth<=innerWidth+1")
        if folder:page.screenshot(path=str(folder/"sample-mobile.png"))
        browser.close()


if __name__=="__main__":
    os.umask(0o077)
    render()
