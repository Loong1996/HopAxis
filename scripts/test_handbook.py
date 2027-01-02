#!/usr/bin/env python3
"""Exercise the offline guide and project-subdirectory hosting with no external requests."""
import argparse
import re
from contextlib import contextmanager
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
import threading

from playwright.sync_api import expect, sync_playwright
from test_ui import launch


@contextmanager
def serve(root):
    class Manual(SimpleHTTPRequestHandler):
        def do_GET(self):
            if not self.path.startswith("/HopAxis/"):
                return self.send_error(404)
            self.path = self.path.removeprefix("/HopAxis")
            super().do_GET()

        def log_message(self, *a):
            pass
    with ThreadingHTTPServer(("127.0.0.1", 0), lambda *a: Manual(*a, directory=str(root))) as http:
        thread = threading.Thread(target=http.serve_forever, daemon=True)
        thread.start()
        try:
            yield f"http://127.0.0.1:{http.server_port}/HopAxis/"
        finally:
            http.shutdown()
            thread.join()


def check(browser, origin, shots, tag):
    ctx = browser.new_context(viewport={"width": 1370, "height": 900}, locale="zh-CN", color_scheme="light")
    errors = []

    def permit(route):
        if route.request.url.startswith(origin):
            return route.continue_()
        errors.append(route.request.url)
        return route.abort()
    ctx.route("**/*", permit)
    p = ctx.new_page()
    p.set_default_timeout(6000)
    p.on("pageerror", lambda ex: errors.append(str(ex)))
    p.on("response", lambda res: errors.append(res.url) if res.status >= 400 else None)
    p.goto(origin+"index.html")
    find = p.locator
    expect(find("h1")).to_contain_text("安装 HopAxis")
    expect(find(".brand img")).to_have_attribute("src", "mark.svg")
    expect(find("#mode .moon")).to_be_visible()
    expect(find("#mode .sun")).to_be_hidden()
    if find(".branch-note").count():
        expect(find("nav .download")).to_have_attribute("href", re.compile(r"/HopAxis-handbook\.zip$"))
    expect(find("article img")).to_have_count(2)
    expect(find("article img").first).to_have_attribute("src", re.compile(r"setup-database-zh-CN\.png$"))
    expect(find("article img").last).to_have_attribute("src", re.compile(r"setup-welcome-zh-CN\.png$"))
    expect(find("pre").first).to_contain_text("install-panel-docker.sh")
    expect(find(".copy").first).to_be_visible()
    if shots:
        shots.mkdir(parents=True, exist_ok=True)
        p.screenshot(path=shots/(tag+"-zh.png"))
    find(".copy").first.click()
    expect(find(".copy").first).to_have_text(re.compile("已复制|已选中"))
    p.keyboard.press("Control+k")
    find("#query").fill("HOPAXIS_DB_DSN_FILE")
    expect(find("#results a").first).to_contain_text("故障排查")
    p.keyboard.press("Enter")
    expect(find("article h1")).to_contain_text("故障排查")
    find(".lang").click()
    expect(find("article h1")).to_contain_text("Troubleshoot")
    p.set_viewport_size({"width": 360, "height": 790})
    find("#menu").click()
    find('nav a[href="plans.html"]').click()
    expect(find("main h1")).to_contain_text("customers")
    expect(find("article img")).to_have_attribute("src", re.compile(r"self-service-en\.png$"))
    find("article img").scroll_into_view_if_needed()
    p.wait_for_function("document.querySelector('article img').naturalWidth>0")
    find("#mode").click()
    expect(find("html")).to_have_attribute("data-mode", "dark")
    expect(find("#mode .sun")).to_be_visible()
    expect(find("#mode .moon")).to_be_hidden()
    p.evaluate("window.scrollTo(0,0)")
    if shots:
        p.screenshot(path=shots/(tag+"-en.png"))
    p.set_viewport_size({"width": 320, "height": 680})
    for path in ("reference/portal.html", "en/index.html", "en/reference.html", "reference/api.html", "maintenance.html"):
        p.goto(origin+path)
        assert p.evaluate("document.documentElement.scrollWidth<=innerWidth"), path
    # The catalog filter is entirely local, including with a file: origin.
    p.goto(origin+"en/reference.html")
    find("#filter").fill("selfservice")
    expect(find(".catalog li:visible").first).to_contain_text("selfservice")
    assert int(find("#count").inner_text().split("/")[0]) > 0
    find("#filter").fill("no-such-article-xyz")
    expect(find(".catalog li:visible")).to_have_count(0)
    find("#filter").press("/")
    expect(find("#lookup")).to_be_hidden()
    find("#filter").fill("")

    # Both sizes are captured from the same synthetic loopback inventory.
    p.goto(origin+"route.html")
    find("article picture img").scroll_into_view_if_needed()
    p.wait_for_function("document.querySelector('picture img').currentSrc.endsWith('classic-mobile-zh-CN.png')")
    p.goto(origin+"en/route.html")
    image = find("article picture img")
    image.scroll_into_view_if_needed()
    p.wait_for_function("document.querySelector('picture img').currentSrc.endsWith('classic-mobile-en.png')")
    image.click()
    expect(find("#photo")).to_be_visible()
    expect(find("#photo img")).to_have_attribute("src", re.compile("classic-mobile-en.png$"))
    p.keyboard.press("Escape")
    expect(find("#photo")).to_have_count(0)
    expect(find(".image-link").first).to_be_focused()
    find(".contents summary").click()
    find(".contents a").first.click()
    assert not find(".contents").evaluate("el=>el.open")
    find("#menu").click()
    p.keyboard.press("Escape")
    expect(find("#menu")).to_be_focused()
    expect(find("#nav")).to_be_hidden()
    p.set_viewport_size({"width": 1370, "height": 900})
    image.scroll_into_view_if_needed()
    p.wait_for_function("document.querySelector('picture img').currentSrc.endsWith('classic-desktop-en.png')")
    assert p.evaluate("!document.getElementById('main').inert")
    if shots:
        p.screenshot(path=shots/(tag+"-routes.png"))
    find("#search").click()
    find("#query").fill("Read the overview")
    expect(find("#results a").first).to_have_attribute("href", re.compile("route.html#read-the-overview$"))
    p.keyboard.press("Enter")
    expect(find("#lookup")).to_be_hidden()
    expect(p).to_have_url(re.compile("route.html#read-the-overview$"))
    find("#search").click()
    find("#query").fill("<img onerror=throw>")
    expect(find("#results p")).to_be_visible()
    p.keyboard.press("Escape")
    expect(find("#lookup")).not_to_be_visible()
    ctx.close()
    assert not errors, errors
    print("PASS", tag, "offline navigation, section search, code copy, mobile, responsive images, catalog, appearance")


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("out", type=Path)
    cli.add_argument("--shots", type=Path)
    cli.add_argument("--browser", choices=["chromium", "webkit", "both"], default="both")
    a = cli.parse_args()
    logo = Path(__file__).resolve().parents[1] / "internal/dashboard/assets/logo.svg"
    assert (a.out / "mark.svg").read_bytes() == logo.read_bytes()
    assert not (a.out / "mist.svg").exists()
    with serve(a.out.resolve()) as home, sync_playwright() as pw:
        for name in ("chromium", "webkit") if a.browser == "both" else [a.browser]:
            engine = launch(pw, name)
            try:
                check(engine, home, a.shots, name+"-www")
                check(engine, a.out.resolve().as_uri()+"/", None, name+"-file")
            finally:
                engine.close()
