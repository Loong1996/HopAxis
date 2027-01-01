"""Exercise Windows desktop DPI compensation and user zoom without changing system settings."""

import argparse
import secrets
import socket
import tempfile
from pathlib import Path
from playwright.sync_api import expect, sync_playwright
from test_ui import launch, running, spare_port
from test_channel_listeners import wait, reachable

USER_AGENT = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/141.0.0.0 Safari/537.36"


def measure(page, selector):
    return page.locator(selector).first.evaluate("""e => {
        const r=e.getBoundingClientRect()
        return {width:r.width*devicePixelRatio, height:r.height*devicePixelRatio, top:r.top*devicePixelRatio,
         zoom:parseFloat(getComputedStyle(document.documentElement).zoom),
         outer:outerWidth, inner:innerWidth,
         overflow:document.documentElement.scrollWidth-document.documentElement.clientWidth}
    }""")


def exercise(options):
    with tempfile.TemporaryDirectory() as tmp, sync_playwright() as pw:
        port = spare_port(socket.AF_INET)
        addr = f"127.0.0.1:{port}"
        origin = "https://" + addr
        password = secrets.token_urlsafe(22)
        with running(
            options.binary.resolve(),
            ["controller", "--data", tmp, "--listen", addr],
            HOPAXIS_ADMIN_PASSWORD=password,
        ):
            wait(lambda: reachable(port), "controller")
            browser = launch(pw, "chromium")
            base = None
            for factor in (1, 1.25, 1.5, 1.75, 2):
                page = browser.new_page(
                    viewport={"width": round(2560 / factor), "height": round(1440 / factor)},
                    device_scale_factor=factor,
                    reduced_motion="reduce",
                    user_agent=USER_AGENT,
                    locale="zh-CN",
                    ignore_https_errors=True,
                    service_workers="block",
                )
                page.set_default_timeout(8500)
                page.goto(origin + "/admin#secure-channels", wait_until="networkidle")
                stats = measure(page, "#login")
                print(factor, stats, flush=True)
                if base is None:
                    base = stats
                assert abs(stats["zoom"] * factor - 1) < 0.015 and stats["overflow"] <= 1
                assert abs(stats["width"] - base["width"]) < 4 and abs(stats["top"] - base["top"]) < 5
                if factor == 2:
                    page.locator("[data-language]").first.click()
                    fit = page.locator("#language-picker [name=fitWindows]")
                    expect(fit).to_be_checked()
                    fit.uncheck()
                    page.locator("#language-picker button[type=submit]").click()
                    page.reload(wait_until="networkidle")
                    assert measure(page, "#login")["zoom"] == 1
                    page.locator("[data-language]").first.click()
                    fit.check()
                    page.locator("#language-picker button[type=submit]").click()
                    page.wait_for_function("Number(document.documentElement.style.zoom)===0.5")
                page.locator("#password").fill(password)
                page.locator("#login button[type=submit]").click()
                edit = page.locator('[data-record-action="listeners"]')
                edit.click()
                expect(page.locator("#sheet")).to_be_visible()
                page.evaluate(
                    "() => Promise.all(document.querySelector('#sheet').getAnimations().map(a=>a.finished))"
                )
                expect(page.locator("#sheet button[type=submit]")).to_be_in_viewport()
                sidebar = measure(page, ".side-panel")
                assert sidebar["height"] > 1350, sidebar
                assert measure(page, "#sheet")["overflow"] <= 1
                if options.screenshots:
                    options.screenshots.mkdir(parents=True, exist_ok=True)
                    page.screenshot(path=options.screenshots / f"windows-{factor}.png", scale="css")
                page.goto(origin + "/portal", wait_until="networkidle")
                result = measure(page, "#portal-login")
                assert abs(result["zoom"] * factor - 1) < 0.015 and result["overflow"] <= 1, result
                if factor == 2:
                    # Simulate browser zoom on top of Windows scaling.
                    page.evaluate(
                        """()=>{Object.defineProperty(window,'outerWidth',{value:innerWidth*1.25})
                        Object.defineProperty(window,'devicePixelRatio',{value:2.5});window.dispatchEvent(new Event('resize'))}"""
                    )
                    page.wait_for_timeout(120)
                    assert abs(measure(page, "#portal-login")["zoom"] - 0.5) < 0.01
                page.close()
            browser.close()
            print("PASS Windows desktop scaling, sign-in, opt-out, listeners, portal and browser zoom")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--screenshots", type=Path)
    exercise(parser.parse_args())
