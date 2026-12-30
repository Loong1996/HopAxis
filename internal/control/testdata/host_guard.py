"""Exercise the three administrator workflows against one loopback fixture."""
import base64
import json
import sys
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

origin, pin, name, cookie = json.load(sys.stdin)
url = urlsplit(origin)
assert url.scheme == "https" and url.hostname == "127.0.0.1" and url.port > 1023
spki = base64.b64encode(bytes.fromhex(pin)).decode()

with sync_playwright() as pw:
    browser = pw.chromium.launch(
        headless=True, chromium_sandbox=True,
        channel=None if Path(pw.chromium.executable_path).exists() else "chrome",
        args=["--no-proxy-server", "--disable-background-networking",
              "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
              "--ignore-certificate-errors-spki-list=" + spki])
    page = browser.new_page(locale="zh-CN", reduced_motion="reduce", service_workers="block")
    page.set_default_timeout(8000)
    page.context.add_cookies([{"name": name, "value": cookie, "url": origin,
                               "secure": True, "httpOnly": True, "sameSite": "Strict"}])
    errors = []
    page.on("pageerror", lambda error: errors.append(str(error)))

    def route(request):
        if request.request.url.startswith(origin + "/"):
            return request.continue_()
        errors.append("off-site request blocked")
        request.abort()

    page.route("**/*", route)
    page.goto(origin + "/admin#host-protection", wait_until="networkidle")
    loc = page.locator
    submit = loc("#sheet [type=submit]")
    loc("[data-do=power-resolve]").click()
    loc("#sheet [name=password]").fill("testing-credential-2026")
    loc("#sheet [name=confirm]").fill("RECOVER a")
    submit.click()
    expect(loc("#host-guard")).to_contain_text("已核实结案")
    loc("[data-do=guard-edit]").click()
    loc("#sheet [name=mode]").select_option("auto")
    expect(loc("#sheet [name=provider-token]")).to_have_count(0)
    loc("#sheet [name=executor]").check()
    submit.click()
    loc("#sheet [name=confirmation]").fill("a")
    submit.click()
    expect(loc("#host-guard")).to_contain_text("监测中")
    loc("[data-do=guard-stop]").click()
    expect(loc("#host-guard")).to_contain_text("已停止")
    page.goto(origin + "/admin#sources", wait_until="networkidle")
    loc("[data-do=geo-history]").click()
    loc("[name=geoCountry]").select_option("CN")
    loc("[name=geoProvince]").select_option("ZJ")
    loc("[name=geoNode]").select_option("a")
    loc("[name=geoOwner]").select_option("one")
    loc("[name=geoService]").select_option("entry")
    loc("[data-do=geo-filter]").click()
    expect(loc("[data-do=geo-day]")).to_have_count(1)
    loc("[data-do=geo-day]").click()
    expect(loc(".geo-side")).to_contain_text("浙江")
    assert "223.5.5.5" not in loc("#source-geo").inner_text()
    page.set_viewport_size({"width": 390, "height": 844})
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth+1")
    loc("[data-do=sources-settings]").click()
    loc("#sheet [name=kernel]").check()
    loc("#sheet [name=days]").fill("10")
    submit.click()
    expect(loc("#sheet")).to_contain_text("内核入口")
    submit.click()
    expect(loc("#sources")).to_contain_text("按日历史 10 天")
    loc("[data-do=sources-stop]").click()
    submit.click()
    expect(loc("#sources")).to_contain_text("采集已关闭")
    expect(loc(".geo-summary")).to_have_count(0)
    assert not errors, errors
    browser.close()
    print("Loopback UI passed: power settlement, node adapter, daily filters, revocation, 390px")
