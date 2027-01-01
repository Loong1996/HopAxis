#!/usr/bin/env python3
"""Upgrade one real Debian systemd Node between two independently approved dev builds."""
import argparse
from contextlib import ExitStack
import json
import os
from pathlib import Path
import secrets
import sys
import tempfile

sys.dont_write_bytecode = True
import front_grant
import journey as j
import lab
import relay_journey as relay
from ssh_hosts import _guest


def expected_files(folder):
    return {
        name: j.sha((folder / name).read_bytes())
        for name in ("hopaxis-linux-arm64", "hopaxis-node.service")
    }


def snapshot(host, panel, files, manifest):
    pid, _ = j.local_status(host.vm, False, False)
    # Read only digests for state and policy files. Verify the executable the
    # service actually has open, independently from the file installed on disk.
    lines = host.run(r"""set -eu
cd /etc/hopaxis
pid=$(systemctl show hopaxis-node.service -p MainPID --value)
test "$pid" -gt 1
test ! -s enrollment-token
test "$(stat -c %a node.env)" = 600
test "$(systemctl show hopaxis-node.service -p FragmentPath --value)" = /etc/systemd/system/hopaxis-node.service
for value in HOPAXIS_ALLOW_MANAGEMENT_RELAYS=1 HOPAXIS_KERNEL_ACTIONS=install; do
    grep -Fxq "$value" node.env
    tr '\000' '\n' <"/proc/$pid/environ" | grep -Fxq "$value"
done
tr '\000' '\n' <"/proc/$pid/environ" | sed -n 's/^HOPAXIS_KERNEL_MANIFEST=//p'
sha256sum /usr/local/bin/hopaxis "/proc/$pid/exe" /etc/systemd/system/hopaxis-node.service | cut -d' ' -f1
cat .installed-hopaxis .installed-hopaxis-node.service .node-install/manifest
for f in node.env enrollment-token node-proxy .node-install/request .node-install/manifest \
        .node-install/marker .node-install/proxy .node-install/ready .node-install/online \
        /etc/systemd/system/hopaxis-node.service.d/*; do
    test -f "$f" && test ! -L "$f" || exit 1
done
{
    sha256sum node.env enrollment-token node-proxy .node-install/* /etc/systemd/system/hopaxis-node.service.d/*
    stat -c '%n %a %u:%g' node.env enrollment-token node-proxy .node-install/* /etc/systemd/system/hopaxis-node.service.d/*
} | LC_ALL=C sort | sha256sum | cut -d' ' -f1
stat -Lc %i /var/lib/hopaxis/node
""").splitlines()
    j.require(len(lines) == 9, "incomplete on-device checksums")
    kernel_pin, file_hash, process_hash, unit_hash, file_record, unit_record, approved, policy_hash, inode = lines
    j.require(file_hash == process_hash == file_record == files["hopaxis-linux-arm64"],
              "installed file, running process or its installation record differs from the approved binary")
    j.require(unit_hash == unit_record == files["hopaxis-node.service"],
              "loaded service and installation record differ from the approved unit")
    j.require(kernel_pin == approved == manifest, "upgrade changed the original local manifest grant")
    node = panel.api("onboarding/" + j.ID)
    j.require(node["phase"] == "online" and node["node_key"], "missing authenticated Node identity")
    view = front_grant.check_grants(panel)
    return dict(pid=pid, binary_sha256=file_hash, process_sha256=process_hash, unit_sha256=unit_hash,
                node_key_hash=j.sha(node["node_key"].encode()), policy_files_sha256=policy_hash,
                state_directory_inode=inode, manifest=kernel_pin, allowed=view["allowed"],
                front="management-relay-front-v1" in node["drivers"], heartbeat=node["last_seen"])


def preserved(first, current):
    for key in ("node_key_hash", "policy_files_sha256", "state_directory_inode", "manifest", "allowed", "front"):
        j.require(first[key] == current[key], "upgrade altered the original " + key)


def maintenance(host, command, reason=None):
    term = j.Terminal(host.vm, command, "upgrade")
    try:
        approval = "upgrade hopaxis-node.service"
        marker = "请输入 " + approval
        phase = term.read(term.prompt, term.token_prompt, marker)
        if reason:
            j.require(phase == term.prompt and term.finish() != 0,
                      "the maintenance script accepted a conflicting request")
            j.require(any(reason in line for line in term.safe_tail()), "missing safe refusal explanation")
        else:
            j.require(phase == marker, "operator confirmation was not requested")
            term.send(approval)
            j.require(term.read(term.prompt, term.token_prompt) == term.prompt and term.finish() == 0,
                      "upgrade failed or requested a replacement identity")
    except Exception:
        print("  Maintenance status", term.safe_tail(), flush=True)
        raise
    finally:
        term.close()


def fresh(panel, previous):
    def current():
        record = panel.api("onboarding/" + j.ID)
        return record.get("online") and record.get("last_seen", "") > previous
    j.wait(current, "did not receive a new authenticated heartbeat", 65)


def exercise(args, host, panel, tmp, old, new, result):
    old_files = expected_files(old / "dev")
    new_files = expected_files(new / "dev")
    j.require(old_files["hopaxis-linux-arm64"] != new_files["hopaxis-linux-arm64"],
              "choose two dev packages containing different ARM64 binaries")
    page = panel.page
    relay.scope_permissions(page, install=True)
    command = front_grant.copy_permissions(panel, installer=True, front=True)
    panel.shot("original-grant")
    relay.install(panel, host, command, tmp)
    panel.route()
    before = snapshot(host, panel, old_files, args.previous_sha256)
    result["before"] = before
    result["before_bytes"] = j.echo(host.vm, args.publish)
    print("Original executable, limited permissions and TCP listener verified", flush=True)

    # This is a separate, explicit maintenance operation on an installed Node.
    # All target files, including the maintenance CLI itself, are rehashed on Linux.
    result["verified_upgrade_files"] = relay.stage(host, new / "dev", args.sha256)
    update = (f"HOPAXIS_VERSION=dev HOPAXIS_SUMS_SHA256={args.sha256} "
              f"sh {relay.BUNDLE}/join-node.sh upgrade --offline {relay.BUNDLE}")
    maintenance(host, update + " --kernel-actions install,upgrade,remove", reason="不能增加授权")
    maintenance(host, update, reason="已停止")
    still_live = snapshot(host, panel, old_files, args.previous_sha256)
    preserved(before, still_live)
    j.require(still_live["pid"] == before["pid"], "a denied operation stopped the running service")
    result["grant_escalation_blocked"] = result["live_replacement_blocked"] = True
    host.run(["systemctl", "stop", relay.UNIT], timeout=60)
    stopped = panel.api("onboarding/" + j.ID)["last_seen"]
    maintenance(host, update)
    fresh(panel, stopped)
    after = snapshot(host, panel, new_files, args.previous_sha256)
    j.require(after["pid"] != before["pid"] and after["binary_sha256"] != before["binary_sha256"],
              "the running binary did not actually change")
    preserved(before, after)
    result["after"] = after
    result["after_bytes"] = j.echo(host.vm, args.publish)
    print("Replaced active binary, retained IX relay and install-only kernel permissions", flush=True)
    j.guest_task("stop", host.vm.name)
    stopped = panel.api("onboarding/" + j.ID)["last_seen"]
    j.guest_task("start", host.vm.name)
    fresh(panel, stopped)
    rebooted = snapshot(host, panel, new_files, args.previous_sha256)
    preserved(before, rebooted)
    result["after_reboot"] = rebooted
    result["after_reboot_bytes"] = j.echo(host.vm, args.publish)
    page.locator("#sheet [data-do=close]").first.click()
    page.locator("#sheet").wait_for(state="hidden")
    page.goto(panel.origin + "/admin#resources")
    page.reload(wait_until="networkidle")
    panel.shot("after-reboot")
    print("Fresh post-boot heartbeat and 64 KiB forwarding on the new binary verified", flush=True)


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--previous-packages", type=Path, required=True)
    parser.add_argument("--previous-sha256", required=True)
    parser.add_argument("--packages", type=Path, required=True)
    parser.add_argument("--sha256", required=True)
    parser.add_argument("--binary", type=Path)
    parser.add_argument("--port", type=int, default=19477)
    parser.add_argument("--publish", type=int, default=33129)
    args = parser.parse_args()
    j.require(1024 <= args.port <= 65534 and 1024 <= args.publish <= 65535
              and args.publish not in (args.port, args.port+1), "invalid loopback ports")
    j.guest_task("prepare")
    os.environ["TMPDIR"] = str(lab.TOOL / "tmp")
    evidence = lab.ROOT / "evidence/upgrade-grant"
    evidence.mkdir(parents=True, exist_ok=True)
    result = dict(case="upgrade-grant", started=relay.now(), passed=False, version="dev",
                  manifest=args.previous_sha256, upgrade_manifest=args.sha256, downloads=[])
    try:
        with ExitStack() as stack:
            binary, new = stack.enter_context(relay.verified_release(args))
            previous = argparse.Namespace(packages=args.previous_packages, sha256=args.previous_sha256, binary=binary)
            _, old = stack.enter_context(relay.verified_release(previous))
            tmp = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="test-upgrade-", dir=lab.ROOT)))
            pin = j.certificates(tmp)
            host = stack.enter_context(_guest("upgrade-" + secrets.token_hex(4), [args.port, args.port+1],
                                             [(args.publish, j.ENTRY)], tmp / "ca.crt", False, False))
            result["initial"] = j.initial(host.vm, "native")
            # Keep the original kernel package available. An ordinary program
            # upgrade must not implicitly authorize a different kernel manifest.
            password = stack.enter_context(j.controller(binary, tmp, args.port, old, pin))
            stack.enter_context(j.mirror(tmp, args.port+1, args.port, result["downloads"]))
            origin = f"https://{j.HOST}:{args.port}"
            page = stack.enter_context(j.chrome(tmp, pin, origin))
            panel = j.Panel(page, origin, f"https://{lab.IP}:{args.port}", pin, args.previous_sha256, evidence)
            panel.login(password, f"https://{lab.IP}:{args.port+1}")
            exercise(args, host, panel, tmp, old, new, result)
            j.check_downloads(result, old)
        result["passed"] = True
    except Exception as error:
        trace = error.__traceback__
        while trace.tb_next and trace.tb_next.tb_frame.f_code.co_filename == __file__:
            trace = trace.tb_next
        detail = str(error) if isinstance(error, (AssertionError, TimeoutError)) else type(error).__name__
        raise SystemExit(f"Upgrade check failed at line {trace.tb_lineno}: {detail[:180]}") from None
    finally:
        result["finished"] = relay.now()
        (evidence / "result.json").write_text(json.dumps(result, ensure_ascii=False, indent=2) + "\n")


if __name__ == "__main__":
    main()
