#!/usr/bin/env python3
"""Prove native root compatibility with a real published site and an older controller."""
import argparse
import base64
import http.client
import importlib.util
import json
from pathlib import Path
import ssl
import subprocess
import sys
import tempfile
import urllib.parse
import zipfile

from playwright.sync_api import sync_playwright

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts/bench_management"))
from cluster import Cluster

MARKER = "HopAxisMobile/1"
WEBVIEW = "Mozilla/5.0 AppleWebKit/605.1.15 " + MARKER
PRIVATE = "private-navigation-3761"


def compile_probe(work, apk):
    spec = importlib.util.spec_from_file_location("android_build", ROOT / "mobile/android/build.py")
    build = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(build)
    expected, digest = build.dashboard()
    with zipfile.ZipFile(apk) as archive:
        assert {k for k in archive.namelist() if k.startswith("assets/panel/")} == set(expected)
        panel = {k.removeprefix("assets/panel/"): archive.read(k) for k in expected}
        assert all(panel[k.removeprefix("assets/panel/")] == v for k, v in expected.items())
        dex = archive.read("classes.dex")
        assert digest.encode() in dex and MARKER.encode() in dex
    version = work / "PanelVersion.java"
    version.write_text('package io.hopaxis.mobile; final class PanelVersion { static final String SHA256 = "'
                       + digest + '"; }\n')
    java = ROOT / "mobile/android/src/main/java/io/hopaxis/mobile"
    subprocess.run(["javac", "--release", "8", "-encoding", "UTF-8", "-d", work, version,
                    java / "PanelBundle.java", java / "Controller.java",
                    ROOT / "mobile/tests/ConsoleRoot.java"], check=True)
    print("PASS APK and console fingerprint", len(expected), digest, flush=True)
    return digest, panel


def publish(lab, enabled):
    history = lab.api("site")
    site = history["draft"]
    site.update(enabled=enabled, title="Local published homepage",
                pages=[dict(id="private", name=PRIVATE, roles=["admin"], mode="window",
                            icon="globe", url="https://docs.example.org/guide")])
    change = dict(action="preview", version=history["version"], site=site)
    proof = lab.api("site", change)["proof"]
    lab.api("site", dict(change, proof=proof, action="publish"))


def check(lab, work, digest, published, legacy):
    host = urllib.parse.urlsplit(lab.origin)
    assert host.hostname == "127.0.0.1"
    conn = http.client.HTTPSConnection(host.hostname, host.port, timeout=15,
                                       context=ssl.create_default_context(cadata=lab.ca))
    try:
        legacy_path = "/admin"
        for method in ["HEAD", "GET"]:
            for ua in ["Browser/1", "HopAxisMobile/11", MARKER, WEBVIEW]:
                for path in ["/", "/admin"]:
                    conn.request(method, path, headers={"User-Agent": ua})
                    response = conn.getresponse()
                    raw = response.read()
                    pin = response.getheader("X-HopAxis-UI-SHA256")
                    assert not response.getheader("Set-Cookie") and PRIVATE.encode() not in raw
                    if legacy and path == "/admin" and response.status == 404:
                        # Pre-v2.3 fixtures predate /admin. Never pin a console to /.
                        assert not pin
                        legacy_path = "/"
                        continue
                    assert response.status == 200
                    assert "no-store" in response.getheader("Cache-Control")
                    assert (not raw) == (method == "HEAD")
                    if legacy:
                        assert pin and pin != digest
                    elif path == "/admin":
                        assert pin == digest
                        assert "Accept-Encoding" in response.getheader("Vary", "")
                        if raw:
                            assert raw == (ROOT / "internal/dashboard/index.html").read_bytes()
                    else:
                        assert not pin and "User-Agent" not in response.getheader("Vary", "")
                        if raw:
                            assert b"/assets/app.js" not in raw and b'href="/admin' not in raw
                            assert (b"/assets/home.js" if published else b"/assets/portal.js") in raw
        for path in (["state", "audit"] if legacy else ["state", "audit", "site"]):
            conn.request("GET", "/api/v2/" + path, headers={"User-Agent": MARKER})
            response = conn.getresponse()
            assert response.status == 401 and PRIVATE.encode() not in response.read()
        if published:
            conn.request("GET", "/api/v2/public/home", headers={"User-Agent": MARKER})
            response = conn.getresponse()
            public = json.loads(response.read())
            assert response.status == 200 and public["title"] == "Local published homepage"
            assert PRIVATE not in str(public)
    finally:
        conn.close()
    subprocess.run(["java", "-cp", work, "io.hopaxis.mobile.ConsoleRoot", lab.origin,
                    "online" if legacy else "local"], check=True, input=lab.ca.encode(), timeout=18)
    print("PASS public and admin GET/HEAD and guest denial", "legacy" if legacy else "site=" + str(published), flush=True)
    return legacy_path


def browser_check(lab, pw, published, admin="/admin", legacy=False, panel=None):
    pin = base64.b64encode(bytes.fromhex(lab.pin)).decode()
    browser = pw.chromium.launch(
        headless=True, chromium_sandbox=True,
        channel=None if Path(pw.chromium.executable_path).exists() else "chrome",
        args=["--no-proxy-server", "--disable-background-networking",
              "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
              "--ignore-certificate-errors-spki-list=" + pin])
    try:
        loaded, errors = set(), []

        def bundled(route):
            # Emulate WebView's intercepted top-level document and static
            # files. Never let HTTPS hide an incomplete embedded console.
            request = route.request
            path = request.url.removeprefix(lab.origin + "/")
            if path.startswith("api/v2/") or path == "assets/qinglan.png":
                return route.continue_()
            key = "index.html" if path == "admin" else path
            if request.method != "GET" or key not in panel:
                errors.append("request outside embedded panel")
                return route.abort()
            loaded.add(key)
            mime = {".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml"}
            headers = {"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff",
                       "Content-Security-Policy": "default-src 'none'; script-src 'self'; style-src 'self'; "
                       "img-src 'self'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'"}
            return route.fulfill(body=panel[key], content_type=mime[Path(key).suffix] + "; charset=utf-8", headers=headers)

        def visit(agent, path):
            context = browser.new_context(user_agent=agent, locale="zh-CN", service_workers="block",
                                    reduced_motion="reduce", viewport={"width": 390, "height": 844})
            context.set_default_timeout(18000)
            context.route("**/*", lambda route: route.continue_() if route.request.url.startswith(lab.origin + "/")
                       else route.abort())
            page = context.new_page()
            if panel and path == admin:
                page.route("**/*", bundled)
                page.on("pageerror", lambda error: errors.append(str(error)))
            page.goto(lab.origin + path, wait_until="networkidle")
            return page
        if not legacy:
            for agent in ["Browser/1", WEBVIEW]:
                public = visit(agent, "/#routes")
                if published:
                    assert public.locator(".hx-site-heading h1").inner_text() == "Local published homepage"
                else:
                    public.locator("#portal-login").wait_for()
                assert not public.locator('#login, a[href^="/admin"]').count()
                public.context.close()
        page = visit(WEBVIEW, admin)
        page.locator("#password").wait_for()
        state = "()=>fetch('/api/v2/state').then(r=>r.status)"
        assert page.evaluate(state) == 401
        if panel:
            assert "assets/react-dom.js" not in loaded
        page.locator("#password").fill(lab.admin)
        page.locator("#login [type=submit]").click()
        page.locator("#shell .console main").wait_for()
        assert page.evaluate(state) == 200
        assert urllib.parse.urlsplit(page.url).path == admin
        if panel:
            # The entry can re-export a split component. Verify that both
            # paths resolve to the very same function using only APK assets.
            assert page.evaluate("""async () => {
                const a = await import('/assets/admin-login.js')
                const b = await import('/assets/console.js')
                return typeof a.AdminLogin === 'function' && a.AdminLogin === b.AdminLogin
            }""")
            assert any(key.startswith("assets/view-") for key in loaded)
            assert {"index.html", "assets/app.js", "assets/console.js", "assets/react.js",
                    "assets/react-dom.js", "assets/react-root.js", "assets/admin-login.js"} <= loaded
            assert not errors, errors
            print("PASS bundled sign-in and authenticated React panel", len(loaded), "APK assets", flush=True)
        if not legacy:
            guest = page.context.new_page()
            guest.goto(lab.origin + "/#resources", wait_until="networkidle")
            guest.locator(".hx-site-heading h1" if published else "#portal-login").wait_for()
            assert not guest.locator("#login, #shell").count()
            assert page.evaluate(state) == 200
            guest.close()
        assert page.evaluate("""()=>fetch('/api/v2/logout',{method:'POST',headers:{
               'Content-Type':'application/json'},body:'{}'}).then(r=>r.status)""") == 200
        assert page.evaluate(state) == 401
        print("PASS browser console login, role separation and revocation", flush=True)
    finally:
        browser.close()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bin", type=Path, required=True, help="directory with old, next and agent")
    parser.add_argument("--apk", type=Path, required=True, help="freshly built internal APK")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="hopaxis-mobile-root-") as folder, sync_playwright() as pw:
        work = Path(folder)
        digest, panel = compile_probe(work, args.apk)
        with Cluster(args.bin) as lab:
            check(lab, work, digest, False, False)
            browser_check(lab, pw, False, panel=panel)
            publish(lab, True)
            check(lab, work, digest, True, False)
            browser_check(lab, pw, True)
            publish(lab, False)
            check(lab, work, digest, False, False)
        with Cluster(args.bin, controller="old") as legacy:
            legacy_admin = check(legacy, work, digest, False, True)
            browser_check(legacy, pw, False, legacy_admin, legacy=True)


if __name__ == "__main__":
    main()
