"""Real portal, private HTTPS widget and verification endpoint."""
import json
from pathlib import Path
import secrets
import sys
from playwright.sync_api import expect, sync_playwright

engine,origin,provider,root=json.load(sys.stdin)
password=secrets.token_urlsafe(24)
email="customer@fixture.test"
errors=[]
with sync_playwright() as pw:
    driver=getattr(pw,engine)
    opts={} if engine!="chromium" or Path(driver.executable_path).exists() else {"channel":"chrome"}
    browser=driver.launch(headless=True,**opts)
    try:
        # Playwright's block shim touches navigator.serviceWorker inside
        # opaque sandbox frames. Such access is already forbidden by the
        # browser. Observe any attempted registration in this fresh profile.
        page=browser.new_page(ignore_https_errors=True,locale="zh-CN",
                              viewport={"width":320,"height":840},reduced_motion="reduce")
        page.context.on("serviceworker",lambda worker:errors.append("unexpected worker"))
        page.set_default_timeout(9000)
        page.route("**/*",lambda r:r.continue_() if r.request.url.startswith(origin+"/")
                   or r.request.url==provider+"/assets/widget.js" else r.abort())
        page.on("pageerror",lambda e:errors.append(str(e)[:100]))
        page.goto(origin+"/portal",wait_until="networkidle")
        form=page.locator("#portal-login")
        form.locator("[data-do=switch]").click()
        def solve(which):
            frame=page.frame_locator("#portal-login iframe")
            expect(form.locator("iframe")).to_have_attribute("sandbox","allow-scripts")
            button=frame.locator("#"+which)
            button.focus()
            button.press("Enter")
            expect(form.locator(".access-captcha [role=status]")).to_contain_text(
                "验证失败" if which=="error" else "验证已完成")
        def submit():
            form.locator("[type=submit]").click()
            page.wait_for_selector("body:not(.busy)",state="attached")
        form.locator("[name=email]").fill(email)
        form.locator("[name=password]").fill(password)
        solve("error")
        assert not form.locator("[name=answer]").input_value()
        # Only the exact sandbox window may provide the answer.
        page.evaluate("""() => {window.postMessage({
          id:document.querySelector('[name=challenge]').value,token:'untrusted'
        },location.origin)}""")
        page.wait_for_timeout(40)
        assert not form.locator("[name=answer]").input_value()
        solve("offline")
        submit()
        expect(form.locator('#login-error')).to_contain_text("Cap")
        expect(form.locator("[name=answer]")).to_have_value("")
        solve("solve")
        submit()
        expect(form.locator("h1")).to_contain_text("用户登录")
        form.locator("[name=email]").fill(email)
        form.locator("[name=password]").fill("wrong-credential")
        submit()
        expect(form.locator("iframe")).to_be_visible()
        old=form.locator("[name=challenge]").input_value()
        form.locator('[data-do=access-refresh]').press("Enter")
        expect(form.locator("[name=challenge]")).not_to_have_value(old)
        solve("solve")
        assert page.evaluate("document.documentElement.scrollWidth<=innerWidth+1")
        if engine=="chromium":
            page.screenshot(path=Path(root)/(engine+"-cap-keyboard.png"),caret="initial")
        form.locator("[name=password]").fill(password)
        submit()
        expect(page.locator(".portal-identity")).to_contain_text(email)
        assert not errors,errors
        print("PASS keyboard-only widget, private iframe, foreign message ignored, offline verification denied, new challenge, register and login")
    finally:
        browser.close()
