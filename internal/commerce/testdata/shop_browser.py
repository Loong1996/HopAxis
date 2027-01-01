"""Exercise real checkouts without leaving the temporary TLS origin."""
import json
from pathlib import Path
import sys
from contextlib import contextmanager
from playwright.sync_api import sync_playwright, expect

engine, origin, admin_cookie, user_cookie, plan, root = json.load(sys.stdin)
root = Path(root)
errors = []


def open_tab(page, name):
    item = page.locator(f'#portal-nav [data-do=tab][data-id="{name}"]')
    group = item.locator("xpath=ancestor::*[@role='group'][1]")
    if not item.is_visible():
        group.locator('.menu-toggle').click()
    item.click()


def session(driver, admin):
    ctx = driver.new_context(ignore_https_errors=True, service_workers="block", locale="zh-CN",
                             viewport={"width": 1300 if admin else 320, "height": 890},
                             color_scheme="light" if admin else "dark", reduced_motion="reduce")
    ctx.add_cookies([dict(name="__Host-hopaxis" if admin else "__Host-hopaxis-user",
                          value=admin_cookie if admin else user_cookie, url=origin+"/",
                          secure=True, httpOnly=True, sameSite="Strict")])
    ctx.route("**/*", lambda route: route.continue_() if route.request.url.startswith(origin+"/") else route.abort())
    page = ctx.new_page()
    page.on("pageerror", lambda err: errors.append(str(err)))
    page.set_default_timeout(7000)
    page.goto(origin+("/admin#commerce" if admin else "/portal"), wait_until="networkidle")
    return page


def action(page, name):
    expect(page.locator("body.busy")).to_have_count(0)
    page.locator(f'[data-do="{name}"]').first.click()


def apply(page):
    expect(page.locator("body.busy")).to_have_count(0)
    page.locator("#sheet [type=submit]").click()


def screenshot(page, name):
    assert page.evaluate("document.documentElement.scrollWidth<=innerWidth+1"), name
    page.screenshot(path=str(root/f"{engine}-{name}.png"), full_page=True)


@contextmanager
def shop():
    with sync_playwright() as pw:
        driver = getattr(pw, engine)
        opts = {} if engine != "chromium" or Path(driver.executable_path).exists() else {"channel": "chrome"}
        browser = driver.launch(headless=True, **opts)
        try:
            yield session(browser, True), session(browser, False)
            assert not errors, errors
        finally:
            browser.close()
