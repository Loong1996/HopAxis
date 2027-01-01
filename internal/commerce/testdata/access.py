"""Browser acceptance against the temporary TLS server and test-only inbox."""
import json
import os
from pathlib import Path
import select
import sys

from playwright.sync_api import expect, sync_playwright


engine, origin, token, root = json.load(sys.stdin)
root = Path(root)
messages = os.fdopen(3)
email = "alice@example.test"
password = "test-browser-only-password"
errors = []


def message():
    assert select.select([messages], [], [], 7)[0], "test inbox timeout"
    return messages.readline().strip()


def action(page, name):
    expect(page.locator("body.busy")).to_have_count(0)
    page.locator(f'[data-do="{name}"]').first.click()


def confirm(page):
    expect(page.locator("body.busy")).to_have_count(0)
    page.locator("#sheet [type=submit]").click()


def submitLogin(page):
    page.locator("#portal-login [type=submit]").click()


def shot(page, name):
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth + 1"), "overflow at " + name
    page.screenshot(path=str(root / f"{engine}-{name}.png"), full_page=True,
                    mask=page.locator('input[type=password],input[name=verification_code]').all())


def session(browser, admin=False, mobile=False, locale="zh-CN"):
    ctx = browser.new_context(ignore_https_errors=True, service_workers="block",
                              locale=locale, reduced_motion="reduce",
                              color_scheme="dark" if mobile else "light",
                              viewport={"width": 360 if mobile else 1370, "height": 900})
    ctx.route("**/*", lambda route: route.continue_() if route.request.url.startswith(origin + "/") else route.abort())
    if admin:
        ctx.add_cookies([dict(name="__Host-hopaxis", value=token, url=origin + "/",
                              secure=True, httpOnly=True, sameSite="Strict")])
    page = ctx.new_page()
    page.set_default_timeout(9000)
    page.on("pageerror", lambda err: errors.append(str(err)))
    page.goto(origin + ("/admin#commerce" if admin else "/portal"), wait_until="networkidle")
    return page


def login(page, pwd):
    page.locator("#portal-login [name=email]").fill(email)
    page.locator("#portal-login [name=password]").fill(pwd)
    submitLogin(page)
    expect(page.locator(".portal-identity")).to_contain_text(email)


with sync_playwright() as pw:
    driver = getattr(pw, engine)
    opts = {} if engine != "chromium" or Path(driver.executable_path).exists() else {"channel": "chrome"}
    browser = driver.launch(headless=True, **opts)
    try:
        admin = session(browser, admin=True)
        action(admin, "access-settings")
        editor = admin.locator("#sheet")
        editor.locator("[name=domains]").fill("example.test")
        for option in ("require_email", "recover_email", "single_session", "support"):
            editor.locator(f"[name={option}]").check()
        shot(admin, "c01-access")
        confirm(admin)
        expect(admin.locator("#sheet")).to_contain_text("注销全部客户会话")
        confirm(admin)
        expect(admin.locator("#sheet")).to_be_hidden()
        print("C01 C04 confirmed registration policy and single-session revocation", flush=True)
        one = session(browser, mobile=True)
        action(one, "switch")
        form = one.locator("#portal-login")
        form.locator("[name=email]").fill(email)
        form.locator("[name=password]").fill(password)
        action(one, "access-code")
        form.locator("[name=verification_code]").fill(message())
        shot(one, "c01-mobile-registration")
        submitLogin(one)
        expect(form.locator("h1")).to_contain_text("用户登录")
        login(one, password)
        print("C01 registered a verified customer", flush=True)
        admin.reload(wait_until="networkidle")
        action(admin, "access-support")
        admin.locator("#sheet [name=reason]").fill("Check subscription status")
        confirm(admin)
        expect(admin.locator(".portal-support")).to_contain_text(email)
        expect(admin.locator(".portal-support")).to_contain_text("只读诊断")
        expect(admin.locator("[data-do=security]")).to_have_count(0)
        shot(admin, "c05-support")
        one.reload(wait_until="networkidle")
        expect(one.locator(".portal-identity")).to_contain_text(email)
        action(admin, "access-leave")
        expect(admin).to_have_url(origin + "/admin#commerce")
        expect(admin.locator("#commerce")).to_be_visible()
        print("C05 real portal with support banner, customer not signed out", flush=True)
        two = session(browser)
        login(two, password)
        action(one, "refresh")
        expect(form).to_be_visible()
        action(two, "logout")
        expect(two.locator("#portal-login")).to_be_visible()
        print("C04 second browser took over the customer login", flush=True)
        action(one, "access-forgot")
        reset = one.locator("#sheet")
        reset.locator("[name=email]").fill(email)
        action(one, "access-code")
        reset.locator("[name=verification_code]").fill(message())
        reset.locator("[name=password]").fill(password + "-reset")
        shot(one, "c03-mobile-reset")
        confirm(one)
        expect(reset).to_be_hidden()
        login(one, password + "-reset")
        print("C03 verified email reset and subsequent sign-in succeeded", flush=True)
        assert not errors, errors
    finally:
        browser.close()
