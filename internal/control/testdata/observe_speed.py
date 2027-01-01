"""Review the live controller's accepted samples. No real nodes or external calls."""
import json
import sys
from pathlib import Path
from urllib.parse import urlparse
from playwright.sync_api import expect, sync_playwright

engine, origin, cookie, view = json.load(sys.stdin)
assert urlparse(origin).hostname in ("127.0.0.1", "::1")
carrier = view == "carrier-tests"
with sync_playwright() as pw:
    options = {"channel": "chrome"} if engine == "chromium" else {}
    browser = getattr(pw, engine).launch(headless=True, **options)
    ctx = browser.new_context(viewport={"width": 1280, "height": 840}, locale="zh-CN",
                              ignore_https_errors=True, service_workers="block")
    ctx.route("**/*", lambda r: r.continue_() if r.request.url.startswith(origin + "/") else r.abort())
    ctx.add_cookies([dict(name="__Host-hopaxis", value=cookie, url=origin + "/",
                          secure=True, httpOnly=True, sameSite="Strict")])
    page = ctx.new_page()
    page.set_default_timeout(6000)
    errors = []
    page.on("pageerror", lambda e: errors.append(str(e)))
    page.goto(origin + "/admin#" + view, wait_until="domcontentloaded")

    def click(action):
        expect(page.locator("body.busy")).to_have_count(0)
        page.locator('[data-do="' + action + '"]').first.click()

    active = "#carrier-active" if carrier else "#observe-results"
    expect(page.locator(active + " .observe-curve").first).to_be_visible()
    page.reload(wait_until="domcontentloaded")
    expect(page.locator(active + " .observe-curve").first).to_be_visible()
    if not carrier:
        expect(page.locator('[data-do=observe-view][data-id=speed]')).to_have_attribute('aria-pressed', 'true')
        expect(page.locator('[data-observe=kind]')).to_have_value('tcp-chain-rate')
        expect(page.locator('[data-observe=seconds]')).to_have_value('30')
        expect(page.locator('[data-observe=mbps]')).to_have_value('3')
        page.locator('[data-do=observe-view][data-id=monitor]').click()
        page.locator('[data-observe=node]').select_option('ix')
        expect(page.locator('[data-live-node]')).to_have_attribute('data-live-node','ix')
        expect(page.locator('#observe-results')).to_have_count(0)
        click('observe-active')
        expect(page.locator(active + ' .observe-curve')).to_be_visible()
    click("carrier-stop" if carrier else "observe-stop")
    page.locator("#sheet [type=submit]").click()
    if carrier:
        expect(page.locator("#carrier-active")).to_be_empty()
        page.locator("#carrier-past").locator("..").locator("summary").first.click()
        page.locator("#carrier-past summary").first.click()
        export = "carrier-export"
    else:
        expect(page.locator(".observe-speed").first).to_contain_text("测速已取消")
        export = "observe-export"
    with page.expect_download() as download:
        click(export)
    result = json.loads(Path(download.value.path()).read_text())
    assert not any(k in str(result) for k in ("secret", "operation", "listeners", "ticket"))
    if carrier:
        assert result["status"] == "cancelled" and result["upload"]["bytes"] == 750000
        click("carrier-speed")
        expect(page.locator("[name=carrier_seconds]")).to_have_attribute("max", "30")
    else:
        assert result["cancelled"] and result["steps"][0]["upload"]["bytes"] == 750000
        page.locator("[data-observe=kind]").select_option("tcp-chain-rate")
        page.locator("[data-observe=load]").select_option("custom")
        page.locator("[data-observe=seconds]").select_option("30")
        page.locator("[data-observe=mbps]").fill("100")
        expect(page.locator("#observe-budget")).to_contain_text("128 MiB")
        expect(page.locator("[data-do=observe-run]")).to_be_disabled()
        page.locator("[data-observe=mbps]").fill("3")
        expect(page.locator("#observe-budget")).to_contain_text("每方向目标 30 秒")
    assert not errors, errors
    print(engine, view, "verified resume, stop, partial curve, JSON export and 30-second controls")
    browser.close()
