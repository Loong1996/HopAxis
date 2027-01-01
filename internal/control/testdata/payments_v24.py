"""Only a disposable TLS controller and in-process merchant transport are reachable."""
import json
from pathlib import Path
import sys
from playwright.sync_api import expect, sync_playwright

engine, origin, admin, user = json.load(sys.stdin)
errors = []


def page_for(browser, name, cookie, url, width):
    context = browser.new_context(ignore_https_errors=True, service_workers="block", locale="zh-CN",
                                  viewport={"width": width, "height": 860})
    context.add_cookies([dict(name=name, value=cookie, url=origin + "/", secure=True,
                              httpOnly=True, sameSite="Strict")])
    context.route("**/*", lambda r: r.continue_() if r.request.url.startswith(origin + "/") else r.abort())
    page = context.new_page()
    page.set_default_timeout(9000)
    page.on("pageerror", lambda e: errors.append(str(e)))
    page.goto(origin + url, wait_until="networkidle")
    return page


def save(page):
    page.locator("#sheet [type=submit]").click()
    expect(page.locator("#sheet")).to_be_hidden()


with sync_playwright() as pw:
    driver = getattr(pw, engine)
    opts = {} if engine != "chromium" or Path(driver.executable_path).exists() else {"channel": "chrome"}
    browser = driver.launch(headless=True, **opts)
    try:
        a = page_for(browser, "__Host-hopaxis", admin, "/admin#payments", 1240)
        a.locator("[data-do=payment-merchant]").first.click()
        sheet = a.locator("#sheet")
        sheet.locator("[name=kind]").select_option("usdt_solana")
        for key, text in {"origin": "https://panel.invalid", "merchant": "test-10077",
                          "endpoint": "https://gateway.invalid", "secret": "fixture-gateway-local-only"}.items():
            sheet.locator(f"[name={key}]").fill(text)
        sheet.locator("[name=confirm]").check()
        save(a)
        expect(a.locator("#payment-admin")).to_contain_text("••••0077")
        assert "fixture-gateway" not in a.content()
        a.locator("[data-do=payment-test][data-id=usdt_solana]").click()
        expect(sheet).to_contain_text("v1.6.1")
        sheet.locator("[data-do=back]").click()
        a.locator("[data-do=payment-edit]").click()
        for name in ["enable_usdt_solana", "inline_usdt_solana"]:
            sheet.locator(f"[name={name}]").check()
        sheet.locator("[name=pending_limit]").fill("3")
        sheet.locator("[name=recharge_minutes]").fill("45")
        save(a)
        expect(a.locator("#payment-admin")).to_contain_text("45 分钟")
        u = page_for(browser, "__Host-hopaxis-user", user, "/pay", 360)
        form = u.locator("#pay-form")
        form.locator("[name=provider]").select_option("usdt_solana")
        form.locator("[name=value]").fill("1.00")
        form.locator("[type=submit]").click()
        expect(form.locator("#pay-review")).to_contain_text("45 分钟")
        form.locator("[type=submit]").click()
        row = u.locator(".pay-row").first
        expect(row).to_contain_text("0.140009 USDT")
        expect(row.locator("code")).to_have_text("1" * 31 + "2")
        row.locator("summary").click()
        expect(row.locator("img")).to_be_visible()
        u.wait_for_function("document.querySelector('.pay-row img')?.naturalWidth === 256")
        assert u.evaluate("document.documentElement.scrollWidth<=innerWidth+1")
        expect(row.locator("img")).to_have_count(0, timeout=12000)
        expect(row.locator("[data-copy-quote]")).to_have_count(0)
        expect(row).to_contain_text("入口已关闭")
        u.on("dialog", lambda d: d.accept())
        row.locator("[data-cancel]").click()
        expect(row).to_contain_text("已取消")
        assert not errors, errors
        print(engine, "merchant, check, authorization, quote, QR expiry, cancellation passed")
    finally:
        browser.close()
