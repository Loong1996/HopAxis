#!/usr/bin/env python3
"""Isolated Debian test of the single-file panel and the opt-in apt dependency path."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import subprocess as sp
import sys
import tempfile

import lab
from playwright.sync_api import sync_playwright, expect

ROOT = lab.SOURCE.parents[1]


def test(args):
    kits = args.kits
    folder = args.out.resolve()
    folder.mkdir(mode=0o700, exist_ok=True, parents=True)
    assert lab.verified(kits / "SHA256SUMS", args.pin)
    entries = {name: digest for digest, name in
               (r.split() for r in (kits / "SHA256SUMS").read_text().splitlines())}
    names = [f"HopAxis-panel-linux-{arch}.run" for arch in ("arm64", "amd64", "armv7")]
    assert set(entries) == set(names)
    for name in names:
        assert lab.verified(kits / name, entries[name])
    for url, digest in lab.DEBS.items():
        if not lab.verified(lab.CACHE / Path(url).name, digest):
            raise ValueError("Missing pinned lab packages. Prepare the offline Docker lab first")
    guest = "panel-offline-" + secrets.token_hex(5)
    vm = lab.VMS / guest
    assert not vm.exists()

    def machine(*cmd):
        sp.run([sys.executable, "-B", lab.SOURCE / "lab.py", *cmd], check=True,
               stdout=sp.DEVNULL, timeout=300)

    def execute(command, ok=True, **opts):
        op = sp.run([lab.SSH, "-F", vm / "ssh_config", "vm", "set -eu; " + command],
                    capture_output=True, timeout=200, **opts)
        if (op.returncode == 0) != ok:
            raise AssertionError("Unexpected guest status %d %s" % (
                op.returncode, op.stderr.decode(errors="replace")[-500:]))
        return (op.stdout + op.stderr).decode(errors="replace").strip()

    try:
        machine("create", guest, "--memory", "2048", "--publish", f"{args.publish}:9800")
        execute("test -z \"$(ip route show default)\"; ! command -v docker; "
                "mkdir -m 700 /root/kit; mkdir -m 755 /var/lib/local-debs")
        with tempfile.TemporaryFile(dir=vm) as payload:
            sp.run(["/usr/bin/tar", "-cf", "-", "--no-xattrs", *(Path(u).name for u in lab.DEBS)],
                   cwd=lab.CACHE, env=dict(os.environ, COPYFILE_DISABLE="1"), stdout=payload, check=True)
            payload.seek(0)
            execute("tar -xf - -C /var/lib/local-debs", stdin=payload)
        # The VM has no external NIC. The repository consists exclusively of
        # vendored test inputs verified against the locked hashes above.
        execute(r"""cd /var/lib/local-debs
for f in ./*.deb; do
    dpkg-deb -f "$f"
    printf 'Filename: %s\nSize: %s\nSHA256: %s\n\n' "$f" "$(stat -c %s "$f")" "$(sha256sum "$f"|cut -d' ' -f1)"
done >Packages
printf '%s\n' 'deb [trusted=yes] file:/var/lib/local-debs ./' > /root/local.list
printf '%s\n' 'Dir::Etc::sourcelist "/root/local.list";' 'Dir::Etc::sourceparts "-";' > /root/apt-local.conf
printf '%s\n' sentinel >/root/kit/keep
""")
        installer = (ROOT / "scripts/install-panel-docker.sh").read_bytes()
        boot = "APT_CONFIG=/root/apt-local.conf bash -s -- install --dir /root/kit"
        assert "Docker" in execute(boot, False, input=installer)
        execute("! command -v docker")
        # The occupied folder must prevent the fetch. Only install dependencies.
        stage = execute(boot + " --install-docker", False, input=installer)
        if "空目录" not in stage:
            raise AssertionError(stage[-1650:])
        execute("test \"$(cat /root/kit/keep)\" = sentinel; systemctl is-active --quiet docker; "
                "test -z \"$(docker images -q)\"")
        version = execute("docker version --format '{{.Server.Version}}'; docker compose version")
        print("PASS apt installation from pinned isolated repository", version, flush=True)
        for name in names:
            with (kits / name).open("rb") as payload:
                execute("cat > /root/kit/" + name, stdin=payload)
            assert "OK  hopaxis" in execute("bash /root/kit/" + name + " verify")
        main = "bash /root/kit/" + names[0]
        assert "缺少" in execute("bash /root/kit/" + names[1] + " install", False)
        execute(f"cd /root/kit; cp {names[0]} bad; truncate -s -1 bad")
        assert "不完整" in execute("bash /root/kit/bad install", False)
        execute(f"cd /root/kit; cp {names[0]} bad; printf XYZ | dd of=bad conv=notrunc bs=1 seek=80000 status=none")
        assert "校验失败" in execute("bash /root/kit/bad install", False)
        execute("test -z \"$(docker images -q)\"; test -z \"$(find /tmp -maxdepth 1 -name 'hopaxis-kit.*')\"")
        print("PASS three packages, wrong architecture, truncation and image tampering", flush=True)
        cmd = main + " install --language zh-CN --profile full"
        output = execute(cmd)
        assert "HTTPS 检查通过" in output
        cid = execute("docker ps -q --no-trunc")
        assert re.fullmatch("[0-9a-f]{64}", cid)
        password = execute("cat /opt/hopaxis/admin-password")
        assert len(password) > 20 and password not in output
        assert "HTTPS check passed" in execute(main + " status --language en-US")
        assert "HTTPS 检查通过" in execute(cmd)
        assert "未改动" in execute(main + " install", False)
        assert cid == execute("docker ps -q --no-trunc")
        with sync_playwright() as pw:
            selection = {} if Path(pw.chromium.executable_path).is_file() else {"channel": "chrome"}
            browser = pw.chromium.launch(**selection)
            try:
                page = browser.new_page(ignore_https_errors=True, locale="zh-CN")
                origin = f"https://127.0.0.1:{args.publish}"
                page.route("**/*", lambda route: route.continue_() if route.request.url.startswith(origin + "/") else route.abort())
                page.goto(origin + "/admin", wait_until="networkidle")
                page.locator("#password").fill(password)
                page.locator('#login [type="submit"]').click()
                expect(page.locator("#login")).not_to_be_visible()
                state = page.request.get(origin + "/api/v2/state")
                assert state.ok and state.json()["version"] == "dev"
                page.screenshot(path=folder / "admin.png")
                page.goto(origin + "/portal", wait_until="networkidle")
                expect(page.locator("input[type=password]").first).to_be_visible()
                page.screenshot(path=folder / "portal.png")
            finally:
                browser.close()
        execute("docker stop " + cid + " >/dev/null")
        assert "已停止" in execute(cmd, False)
        assert not execute("docker ps -q")
        execute("docker start " + cid + " >/dev/null")
        assert "HTTPS 检查通过" in execute(main + " status")
        assert password == execute("cat /opt/hopaxis/admin-password")
        print("PASS offline install, controller and portal, restart, password retention, intentional stop", flush=True)
        (folder / "verified.json").write_text(json.dumps(dict(
            system="Debian 12 ARM64", docker=version.splitlines(), network="isolated, no default route",
            kit=entries[names[0]], verified=names, apt="pinned local", login=True, portal=True,
            retained=True, tamperBlocked=True, wrongArchBlocked=True), indent=2) + "\n")
    finally:
        if (vm / "instance.json").is_file():
            machine("destroy", guest, "--force")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("kits", type=Path)
    parser.add_argument("--pin", required=True, help="trusted SHA256SUMS digest for .run files")
    parser.add_argument("--out", type=Path, default=ROOT / "bin/next-release/panel-offline")
    parser.add_argument("--publish", type=int, default=19838)
    args = parser.parse_args()
    if not __debug__ or not re.fullmatch("[a-f0-9]{64}", args.pin):
        parser.error("Use Python without -O and supply a trusted pin")
    os.umask(0o077)
    test(args)
