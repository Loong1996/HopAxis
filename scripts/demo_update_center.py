#!/usr/bin/env python3
"""Start a disposable, locally built HopAxis update lab in a private Chrome window."""
import argparse
import base64
import json
import os
from pathlib import Path
import secrets
import signal
import socket
import sys
import tempfile
import urllib.error

from playwright.sync_api import Error, expect, sync_playwright

import test_update_center as lab


def stable_url(trial):
    # Pin the controller's loopback port for the life of this Compose project.
    # On a bind conflict Compose fails. Never stop a process occupying the port.
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    spec = json.loads(trial.file.read_text())
    spec["services"]["controller"]["ports"] = [f"127.0.0.1:{port}:9800"]
    trial.file.write_text(json.dumps(spec))
    return f"https://127.0.0.1:{port}"


def login(page, trial, url):
    page.goto(url + "/admin#updates", wait_until="domcontentloaded")
    if page.url != url + "/admin#updates":
        raise RuntimeError("演练地址发生变化，已取消登录。")
    page.locator("#password").fill(trial.pwd)
    page.locator("#login [type=submit]").click()
    expect(page.locator("#updates")).to_contain_text("更新服务在线", timeout=15000)


def verify(page, trial, url, before, after):
    # Headless regression for the same browser session and stable address used
    # by the interactive lab. No preexisting browser cookies or production hosts.
    for action, target in (("upgrade", after), ("rollback", before)):
        button = "updates-preview" if action == "upgrade" else "updates-rollback"
        with socket.create_connection(trial.address("tcp"), timeout=5) as tcp:
            trial.ping(tcp)
            page.locator(f'[data-do="{button}"]').click()
            expect(page.locator("#sheet")).to_contain_text(target)
            expect(page.locator("#sheet [name=password]")).to_have_count(0)
            page.locator("#sheet [name=confirm]").check()
            with page.expect_response(lambda r: r.url == url + "/api/v2/updates/apply") as submitted:
                page.locator("#sheet [type=submit]").click()
            if not submitted.value.ok:
                raise RuntimeError("演练请求被拒绝")
            request_id = submitted.value.json()["id"]

            def done():
                try:
                    state = trial.request("updates")
                except urllib.error.HTTPError as err:
                    if err.code != 401:
                        raise
                    trial.login()
                    return False
                return next((x for x in state["host"].get("history", []) if x["id"] == request_id), None)

            result = lab.wait(done, 180, action)
            if result["status"] != "succeeded" or trial.url != url or trial.request("state")["version"] != target:
                raise RuntimeError("版本、回执或地址与演练预期不一致。")
            trial.ping(tcp)
        page.goto("about:blank")
        login(page, trial, url)
        expect(page.locator(".up-release")).to_contain_text(target)
        trial.check_traffic()
        print("PASS", trial.mode, action, target, "stable URL, new login, existing TCP and new TCP/UDP", flush=True)


def browse(trial, url, before, after, check):
    if url != trial.url:
        raise RuntimeError("控制器未绑定预期的回环端口。")
    pin = base64.b64encode(bytes.fromhex(trial.pin)).decode("ascii")
    with sync_playwright() as pw:
        browser = pw.chromium.launch(channel="chrome", headless=check, chromium_sandbox=True,
                                     args=["--no-proxy-server", "--ignore-certificate-errors-spki-list=" + pin,
                                           "--window-size=1420,960"])
        try:
            ctx = browser.new_context(locale="zh-CN", no_viewport=True, service_workers="block")
            ctx.route("**/*", lambda r: r.continue_() if r.request.url.startswith(url + "/") else r.abort())
            page = ctx.new_page()
            page.set_default_timeout(15000)
            login(page, trial, url)
            if check:
                verify(page, trial, url, before, after)
                return
            # Only the person at the interactive terminal sees this disposable
            # password. It is never saved in the project, test output or URL.
            print(f"\n演练专用账号 admin，临时密码  {trial.pwd}", flush=True)
            print(f"当前 {before}。点击升级到 {after}，输入上方临时密码并确认。")
            print("控制器恢复后重新登录，再点「回滚到上一版」。也可单独试用转发节点更新。")
            print("仅用于本机演练，请勿接入真实节点、外部服务或个人账号。")
            print("关掉演练浏览器后会自动清理。请在更新结束前保留此终端。", flush=True)
            try:
                while browser.is_connected() and ctx.pages:
                    ctx.pages[0].wait_for_timeout(500)
            except Error:
                if browser.is_connected() and ctx.pages:
                    raise
        finally:
            browser.close()


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--mode", choices=("docker", "native"), default="docker")
    ap.add_argument("--verify", action="store_true", help="无头验证，自动升级和回滚，不显示演练密码")
    args = ap.parse_args()
    if not args.verify and not (sys.stdin.isatty() and sys.stdout.isatty()):
        ap.error("交互演练请在本地终端运行，自动验证使用 --verify。")
    if not __debug__:
        ap.error("请勿使用 python -O。")
    if os.environ.get("DOCKER_HOST") or os.environ.get("BUILDX_BUILDER"):
        ap.error("仅支持默认本机 Docker，请勿指定远端主机或构建器。")
    endpoint = lab.run("docker", "context", "inspect", "--format", '{{(index .Endpoints "docker").Host}}')
    if not endpoint.startswith("unix:///"):
        ap.error("演练需要本机 Docker Unix socket。")
    arch = lab.hostarch()
    # A unique test label and a random high minor version keep simultaneous
    # labs separate. Only images carrying this run's label can be cleaned up.
    version = f"v2.{8000 + secrets.randbelow(1800)}"
    before, after = version + ".1", version + ".2"
    tag = lab.REGISTRY + after[1:]
    if lab.run("docker", "image", "ls", "--filter", "reference=" + tag, "-q"):
        raise SystemExit("该测试标签已存在，请重新启动演练。")
    print("正在准备本机离线演练，首次构建需要 Go 依赖缓存和 Docker。", flush=True)
    with tempfile.TemporaryDirectory(prefix=lab.PREFIX) as temp:
        root = Path(temp).resolve()
        try:
            exe, image, packages = lab.build(root, arch, before, after, None)
            (packages / after / "notes.md").write_text("本机升级演练。两个版本均来自同一份源码，未连接发布服务器。")
            home = root / args.mode
            home.mkdir()
            trial = lab.Trial(home, args.mode, exe, image, packages)
            url = stable_url(trial)
            try:
                trial.setup()
                update = trial.request("updates/check", {})
                if not update.get("available") or update["settings"]["release"]["tag_name"] != after:
                    raise RuntimeError("本机离线版本未就绪。")
                browse(trial, url, before, after, args.verify)
            finally:
                trial.close(False)
                if lab.run("docker", "ps", "-aq", "--filter", f"label=com.docker.compose.project={trial.project}"):
                    raise RuntimeError(f"请核实临时项目 {trial.project} 是否已停止。")
        finally:
            lab.cleanup_images([tag])
    print("本次演练结束，临时项目已清理。", flush=True)


def interrupted(signum, frame):
    raise KeyboardInterrupt()


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, interrupted)
    signal.signal(signal.SIGHUP, interrupted)
    try:
        main()
    except KeyboardInterrupt:
        sys.exit(130)
