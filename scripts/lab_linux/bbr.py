#!/usr/bin/env python3
"""Real host BBR apply/restore only inside fresh, isolated Debian guests.

No existing VM, host path, controller, Docker endpoint or node is an input.
The guests have no default route. Only the temporary TLS controller on
loopback is reachable over the lab's SSH forward.
"""
import argparse
from contextlib import contextmanager, ExitStack
import http.client
import json
import os
from pathlib import Path
import secrets
import signal
import socket
import ssl
import subprocess
import tarfile
import tempfile

from playwright.sync_api import expect

import journey
import lab


class Panel:
    def __init__(self, port, ca, password, nodes):
        self.port = port
        self.ctx = ssl.create_default_context(cafile=ca)
        self.headers = {"Content-Type": "application/json"}
        self.api("login", {"password": password})
        pkg = next(p for p in self.api("plugins")["items"] if p["id"] == "bbr")
        self.api("plugins/manage", {"id": "bbr", "operation": "install", "sha256": pkg["sha256"]})
        self.digest = pkg["sha256"]
        plan = self.api("plans", {"revision": 0, "catalog": {"nodes": [
            {"id": n, "address": "127.0.0.1", "pool": str(23000 + i)}
            for i, n in enumerate(nodes)]}})
        self.api("plans/" + plan["id"] + "/apply", {})

    def api(self, path, body=None):
        c = http.client.HTTPSConnection("127.0.0.1", self.port, context=self.ctx, timeout=10)
        try:
            c.request("GET" if body is None else "POST", "/api/v2/" + path,
                      body=None if body is None else json.dumps(body), headers=self.headers)
            r = c.getresponse()
            raw = r.read()
            if r.status != 200:
                raise AssertionError((path, r.status, raw[:300] if path.startswith(("plugins/","plans/")) else ""))
            if path == "login":
                self.headers["Cookie"] = r.getheader("Set-Cookie").split(";", 1)[0]
            return json.loads(raw) if raw else {}
        finally:
            c.close()

    def action(self, node, action, observation=None, persist=True):
        cmd = {"id": "bbr", "node": node, "sha256": self.digest, "action": "bbr." + action}
        if observation:
            cmd.update(quick="persist" if persist else "runtime", observation=observation)
        if action != "inspect":
            p = self.api("plugins/prepare", cmd)
            host = "native" if node == "native" else "docker"
            journey.require(p["host"].startswith("bbr-host-v1-" + host + "-"), "unexpected execution context")
            cmd.pop("observation", None)
            journey.require(p["target"].get("persist", False) == persist, "unexpected startup write")
            cmd.update(confirmation=p["confirmation"], target=p["target"], confirm_node=node, confirm_persist=persist)
        job = self.api("plugins/actions", cmd)
        journey.require("host" not in job, "signed task leaked")
        def complete():
            state = self.api("plugins/bbr/" + job["id"])
            if state["status"] == "pending":
                return False
            journey.require(state["status"] == "succeeded", state)
            return True
        journey.wait(complete, "BBR receipt timeout", timeout=40)
        return job["id"]


# Assemble a local scratch image in the guest with the production entrypoint,
# uid, volume and labels. Docker is never contacted from the macOS test runner.
IMAGE = r"""
mkdir -p image/usr/local/bin image/data
chown 65532:65532 image/data
cp hopaxis-linux-arm64 image/usr/local/bin/hopaxis
cp gost realm image/usr/local/bin/
if test -f hopaxis-tools-linux-arm64.tar.gz; then
    mkdir -p image/usr/local/bin/hopaxis-runtime
    tar xzf hopaxis-tools-linux-arm64.tar.gz -C image/usr/local/bin/hopaxis-runtime
fi
tar -C image -cf - data usr | docker import \
    --change 'LABEL org.opencontainers.image.source="https://github.com/Loong1996/HopAxis"' \
    --change 'LABEL org.opencontainers.image.version="dev"' \
    --change 'ENV PATH=/usr/local/bin HOPAXIS_DATA=/data TMPDIR=/data' \
    --change 'ENTRYPOINT ["/usr/local/bin/hopaxis"]' --change 'CMD ["help"]' \
    --change 'VOLUME ["/data"]' --change 'USER 65532:65532' - hopaxis:dev >/dev/null
docker save hopaxis:dev | gzip -1 >hopaxis-docker-linux-arm64.tar.gz
"""


@contextmanager
def guest(panel, pin, binary, mode, drivers, *, prepare=None, tools=None, version="dev", grants=None):
    docker = mode != "native"
    name = "bbr-" + secrets.token_hex(6)
    vm = lab.VMS / name
    journey.require(not vm.exists(), "guest must be fresh")
    def run(command, **kwargs):
        result = lab.remote(vm, "set -eu\n" + command, stdout=subprocess.PIPE, timeout=110, **kwargs)
        return result.stdout.decode().strip()
    service = "hopaxis-bbr-docker" if docker else "hopaxis-bbr"
    try:
        journey.guest_task("create", name, "--memory", "2048", "--allow", str(panel.port),
                           *(["--docker"] if docker else []))
        lab.check(vm, pristine=True)
        if prepare:
            prepare(vm,run)
        query = "sysctl -n net.ipv4.tcp_congestion_control net.core.default_qdisc"
        verify_clean = "test ! -e /etc/sysctl.d/99-hopaxis-bbr.conf\n" + query
        before = run(verify_clean)
        with tempfile.TemporaryFile(dir=vm) as stream:
            with tarfile.open(mode="w", fileobj=stream) as tar:
                if tools is not None:
                    assert tools.is_file() and not tools.is_symlink()
                    tar.add(tools, arcname="hopaxis-tools-linux-arm64.tar.gz")
                if docker:
                    for driver, digest in {"realm": "386f1f3845d3ccf07541b00fcf7e9ba51209666134265ef49cf63dc1896e7326",
                                         "gost": "54e51ce27ade96e6908d4b5e013bee07721f8a2c5fb31c8a14c038162f17d69c"}.items():
                        path = drivers / driver
                        journey.require(not path.is_symlink() and journey.sha(path.read_bytes()) == digest,
                                        "use the verified arm64 driver " + driver)
                        tar.add(path, arcname=driver)
                for path in ["install.sh", "scripts/setup-bbr.sh", "scripts/setup-updates.sh", "scripts/join-node.sh",
                             "scripts/hopaxis-manage-linux.py",
                             "deploy/systemd/hopaxis-node.service", "deploy/docker/load-image.sh", binary]:
                    source = journey.REPO / path
                    tar.add(source, arcname=source.name)
            stream.seek(0)
            run("mkdir -m 700 /root/fixture; cd /root/fixture; tar xf -", stdin=stream)
        root = "cd /root/fixture\n"
        image = IMAGE
        if version != "dev":
            import re
            journey.require(re.fullmatch("v2[.][0-9]+[.][0-9]+",version),"bad fixture version")
            image = image.replace('version="dev"',f'version="{version}"').replace("hopaxis:dev", "ghcr.io/loong1996/hopaxis:"+version[1:])
        digest = run(root + (image if docker else "") +
                     "find . -maxdepth 1 -type f -printf '%f\\n' | sort | xargs sha256sum > /root/sums\n"
                     "mv /root/sums SHA256SUMS\nsha256sum SHA256SUMS | cut -d' ' -f1")
        token = panel.api("nodes/" + mode + "/enroll", {})["token"]
        options = "docker --compose" if mode == "compose" else mode
        options_env=""
        for k,v in (grants or {}).items():
            journey.require(k in ("HOPAXIS_ALLOW_UPDATES","HOPAXIS_ALLOW_SUPPORT","HOPAXIS_ALLOW_KERNELS",
                  "HOPAXIS_ALLOW_BBR","HOPAXIS_ENABLE_NFT","HOPAXIS_ALLOW_MANAGEMENT_RELAYS","HOPAXIS_ALLOW_MANAGED_WG",
                  "HOPAXIS_ALLOW_BBR_PERSIST","HOPAXIS_ALLOW_STREAM","HOPAXIS_ALLOW_FORWARDXWG","HOPAXIS_ALLOW_MIMIC",
                  "HOPAXIS_ALLOW_INGRESS","HOPAXIS_ENABLE_IPTABLES") and v in ("0","1"),"bad fixture grant")
            options_env+=k+"="+v+" "
        run(root + options_env + "HOPAXIS_VERSION="+version+" HOPAXIS_SUMS_SHA256=" + digest +
            " sh join-node.sh " + options + " --offline /root/fixture --automated --id " + mode +
            f" --controller https://{lab.IP}:{panel.port} --fingerprint {pin}",
            input=f"{pin}\n{token}\n".encode())
        run(f"systemctl is-active --quiet {service}")
        if docker:
            info = json.loads(run("docker inspect hopaxis-node"))[0]
            host = info["HostConfig"]
            journey.require({"HOPAXIS_ALLOW_BBR="+(grants or {}).get("HOPAXIS_ALLOW_BBR","1"),
                             "HOPAXIS_ALLOW_BBR_PERSIST="+(grants or {}).get("HOPAXIS_ALLOW_BBR_PERSIST","1"), "HOPAXIS_BBR_HOST=1"}
                            <= set(info["Config"]["Env"]), "missing default BBR grants")
            journey.require(not host["Privileged"] and host["CapDrop"] == ["ALL"] and host["ReadonlyRootfs"]
                            and info["Config"]["User"] == "65532:65532" and len(info["Mounts"]) == (4 if mode == "compose" and version != "dev" and (grants or {}).get("HOPAXIS_ALLOW_UPDATES","1")=="1" else 3),
                            "unexpected host permission or mount")
        else:
            run("test \"$(systemctl show hopaxis-node -p DynamicUser --value)\" = yes")
        def ready():
            drivers = panel.api("onboarding/" + mode).get("drivers", [])
            if (grants or {}).get("HOPAXIS_ALLOW_BBR")=="0":
                return "bbr-write-v1" not in drivers and "node-auth-v1-"+"0"*15 in drivers
            return "bbr-write-v1" in drivers and any(d.startswith("bbr-host-v1-") for d in drivers)
        journey.wait(ready, "BBR helper unavailable", timeout=25)
        yield run, ready, vm, before
    except Exception:
        if (vm / "ssh_config").exists():
            lab.remote(vm, f"journalctl --no-pager -u {service} -u hopaxis-node.service -n 14", timeout=8)
        raise
    finally:
        if (vm / "instance.json").is_file():
            journey.guest_task("destroy", vm.name, "--force")


def exercise(panel, pin, binary, mode, drivers):
    with guest(panel, pin, binary, mode, drivers) as (run, ready, vm, before):
        docker = mode != "native"
        service = "hopaxis-bbr-docker" if docker else "hopaxis-bbr"
        root = "cd /root/fixture\n"
        query = "sysctl -n net.ipv4.tcp_congestion_control net.core.default_qdisc"
        verify_clean = "test ! -e /etc/sysctl.d/99-hopaxis-bbr.conf\n" + query
        inspection = panel.action(mode, "inspect")
        journey.require(before == run(verify_clean), "install or inspect changed host parameters")
        panel.action(mode, "apply", inspection)
        applied = run("test -s /etc/sysctl.d/99-hopaxis-bbr.conf\n" + query)
        journey.require(applied == "bbr\nfq", "unexpected kernel state")
        if mode == "docker":
            run("systemctl restart " + service + "\ndocker restart -t 5 hopaxis-node")
        else:
            boot = run("cat /proc/sys/kernel/random/boot_id")
            journey.guest_task("stop", vm.name)
            journey.guest_task("start", vm.name)
            journey.require(boot != run("cat /proc/sys/kernel/random/boot_id"), "guest did not reboot")
            journey.require(applied == run(query), "startup settings not loaded")
            print(mode, "BBR and fq active after guest reboot", flush=True)
        journey.wait(ready, "BBR helper did not recover")
        panel.action(mode, "inspect")
        panel.action(mode, "restore")
        journey.require(before == run(verify_clean), "restore did not match baseline")
        if docker:
            helper = "/usr/local/lib/hopaxis/setup-bbr.sh"
            run(f"sh {helper} pause\n! systemctl is-active --quiet {service}\nsh {helper} resume\n"
                f"systemctl is-active --quiet {service}")
            run(root + "sh setup-bbr.sh remove\ntest ! -e /usr/local/lib/hopaxis/hopaxis-bbr-host")
            if mode == "docker":
                # Model an older installation and a separate network namespace.
                # The lab-only SSH relay is carried into that namespace without
                # granting the Node any networking capabilities.
                run(root + f"""docker stop -t 5 hopaxis-node
HOPAXIS_ALLOW_BBR_PERSIST=0 sh setup-bbr.sh install --offline . --share-socket --id {mode} --fingerprint {pin}
test -S /run/hopaxis-bbr/host.sock
docker run -d --name detached --network none --cap-drop ALL --security-opt no-new-privileges --read-only \
    -v hopaxis-node-data:/data -v /run/hopaxis-bbr:/run/hopaxis-bbr:ro hopaxis:dev node \
    --id {mode} --data /data --fingerprint {pin} --controller https://127.0.0.1:{panel.port}
pid=$(docker inspect -f '{{{{.State.Pid}}}}' detached)
systemd-run --quiet --unit=lab-host-bridge socat UNIX-LISTEN:/run/lab-connect,fork TCP:192.0.2.1:{panel.port}
systemd-run --quiet --unit=lab-container-bridge nsenter --net --target "$pid" \
    socat TCP-LISTEN:{panel.port},bind=127.0.0.1,reuseaddr,fork UNIX-CONNECT:/run/lab-connect
""")
                journey.wait(ready, "shared socket unavailable", timeout=30)
                observation = panel.action(mode, "inspect")
                journey.require(panel.api("plugins/bbr/" + observation).get("startup") == "locked", "unexpected startup grant")
                panel.action(mode, "apply", observation, persist=False)
                journey.require(run(verify_clean) == applied, "runtime-only host settings")
                panel.action(mode, "restore", persist=False)
                journey.require(run(verify_clean) == before, "runtime-only restore")
                run(root + "sh setup-bbr.sh remove")
                print("separate namespace with read-only socket mount and persistence disabled passed", flush=True)
        else:
            run("systemctl stop hopaxis-node\n! systemctl is-active --quiet hopaxis-bbr")
        print(mode, before.splitlines(), "->", applied.splitlines(), "-> restored after restart", flush=True)


def browser(panel, pin, work, binary, args, modes):
    """Run through the real UI or leave it open for a manual trial."""
    origin = f"https://127.0.0.1:{panel.port}"
    theme = panel.api("themes")
    for cmd in [dict(action="install"), dict(action="publish", brand="HopAxis", layout="xboard")]:
        theme = panel.api("themes", dict(cmd, id="xboard", revision=theme["revision"]))
    with ExitStack() as stack:
        hosts = {}
        for mode in modes:
            print("正在准备独立 Linux 测试机", mode, flush=True)
            hosts[mode] = stack.enter_context(guest(panel, pin, binary, mode, args.drivers))
        page = stack.enter_context(journey.chrome(work, pin, origin, headless=not args.demo))
        cookie, value = panel.headers["Cookie"].split("=", 1)
        page.context.add_cookies([dict(name=cookie, value=value, url=origin + "/", secure=True,
                                       httpOnly=True, sameSite="Strict")])
        page.goto(origin + "/admin#plugins", wait_until="domcontentloaded")
        loc = page.locator
        expect(loc("html")).to_have_attribute("data-theme-layout", "xboard")
        button = loc("[data-do=bbr-quick]")
        button.click()
        target = loc("#sheet [name=confirm_node]")
        expect(target).to_be_visible()
        if args.demo:
            print("请选择节点试用。关闭此浏览器窗口后，临时控制器与测试机会自动清理。", flush=True)
            try:
                page.wait_for_event("close", timeout=0)
            except Exception:
                if not page.is_closed():
                    raise
            return
        submit = loc("#sheet [type=submit]")
        def receipt(text):
            expect(loc("#sheet")).to_be_hidden()
            expect(loc("#plugin-center .record").first).to_contain_text(text, timeout=28000)

        def store():
            loc("[data-do=plugin-tab][data-id=store]").click()

        for index, (mode, (run, _, _, before)) in enumerate(hosts.items()):
            if index:
                store()
                button.click()
            target.select_option(mode)
            expect(loc("#bbr-quick")).to_contain_text("原生宿主机" if mode == "native" else "Docker 宿主机")
            loc("#sheet [name=confirm_persist]").check()
            query = "sysctl -n net.ipv4.tcp_congestion_control net.core.default_qdisc"
            clean = "test ! -e /etc/sysctl.d/99-hopaxis-bbr.conf\n" + query
            journey.require(run(clean) == before, "preview wrote settings")
            submit.click()
            receipt("已核验专用启动文件")
            journey.require(run("test -s /etc/sysctl.d/99-hopaxis-bbr.conf\n" + query) == "bbr\nfq", "host did not apply")
            store()
            loc('[data-id="bbr/bbr.restore"]').click()
            loc("#sheet [name=node]").select_option(mode)
            submit.click()
            target.fill(mode)
            loc("#sheet [name=confirm_persist]").check()
            submit.click()
            receipt("专用启动文件尚未创建")
            journey.require(run(clean) == before, "restore failed")
            print("Xboard", mode, "apply and restore verified on the host", flush=True)


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("--mode", choices=("native", "docker", "compose", "all"), default="all")
    cli.add_argument("--drivers", type=Path, help="directory of verified Linux ARM64 realm and gost programs")
    ui = cli.add_mutually_exclusive_group()
    ui.add_argument("--ui", action="store_true", help="verify real changes from the Xboard UI")
    ui.add_argument("--demo", action="store_true", help="open an isolated browser for manual testing")
    args = cli.parse_args()
    mode = args.mode
    if args.demo:
        def stop_trial(*_):
            raise KeyboardInterrupt
        signal.signal(signal.SIGTERM, stop_trial)
        signal.signal(signal.SIGHUP, stop_trial)
    if mode != "native" and args.drivers is None:
        cli.error("Docker Node requires --drivers")
    lab.ROOT.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=lab.ROOT) as tmp:
        work = Path(tmp)
        (work / "public").mkdir()
        binary = work / "hopaxis-linux-arm64"
        for out, target in ((binary, dict(GOOS="linux", GOARCH="arm64")), (work / "ctl", {})):
            env = dict(os.environ, GOPROXY="off", CGO_ENABLED="0", **target)
            subprocess.run(["go", "build", "-p", "2", "-trimpath", "-mod=readonly", "-ldflags=-s -w -X main.version=dev",
                            "-o", out, "./cmd/hopaxis"], env=env, cwd=journey.REPO, check=True)
        pin = journey.certificates(work)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        with journey.controller(work / "ctl", work, port, work / "public", pin) as password:
            modes = ("native", "docker") if args.demo or args.ui else ("native", "compose", "docker")
            if mode != "all":
                modes = (mode,)
            panel = Panel(port, work / "ca.crt", password, modes)
            if args.demo or args.ui:
                return browser(panel, pin, work, binary, args, modes)
            for choice in modes:
                exercise(panel, pin, binary, choice, args.drivers)


if __name__ == "__main__":
    try:
        main()
    except KeyboardInterrupt:
        raise SystemExit(130)
