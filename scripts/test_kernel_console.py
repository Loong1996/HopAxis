#!/usr/bin/env python3
"""Drive the real kernel UI and one dedicated, isolated Debian ARM64 guest.

Requires a private kernel-* guest created with scripts/lab_linux/lab.py. The
only forwarded address is this test's ephemeral loopback controller.
"""

import argparse
from contextlib import ExitStack
import json
from pathlib import Path
import re
import secrets
import shutil
import socket
import subprocess
import sys
import tempfile

from playwright.sync_api import expect

REPO = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(REPO / "scripts/lab_linux"))
import lab
import journey


def run(args):
    if not re.fullmatch(r"kernel-[a-z0-9-]{1,32}", args.vm):
        raise ValueError("use a dedicated kernel-* lab VM")
    vm = lab.VMS / args.vm
    config = json.loads((vm / "instance.json").read_text())
    if config["kind"] != "isolated-debian-v1" or not lab.running(vm, config):
        raise ValueError("an isolated, running guest is required")
    lab.check(vm)
    if not re.fullmatch("[0-9a-f]{64}", args.sha256) or not lab.verified(args.packages / "SHA256SUMS", args.sha256):
        raise ValueError("the approved manifest digest does not match")
    args.work.mkdir(parents=True, exist_ok=True)
    with ExitStack() as stack:
        tmp = Path(stack.enter_context(tempfile.TemporaryDirectory(dir=args.work)))
        public = tmp / "public"
        dest = public / "dev"
        dest.mkdir(parents=True)
        for file in ("SHA256SUMS", "hopaxis-drivers-linux-arm64.tar.gz", "hopaxis-drivers.json"):
            shutil.copyfile(args.packages / file, dest / file)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        pin = journey.certificates(tmp)
        password = stack.enter_context(journey.controller(args.binary.resolve(), tmp, port, public, pin))
        origin = f"https://127.0.0.1:{port}"
        manager = f"https://{lab.IP}:{port}"
        tunnel = stack.enter_context(subprocess.Popen(
            [lab.SSH, "-F", vm / "ssh_config", "-NT", "-R", f"{lab.IP}:{port}:127.0.0.1:{port}", "vm"],
            stdin=subprocess.DEVNULL))
        stack.callback(tunnel.terminate)
        page = stack.enter_context(journey.chrome(tmp, pin, origin))
        panel = journey.Panel(page, origin, manager, pin, args.sha256, args.work)
        errors = []
        page.on("pageerror", lambda error: errors.append(str(error)))
        page.goto(origin + "/admin#kernels", wait_until="networkidle")
        page.fill("#password", password)
        page.click("#login [type=submit]")
        loc = page.locator
        loc("#shell .console main").wait_for()
        assert panel.api("state")["fingerprint"] == pin
        assert tunnel.poll() is None
        panel.catalog["nodes"][0]["name"] = "Edge 01"
        panel.apply()
        suffix = secrets.token_hex(6)
        unit = "kernel-test-" + suffix
        guest_root = "/run/" + unit
        binary = guest_root + "/hopaxis"
        folder = guest_root + "/data"
        # Keep the guest fixture in RAM. No system volume or persistent
        # service data survives teardown, even if the guest is interrupted.
        lab.remote(vm, f"set -eu; mkdir -m 0755 {guest_root}; "
                   f"mount -t tmpfs -o mode=0755,nodev,nosuid,size=384m tmpfs {guest_root}", timeout=12)
        stack.callback(lab.remote, vm, f"umount {guest_root} && rmdir {guest_root}", timeout=12)
        with args.node_binary.open("rb") as program:
            lab.remote(vm, f"set -eu; cat > {binary}; chmod 0755 {binary}; "
                       f"install -o lab -g lab -d -m 0700 {folder}; install -o lab -g lab -m 0600 /dev/null {folder}/token",
                       stdin=program, timeout=35)
        legacy = ""
        if args.legacy_fixture:
            with args.legacy_fixture.open("rb") as version_probe:
                lab.remote(vm, f"cat > {guest_root}/legacy && chmod 0555 {guest_root}/legacy",
                           stdin=version_probe, timeout=15)
            legacy = f"--realm {guest_root}/legacy "
        lab.remote(vm, f"systemd-run --quiet --unit={unit} --collect --uid=lab "
                   f"--property=NoNewPrivileges=yes --property=ProtectSystem=strict --property=ReadWritePaths={folder} "
                   f"{binary} node --data {folder} --controller {manager} --fingerprint {pin} "
                   f"--id {journey.ID} --token-file {folder}/token {legacy}--allow-kernels --kernel-manifest {args.sha256}", timeout=12)
        stack.callback(lab.remote, vm, f"systemctl stop {unit}", timeout=20)
        token = panel.api("nodes/" + journey.ID + "/enroll", {})["token"]
        verify = f"runuser -u lab -- {binary} node-status --data {folder} --id {journey.ID} --fingerprint {pin}"
        journey.wait(lambda: lab.remote(vm, f"test -S {folder}/.hopaxis-node.sock && echo ok || true",
                                        capture_output=True, timeout=8).stdout.strip(), "Node socket unavailable")
        lab.remote(vm, verify + " --retry-token", input=(token + "\n").encode(), capture_output=True, timeout=10)
        del token
        journey.wait(lambda: panel.api("kernels")["nodes"][0]["supported"], "waiting for inventory")
        page.reload(wait_until="networkidle")

        def click(action, item=""):
            test = f'[data-id="{item}"]' if item else ""
            loc(f'[data-do="{action}"]{test}:visible').first.click()

        def confirm():
            loc('#sheet [name=approved]').check()
            loc('#sheet button[type=submit]').click()
            expect(loc("#sheet")).not_to_be_visible()

        def screenshot(label):
            overflowing = page.evaluate("""Array.from(document.querySelectorAll(
              'html,main,#kernel-list,.kernel-row,dialog[open],dialog[open] .sheet-body'))
              .filter(e=>e.scrollWidth>e.clientWidth+1).map(e=>[e.tagName,e.className,e.scrollWidth,e.clientWidth])""")
            page.screenshot(path=args.work / f"kernels-{label}.png", full_page=label == "desktop")
            assert not overflowing, overflowing

        def await_state(name, state):
            row = loc(f'[data-kernel="{name}"]')
            expect(row).to_contain_text(state, timeout=30000)
            assert not errors, errors
            assert panel.api("kernels")["tasks"][0]["status"] == "succeeded"

        expect(loc("main h1")).to_contain_text("转发内核管理")
        expect(loc('[data-kernel="realm"]')).to_contain_text("版本不兼容" if legacy else "未安装")
        expect(loc('[data-kernel="gost-relay"]')).to_contain_text("已就绪")
        action = "upgrade" if legacy else "install"
        with page.expect_request(origin + "/api/v2/kernels/preview") as pending:
            if legacy:
                click("kernel-details", "realm")
                loc('#sheet [name=kernelVersion]').select_option("2.9.6")
                screenshot("version")
                loc('#sheet [data-id="upgrade/realm"]').click()
            else:
                click("kernel-operate", "install/realm")
        selection = {"node": journey.ID, "driver": "realm", "version": "2.9.6"}
        assert pending.value.post_data_json == {"action": action, "targets": [selection]}
        expect(loc("#sheet")).to_contain_text("2.9.6")
        with page.expect_request(origin + "/api/v2/kernels/apply") as applied:
            confirm()
        assert applied.value.post_data_json["targets"] == [selection]
        print("PASS explicit Realm 2.9.6 in preview and apply requests for", action, flush=True)
        await_state("realm", "已就绪")
        click("kernel-batch", "install")
        expect(loc('#sheet [name=kernelTarget]')).to_have_count(1)
        expect(loc('#kernel-batch-list')).to_contain_text("GOST")
        loc('#sheet [name=kernelTarget]').check()
        loc('#sheet button[type=submit]').click()
        expect(loc('#sheet-title')).to_contain_text("内核变更预览")
        confirm()
        await_state("gost", "已就绪")
        screenshot("desktop")
        click("kernel-details", "realm")
        expect(loc('#sheet')).to_contain_text("/kernels/")
        click("kernel-operate", "repair/realm")
        confirm()
        journey.wait(lambda: len(panel.api("kernels")["tasks"]) >= 3 and
                     panel.api("kernels")["tasks"][0]["status"] == "succeeded", "repair receipt")
        click("kernel-reload")
        click("kernel-details", "realm")
        click("kernel-operate", "rollback/realm")
        confirm()
        journey.wait(lambda: len(panel.api("kernels")["tasks"]) >= 4 and
                     panel.api("kernels")["tasks"][0]["status"] == "succeeded", "rollback receipt")
        page.set_viewport_size({"width": 390, "height": 844})
        page.evaluate("""() => {
            localStorage.setItem('hopaxis-language','en')
            localStorage.setItem('hopaxis-theme','dark')
        }""")
        page.reload(wait_until="networkidle")
        expect(loc('main h1')).to_have_text("Forwarding engines")
        expect(loc('[data-kernel="realm"]')).to_contain_text("Ready")
        screenshot("mobile")
        click("kernel-details", "gost")
        screenshot("detail")
        click("kernel-operate", "remove/gost")
        confirm()
        await_state("gost", "Not installed")
        final = panel.api("kernels")
        assert len(final["tasks"]) == 5
        assert all(job["status"]=="succeeded" for job in final["tasks"])
        assert not errors, errors
        print("PASS Linux ARM64, non-root systemd, mTLS, browser", action, "batch skip, repair, rollback, removal")
        print("PASS desktop, English mobile, dark mode, no horizontal overflow")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--vm", required=True)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--node-binary", type=Path, required=True)
    parser.add_argument("--legacy-fixture", type=Path, help="locally built internal/control/testdata/kernel_legacy.go")
    parser.add_argument("--packages", type=Path, required=True)
    parser.add_argument("--sha256", required=True)
    parser.add_argument("--work", type=Path, default=REPO / "bin/node-work/kernel-qa")
    run(parser.parse_args())
