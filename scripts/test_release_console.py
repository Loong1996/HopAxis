"""Verify the distribution UI and static server without executing downloaded scripts."""
import argparse
from contextlib import ExitStack
import hashlib
from pathlib import Path
import secrets
import socket
import subprocess
import tempfile
import time
from urllib.parse import urlsplit
from playwright.sync_api import expect, sync_playwright
from test_ui import running, spare_port, launch

ROOT=Path(__file__).resolve().parents[1]

def digest(b):
    return hashlib.sha256(b).hexdigest()

def check(pw, engine, binary, origin, password, pin):
    browser=launch(pw,engine)
    try:
        page=browser.new_page(ignore_https_errors=True,locale="zh-CN",
                              viewport={"width":360 if engine=="webkit" else 1280,"height":824})
        page.set_default_timeout(9000)
        page.route("**/*", lambda r: r.continue_() if r.request.url.startswith(origin+"/") else r.abort())
        req=page.request
        assert req.get(origin+"/api/v2/releases").status==401
        assert req.get(origin+"/releases/dev/not-for-download.txt").status==404
        assert req.post(origin+"/releases/dev/install.sh").status in (403,405)
        part=req.get(origin+"/releases/dev/install.sh",headers={"Range":"bytes=0-8"})
        assert part.status==206 and part.body()==b"#!/bin/sh"
        assert digest(req.get(origin+"/releases/dev/SHA256SUMS").body())==pin
        files=ROOT/"internal/dashboard"
        names=[files/"index.html",*(p for p in (files/"assets").rglob("*") if p.suffix in (".js",".svg",".css"))]
        manifest="".join(digest(p.read_bytes())+"  "+p.relative_to(files).as_posix()+"\n" for p in sorted(names))
        for res in [req.head(origin+"/admin"),req.get(origin+"/admin")]:
            assert res.headers["x-hopaxis-ui-sha256"]==digest(manifest.encode())
        page.goto(origin+"/admin#apps")
        page.fill("#password",password)
        page.click("#login [type=submit]")
        page.click("[data-do=apps-downloads]")
        expect(page.locator('[name=releaseHost]')).to_have_value("")
        expect(page.locator("#mirror-command")).to_have_count(0)
        page.locator('[name=releaseHost]').fill(origin)
        expect(page.locator("#mirror-command")).to_have_count(0)
        page.locator('[name=releaseTunnel]').check()
        page.select_option("#sheet select[name=release]","v2.0.0")
        expect(page.locator("#mirror-command")).to_have_count(0)
        page.select_option("#sheet select[name=release]","dev")
        for role in ["node","controller","docker"]:
            page.select_option("#sheet select[name=role]",role)
            body=page.locator("#mirror-command").input_value()
            assert origin+"/releases/dev/" in body and pin in body and "HOPAXIS_MIRROR_ONLY=1" in body
            assert "github.com" not in body and " -k " not in body
            subprocess.run(["sh","-n"],input=body,text=True,check=True)
            assert page.evaluate("document.documentElement.scrollWidth<=innerWidth")
        print("PASS",engine,"UI bundle digest, range, disabled legacy commands, pinned installs and image load")
    finally:
        browser.close()

def exercise(binary):
    with ExitStack() as stack:
        temp=Path(stack.enter_context(tempfile.TemporaryDirectory()))
        public=temp/"public"
        for version in ["dev","v2.0.0"]:
            folder=public/version
            folder.mkdir(parents=True)
            assets={"load-image.sh":ROOT/"deploy/docker/load-image.sh","install.sh":ROOT/"install.sh","compose.yaml":ROOT/"compose.yaml"}
            for name,p in assets.items():
                (folder/name).write_bytes(p.read_bytes() if version=="dev" else b"#!/bin/sh\nexit 2\n")
            raw="".join(digest((folder/k).read_bytes())+"  "+k+"\n" for k in assets).encode()
            (folder/"SHA256SUMS").write_bytes(raw)
            if version=="dev":
                pin=digest(raw)
                (folder/"not-for-download.txt").write_text("unlisted")
        password=secrets.token_hex(16)
        port=spare_port(socket.AF_INET)
        origin=f"https://127.0.0.1:{port}"
        stack.enter_context(running(binary,["controller","--profile","light","--release-dir",public,"--data",temp/"db","--listen",urlsplit(origin).netloc],HOPAXIS_ADMIN_PASSWORD=password))
        for _ in range(160):
            try:
                with socket.create_connection(("127.0.0.1",port),timeout=.1):
                    break
            except OSError:
                time.sleep(.05)
        with sync_playwright() as pw:
            for engine in ("chromium","webkit"):
                check(pw,engine,binary,origin,password,pin)

if __name__=="__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary",type=Path,required=True)
    exercise(parser.parse_args().binary.resolve())
