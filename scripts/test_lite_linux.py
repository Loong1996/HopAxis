#!/usr/bin/env python3
"""用临时 Linux 进程或一次性容器校验精简包。只接触本机回环和脚本创建的合成数据。"""
from contextlib import contextmanager
import argparse
import gzip
import hashlib
import http.cookiejar
import json
import os
from pathlib import Path
import secrets
import socket
import ssl
import subprocess
import tempfile
import time
import urllib.error
import urllib.request

from fixture_setup import finish_installation

ARCH = {"aarch64": "arm64", "arm64": "arm64", "x86_64": "amd64", "armv7l": "armv7"}


def command(*args, **kw):
    return subprocess.check_output(list(args), text=True, timeout=40, **kw).strip()


@contextmanager
def service(packages, binary, password, version, folder, container):
    env = {k: v for k, v in os.environ.items() if not k.startswith("HOPAXIS_")}
    env.update(HOPAXIS_ADMIN_PASSWORD=password, HOPAXIS_PROFILE="light")
    if container:
        local = command("docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
        assert local.startswith("unix://") and not os.getenv("DOCKER_HOST"), "需要本机 Docker"
        cid = command("docker", "run", "-d", "--rm", "--read-only", "--user", "65534:65534",
                      "--pull=never", "--cap-drop=ALL", "--security-opt=no-new-privileges",
                      "--tmpfs", "/tmp:rw,exec,nosuid,nodev,size=180m,mode=1777",
                      "--mount", f"type=bind,src={packages},dst=/packages,readonly",
                      "-p", "127.0.0.1::19244", "-e", "HOPAXIS_ADMIN_PASSWORD", "-e", "HOPAXIS_PROFILE",
                      "-e", "HOPAXIS_MODULE_DIR=/packages", "alpine:3.24", "/packages/" + binary.name,
                      "controller", "--listen", "0.0.0.0:19244", "--data", "/tmp/hopaxis", env=env)
        try:
            addr = command("docker", "port", cid, "19244/tcp")
            assert addr.startswith("127.0.0.1:")
            assert command("docker", "exec", cid, "/packages/" + binary.name, "version") == version
            def damage():
                command("docker", "exec", cid, "chmod", "0700", "/tmp/hopaxis/native-modules/" + version + "/dns")
            yield "https://" + addr, damage
        finally:
            subprocess.run(["docker", "rm", "-f", cid], stdout=subprocess.DEVNULL, check=False, timeout=20)
    else:
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            addr = "127.0.0.1:" + str(sock.getsockname()[1])
        assert command(binary, "version") == version
        env["HOPAXIS_MODULE_DIR"] = str(packages)
        data = folder / "data"
        child = subprocess.Popen([binary, "controller", "--listen", addr, "--data", data], env=env,
                                 stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL)
        try:
            def damage():
                (data / "native-modules" / version / "dns").chmod(0o700)
            yield "https://" + addr, damage
        finally:
            child.terminate()
            child.wait(timeout=12)


def check(url, password, packages, damage):
    # All traffic stays on the test listener. Ignore the ephemeral TLS chain,
    # never use inherited proxy settings and refuse redirects.
    class LocalOnly(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, *args):
            raise AssertionError("unexpected redirect")
    client = urllib.request.build_opener(urllib.request.ProxyHandler({}), LocalOnly(),
           urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()),
           urllib.request.HTTPSHandler(context=ssl._create_unverified_context()))

    def api(path="apps", payload=None, status=200):
        raw = json.dumps(payload).encode() if payload is not None else None
        request = urllib.request.Request(url + "/api/v2/" + path, data=raw, headers={"Content-Type": "application/json"})
        try:
            response = client.open(request, timeout=8)
        except urllib.error.HTTPError as e:
            response = e
        with response:
            assert response.status == status, (path, response.status, status)
            if status == 200:
                return json.loads(response.read() or b"{}")

    deadline = time.monotonic() + 20
    while True:
        try:
            api(status=401)
            break
        except OSError:
            if time.monotonic() > deadline:
                raise
            time.sleep(.15)
    api("login", {"password": password})
    password = finish_installation(api, password)
    cfg = api()
    rev = cfg["revision"]
    assert {p["id"] for p in cfg["native"]} == {"assistant", "dns", "notifications"}
    api("apps", {"action": "full", "revision": rev}, 409)
    for pkg in cfg["native"]:
        assert pkg["source"] == "local" and pkg["state"] == "missing"
        with gzip.open(packages / pkg["file"]) as f:
            assert hashlib.sha256(f.read()).hexdigest() == pkg["sha256"]
        op = dict(revision=rev, action="install", id=pkg["id"], sha256=pkg["sha256"])
        api("apps/native", dict(op, url="https://untrusted.invalid/"), 400)
        api("apps/native", dict(op, sha256="0" * 64), 409)
        api("apps/native", op)
        api("apps/native", op, 409)
    assert all(x["state"] == "ready" for x in api()["native"])
    api("apps", dict(revision=rev, action="enable", id="dns"))
    cfg = api()
    dns = next(x for x in cfg["native"] if x["id"] == "dns")
    remove = dict(revision=cfg["revision"], action="remove", id="dns", sha256=dns["sha256"])
    api("apps/native", remove, 409)
    damage()
    assert next(x for x in api()["native"] if x["id"] == "dns")["state"] == "invalid"
    api("apps/native", dict(remove, action="repair"))
    api("apps", dict(revision=cfg["revision"], action="disable", id="dns"))
    api("apps/native", remove, 409)
    api("apps/native", dict(remove, revision=api()["revision"]))
    assert next(x for x in api()["native"] if x["id"] == "dns")["state"] == "missing"
    print("PASS 原生组件白名单、离线摘要、启用依赖、权限损坏、修复、版本冲突和停用卸载", flush=True)
    return password


def exercise(browser, url, password, shots, name):
    from playwright.sync_api import expect
    page = browser.new_page(ignore_https_errors=True, locale="zh-CN", viewport={"width": 370, "height": 810})
    page.set_default_timeout(8000)
    errors = []
    page.on("pageerror", lambda e: errors.append(str(e)))
    def allowed(route):
        if route.request.url.startswith(url + "/"):
            return route.continue_()
        errors.append("unexpected non-local request")
        return route.abort()
    page.route("**/*", allowed)
    page.goto(url + "/admin#apps")
    page.fill("#password", password)
    page.click("#login [type=submit]")
    loc = page.locator
    dns = loc('[data-native="dns"]')
    expect(dns).to_contain_text("缺少文件")
    dns.locator("[data-do=native-install]").click()
    expect(loc("#sheet")).to_contain_text("hopaxis-module-dns")
    assert page.evaluate("document.querySelector('#sheet').scrollWidth<=innerWidth")
    loc("#sheet [type=submit]").click()
    expect(dns).to_contain_text("已核验")
    if shots and name == "chromium":
        shots.mkdir(parents=True, exist_ok=True)
        loc(".native-panel").screenshot(path=shots / "lite-mobile.png")
    page.set_viewport_size({"width": 1340, "height": 850})
    dns.locator("[data-do=native-remove]").click()
    loc("#sheet [type=submit]").click()
    expect(dns).to_contain_text("缺少文件")
    assert not errors, errors
    print("PASS", name, "安装向导、窄屏及独立卸载", flush=True)
    page.close()


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--version", required=True)
    ap.add_argument("--dir", type=Path, required=True)
    ap.add_argument("--docker", action="store_true")
    ap.add_argument("--browser", choices=["both", "webkit", "chromium"])
    ap.add_argument("--out", type=Path)
    opts = ap.parse_args()
    packages = opts.dir.resolve()
    binary = packages / ("hopaxis-lite-linux-" + ARCH[os.uname().machine])
    with tempfile.TemporaryDirectory(prefix="hopaxis-lite-") as tmp:
        pwd = secrets.token_urlsafe(20)
        with service(packages, binary, pwd, opts.version, Path(tmp), opts.docker) as (url, corrupt):
            pwd = check(url, pwd, packages, corrupt)
            if opts.browser:
                from playwright.sync_api import sync_playwright
                from test_ui import launch
                with sync_playwright() as pw:
                    for engine in (("chromium", "webkit") if opts.browser == "both" else [opts.browser]):
                        app = launch(pw, engine)
                        try:
                            exercise(app, url, pwd, opts.out, engine)
                        finally:
                            app.close()
