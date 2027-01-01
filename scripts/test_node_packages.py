#!/usr/bin/env python3
"""Exercise real controller distribution tasks with isolated loopback HTTPS mirrors.

Use a freshly cross-compiled Linux amd64 binary, or pass --sha256 together
with the Linux binary from a complete release to preserve its real manifest.
No downloaded code is executed and no system CA, service or external mirror
is modified.
"""
import argparse
import contextlib
import hashlib
import http.client
import http.server
import json
from pathlib import Path
import secrets
import socket
import ssl
import subprocess
import tempfile
import threading
import time
from urllib.parse import urlsplit
import zipfile

from playwright.sync_api import expect, sync_playwright
from test_ui import launch, menu_item, running, spare_port

ROOT = Path(__file__).resolve().parents[1]


def digest(b):
    return hashlib.sha256(b).hexdigest()


def build_release(directory, binary, release_pin):
    src = {
        "hopaxis-linux-amd64": binary,
        "install.sh": ROOT / "install.sh",
        "join-node.sh": ROOT / "scripts/join-node.sh",
        "hopaxis-node.service": ROOT / "deploy/systemd/hopaxis-node.service",
    }
    directory.mkdir()
    if release_pin:
        # Limit this mirror to the native amd64 selection. Keep the complete
        # signed/pinned manifest exactly as distributed, including other arches.
        assert binary.name == "hopaxis-linux-amd64"
        raw = (binary.parent / "SHA256SUMS").read_bytes()
        assert digest(raw) == release_pin, "unapproved release manifest"
        approved = {name.removeprefix("*").removeprefix("./"): checksum
                    for checksum, name in (line.split() for line in raw.decode().splitlines() if line.strip())}
        companions = ["setup-bbr.sh", "hopaxis-tools-linux-amd64.tar.gz"]
        if "hopaxis-manage-linux.py" in approved:
            companions += ["hopaxis-manage-linux.py", "hopaxis-manage.sh", "install-panel-docker.sh"]
        for name in [*src, *(n for n in companions if n in approved)]:
            artifact = binary.parent / name
            assert artifact.is_file() and not artifact.is_symlink(), name
            body = artifact.read_bytes()
            assert digest(body) == approved[name], name
            (directory / name).write_bytes(body)
        (directory / "SHA256SUMS").write_bytes(raw)
        return release_pin
    body = ""
    for name, item in src.items():
        data = item.read_bytes()
        (directory / name).write_bytes(data)
        body += f"{digest(data)}  {name}\n"
    raw = body.encode()
    (directory / "SHA256SUMS").write_bytes(raw)
    return digest(raw)


@contextlib.contextmanager
def mirrors(directory, files, records):
    ca, key = directory / "ca.crt", directory / "key.pem"
    config = directory / "openssl.cnf"
    config.write_text("[req]\nprompt=no\ndistinguished_name=dn\nx509_extensions=ext\n"
                      "[dn]\nCN=127.0.0.1\n[ext]\nsubjectAltName=IP:127.0.0.1\n"
                      "basicConstraints=critical,CA:TRUE\n")
    subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
                    "-days", "1", "-config", config, "-out", ca, "-keyout", key],
                   cwd=directory, check=True, capture_output=True)

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            path = urlsplit(self.path)
            records.append((self.command, path.path))
            if self.headers.get("Cookie") or self.headers.get("Authorization") or path.query:
                return self.send_error(403)
            if path.path.startswith("/broken/"):
                self.send_response(302)
                self.send_header("Location", "/forbidden")
                self.end_headers()
                return
            filename = path.path.removeprefix("/approved/dev/")
            if "/" in filename or filename.startswith(".") or not (files / filename).is_file():
                return self.send_error(404)
            data = (files / filename).read_bytes()
            self.send_response(200)
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def log_message(self, *args):
            pass

    with http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
        tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        tls.load_cert_chain(ca, key)
        server.socket = tls.wrap_socket(server.socket, server_side=True)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield f"https://127.0.0.1:{server.server_port}", ca
        finally:
            server.shutdown()
            thread.join(timeout=5)


def exercise(args, engine, pw):
    with contextlib.ExitStack() as stack:
        work = Path(stack.enter_context(tempfile.TemporaryDirectory(dir=args.work)))
        dist = work / "release"
        pin = build_release(dist, args.linux, args.sha256)
        print("Using manifest", pin)
        records = []
        mirror, ca = stack.enter_context(mirrors(work, dist, records))
        port = spare_port(socket.AF_INET)
        host = f"127.0.0.1:{port}"
        origin = f"https://{host}"
        password = secrets.token_urlsafe(24)
        controller = stack.enter_context(running(
            args.binary, ["controller", "--listen", host, "--data", work / "data",
                          "--profile", "light",
                          "--node-package-sources", mirror + "/approved," + mirror + "/broken"],
            HOPAXIS_ADMIN_PASSWORD=password, HOPAXIS_NODE_PACKAGE_CA_FILE=str(ca)))
        for _ in range(150):
            if controller.poll() is not None:
                raise RuntimeError("isolated controller stopped")
            try:
                with socket.create_connection(("127.0.0.1", port), timeout=.2):
                    break
            except OSError:
                time.sleep(.05)
        browser = launch(pw, engine)
        stack.callback(browser.close)
        page = browser.new_page(ignore_https_errors=True, locale="zh-CN",
                                viewport={"width": 1390, "height": 980}, reduced_motion="reduce")
        page.set_default_timeout(15000)
        errors = []
        page.on("pageerror", lambda e: errors.append(str(e)))
        page.on("request", lambda req: errors.append(req.url)
                if not req.url.startswith(origin + "/") else None)
        page.route("**/*", lambda r: r.continue_() if r.request.url.startswith(origin + "/") else r.abort())
        loc = page.locator
        sheet = loc("#sheet")

        def shot(name):
            if args.screenshots and engine == "chromium":
                args.screenshots.mkdir(parents=True, exist_ok=True)
                page.screenshot(path=args.screenshots / f"node-packages-{name}.png",
                                full_page=name=="desktop", caret="initial")

        def data():
            reply = page.request.get(origin + "/api/v2/node-packages")
            assert reply.status == 200, reply.status
            return reply.json()

        def layout():
            overflow = page.evaluate("""Array.from(document.querySelectorAll(
                'html,main,#node-packages,.pkg-entry,dialog[open],dialog[open] .sheet-body'))
                .filter(x=>x.scrollWidth>x.clientWidth+1)
                .map(x=>x.tagName+' '+x.className+' '+x.scrollWidth+'/'+x.clientWidth)""")
            assert not overflow, overflow

        def click(action, key=""):
            if action == "page":
                menu_item(page, key).click()
                return
            suffix = f'[data-id="{key}"]' if key else ""
            loc(f'[data-do="{action}"]{suffix}:visible').first.click()

        def submit():
            loc('#sheet [type="submit"]').click()
            page.wait_for_selector("body:not(.busy)", state="attached")
            if loc("#sheet-error:visible").count():
                raise AssertionError(page.inner_text("#sheet-error"))

        def run(action, files=None):
            prior = data().get("job", {}).get("id")
            if action == "clean":
                click("pkg-clean", pin)
            else:
                click("pkg-action", action)
                if action != "verify":
                    if files:
                        loc('#sheet input[type="file"]').set_input_files(files)
                    layout()
                    submit()
            expect(loc("#sheet-title")).to_have_text("核对分发操作")
            layout()
            loc("#sheet [name=confirm]").check()
            submit()
            expect(sheet).not_to_be_visible()
            for _ in range(250):
                job = data().get("job", {})
                if job.get("id") != prior and job.get("status") in ("succeeded", "failed"):
                    assert job["status"] == "succeeded", job
                    break
                page.wait_for_timeout(100)
            else:
                raise AssertionError(("job not completed", job, errors))
            expect(loc("#pkg-job")).to_contain_text("已完成")
            layout()
            return job

        def public(name, start=None, status=200):
            ctx = ssl.create_default_context(cafile=str(work / "data/controller-ca.pem"))
            c = http.client.HTTPSConnection("127.0.0.1", port, timeout=12, context=ctx)
            try:
                headers = {"Range": start} if start else {}
                c.request("GET", f"/node-packages/{pin}/dev/{name}", headers=headers)
                res = c.getresponse()
                assert res.status == status, (name, res.status)
                return res.read()
            finally:
                c.close()

        def check_controller_fallback():
            # The mirror uses another port and a distinct CA. Only the
            # verified cache on this controller may get its built-in CA.
            click("pkg-settings")
            loc("#sheet [name=prefer_mirrors]").check()
            loc("#sheet [name=confirm]").check()
            submit()
            expect(sheet).not_to_be_visible()
            cache = origin + "/node-packages/" + pin
            roots = [mirror + "/approved", cache]
            release = data()["releases"][0]
            assert release["kind"] == "remote" and release["mirrors"] == roots
            catalog = {"nodes": [{"id": "ix", "name": "测试节点", "address": "127.0.0.1"}]}
            plans = origin + "/api/v2/plans"
            plan = page.request.post(plans, data={"revision": 0, "catalog": catalog})
            assert plan.ok, plan.status
            apply = page.request.post(plans + "/" + plan.json()["id"] + "/apply", data={})
            assert apply.ok, apply.status
            click("refresh")
            click("page", "resources")
            click("enroll", "ix")
            pem = (work / "data/controller-ca.pem").read_text().strip()
            mirror_pem = ca.read_text().strip()

            def recipe(authorized, expected):
                command = loc("#join-recipe").input_value()
                assert "export HOPAXIS_MIRRORS='" + ",".join(expected) + "'" in command
                assert (pem in command) == authorized
                assert "export HOPAXIS_PANEL_ORIGIN='" + (origin if authorized else "") + "'" in command
                assert "PRIVATE KEY" not in command and mirror_pem not in command

            # Both saved URLs point back to the local test browser. An
            # unrelated new node can use the direct management hostname,
            # but its HTTPS download must not inherit the loopback CA.
            direct = "https://edge-panel.example.org:9800"
            cdn = "https://files.example.org/dist"
            suffix = "/node-packages/" + pin
            loc("#sheet [name=manager]").fill(direct)
            recipe(False, [direct + suffix])
            expect(loc("#sheet [name=localTunnel]")).not_to_be_checked()
            loc("#join-advanced summary").click()
            loc("#sheet [name=joinDownload]").fill("http://invalid.test")
            expect(loc("#join-recipe")).to_have_count(0)
            expect(loc("#join-command")).to_contain_text("本次下载地址无效")
            expect(loc("[data-join-source=official]")).to_have_count(0)
            loc("[data-join-source=manager]").click()
            recipe(False, [direct + suffix])
            loc("#sheet [name=joinDownload]").fill(cdn)
            recipe(False, [cdn + suffix])
            loc("#sheet [name=joinDownload]").fill("https://localhost")
            loc("[data-join-source=clear]").click()
            recipe(False, [direct + suffix])
            assert data()["settings"]["public_url"] == origin
            loc("#sheet [name=manager]").fill(origin)
            loc("#sheet [name=localTunnel]").check()
            recipe(True, roots)
            loc("#sheet [name=joinSystemCA]").check()
            recipe(False, roots)
            loc("#sheet [name=joinSystemCA]").uncheck()
            recipe(True, roots)
            if not loc("#sheet [name=source]").is_visible():
                loc("#join-files > summary").click()
            loc("#sheet [name=source]").select_option("mirror")
            loc("#sheet [name=mirrorRoot]").fill(cache)
            recipe(False, [cache])
            click("close")
            click("page", "node-packages")

        page.goto(origin + "/admin#node-packages", wait_until="networkidle")
        loc("#password").fill(password)
        loc('#login [type="submit"]').click()
        expect(loc("#node-packages")).to_contain_text("尚未就绪")
        layout()
        click("pkg-settings")
        loc("#sheet [name=version]").fill("dev")
        loc("#sheet [name=digest]").fill(pin)
        # The browser and the incoming node are different machines.
        expect(loc("#pkg-here")).to_have_count(0)
        loc("#sheet [name=public_url]").fill(origin)
        expect(loc("#pkg-loopback")).to_be_visible()
        loc('#pkg-roots [data-do="pkg-up"]').last.click()
        expect(loc('#sheet [name=mirror_only]')).to_be_disabled()
        loc("#sheet [name=confirm]").check()
        layout()
        submit()
        expect(sheet).not_to_be_visible()
        assert data()["settings"]["mirrors"] == [mirror + "/broken", mirror + "/approved"]
        assert records == []
        run("test")
        assert data()["releases"][0]["kind"] == "remote"
        assert data()["releases"][0]["mirrors"] == [mirror + "/approved"]
        job = run("prepare")
        assert job["failures"]
        assert all(path.startswith(("/approved/dev/", "/broken/dev/")) for _, path in records), records
        cached = data()["releases"][0]
        assert cached["kind"] == "cache"
        assert cached["native"] == ["amd64"]
        assert cached["mirrors"][0] == origin + "/node-packages/" + pin
        assert digest(public("SHA256SUMS")) == pin
        assert public("hopaxis-linux-amd64", "bytes=0-3", 206) == b"\x7fELF"
        public("controller.db", status=404)
        n = len(records)
        job = run("prepare")
        assert job["reused"] == len(list(dist.iterdir())) and len(records) == n, (job, records)
        run("verify")
        shot("desktop")
        page.set_viewport_size({"width": 360, "height": 820})
        page.emulate_media(color_scheme="dark")
        layout()
        shot("mobile")
        loc(".pkg-platform").first.evaluate("el => el.scrollIntoView({block:'center'})")
        shot("mobile-files")
        click("pkg-details")
        layout()
        click("close")
        run("clean")
        public("join-node.sh", status=404)
        assert data()["cache"] == []
        if engine == "chromium":
            bundle = work / "offline.zip"
            with zipfile.ZipFile(bundle, "w", compression=zipfile.ZIP_DEFLATED) as z:
                for file in dist.iterdir():
                    z.write(file, file.name)
            files = [bundle]
        else:
            files = list(dist.iterdir())
        run("import", files)
        assert len(records) == n
        for item in dist.iterdir():
            assert public(item.name) == item.read_bytes(), item
        page.set_viewport_size({"width": 1390, "height": 980})
        check_controller_fallback()
        assert len(records) == n
        page.set_viewport_size({"width": 360, "height": 820})
        page.evaluate("localStorage.setItem('hopaxis-language','en')")
        page.reload(wait_until="networkidle")
        expect(loc("[data-upgrade-cache]")).to_contain_text("Node upgrade cache")
        expect(loc("[data-upgrade-cache]")).to_contain_text("Node / amd64")
        expect(loc("#node-packages")).to_contain_text("Packages for new nodes")
        expect(loc("#node-packages")).to_contain_text("Cache usage")
        layout()
        click("pkg-settings")
        expect(loc("#sheet")).to_contain_text("Distribution settings")
        expect(loc("#sheet")).to_contain_text("Pinned release version")
        layout()
        shot("mobile-en")
        click("close")
        assert not errors, errors
        if args.screenshots:
            args.screenshots.mkdir(parents=True, exist_ok=True)
            (args.screenshots / f"node-packages-{engine}-requests.json").write_text(
                json.dumps(records, indent=2) + "\n")
        print("PASS", engine, "strict TLS fallback, verification, cache reuse, cleanup,"
              " offline import, anonymous Range GET, scoped controller CA, desktop and mobile layout")


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--binary", type=Path, required=True)
    p.add_argument("--linux", type=Path, required=True)
    p.add_argument("--sha256", help="independent SHA-256 of SHA256SUMS beside --linux")
    p.add_argument("--work", type=Path, default=ROOT/"bin/node-packages-qa")
    p.add_argument("--screenshots", type=Path)
    p.add_argument("--browser", choices=["webkit", "chromium", "both"], default="both")
    options = p.parse_args()
    options.binary = options.binary.resolve()
    options.linux = options.linux.resolve()
    options.work = options.work.resolve()
    options.work.mkdir(parents=True, exist_ok=True)
    with sync_playwright() as playwright:
        for browser_name in (["chromium", "webkit"] if options.browser == "both" else [options.browser]):
            exercise(options, browser_name, playwright)
