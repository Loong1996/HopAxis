#!/usr/bin/env python3
"""Check install-only kernel and front permissions from one real browser paste."""
import argparse
from contextlib import ExitStack
import json
import os
from pathlib import Path
import shlex
import sys
import tempfile
from types import SimpleNamespace

sys.dont_write_bytecode = True
import journey as j
import lab
import relay_journey as relay

FRONT_FEATURE = "management-relay-front-v1"


def copy_permissions(panel, *, installer, front):
    page = panel.page
    page.locator("[name=joinKernelInstall]").set_checked(installer)
    page.locator("[name=joinRelayFront]").set_checked(front)
    for key in ("joinKernelUpgrade", "joinKernelRemove", "withDrivers"):
        j.expect(page.locator(f"[name={key}]")).not_to_be_checked()
    button = page.locator('[data-do="copy"][data-id="join-recipe"]')
    j.expect(button).to_be_enabled()
    shown = page.locator("#join-recipe").input_value()
    button.click()
    j.wait(lambda: page.evaluate("navigator.clipboard.readText()") == shown, "grant clipboard mismatch", 5)
    command = page.evaluate("navigator.clipboard.readText()")
    j.require(command == shown and panel.pin in command and panel.digest in command and
              panel.manager in command and "HOPAXIS_MIRROR_ONLY=1" in command, "untrusted grant command")
    # Inspect the actual command to detect an unexpected implicit grant.
    # Never execute the parsed arguments. The PTY gets the original clipboard.
    lines = [line for line in command.splitlines() if "sh ./join-node.sh " in line]
    j.require(len(lines) == 1, "ambiguous launcher")
    args = shlex.split(lines[0])
    modern = page.locator("#join-grants").count() == 1
    if modern:
        expected = set()
        if not installer:
            expected.add("HOPAXIS_ALLOW_KERNELS=0")
        if not front:
            expected.add("HOPAXIS_ALLOW_MANAGEMENT_RELAYS=0")
        j.require(set(args[:args.index("sh")]) == expected, "unexpected grant opt-outs")
    j.require(args.count("--allow-management-relays") == int(front and not modern)
              and args.count("--kernel-actions") == int(installer)
              and "--drivers" not in args, "command grants differ from selected checkboxes")
    if installer:
        j.require(args[args.index("--kernel-actions") + 1] == "install", "selected more than kernel install")
    return command


def inventory(panel):
    node = panel.api("kernels?node=" + j.ID)["nodes"][0]
    return node if node.get("supported") else None


def check_grants(panel):
    row = j.wait(lambda: inventory(panel), "no authenticated kernel inventory", timeout=60)
    j.require(row["id"] == j.ID and row["allowed"] == ["install"] and row["manifest"] == panel.digest,
              "node did not report exactly the selected kernel action and approved manifest")
    j.require(row["source"] == "controller", "controller could not identify the approved kernel package")
    front = next(f for f in panel.api("management-relays")["fronts"] if f["id"] == j.ID)
    j.require(front["online"] and front["enabled"] and
              FRONT_FEATURE in panel.api("onboarding/" + j.ID)["drivers"],
              "node did not advertise the selected front relay capability")
    return row


def binding(vm):
    # Only compare checksums of public binding and policy files. No private
    # key or persistent Node data crosses this diagnostic SSH channel.
    return j.ssh(vm, """set -eu
sha256sum /etc/hopaxis/node.env /etc/hopaxis/.node-install/request \
    /etc/hopaxis/.node-install/manifest /etc/systemd/system/hopaxis-node.service
if test -d /etc/systemd/system/hopaxis-node.service.d; then
    find /etc/systemd/system/hopaxis-node.service.d -type f -name '*.conf' -exec sha256sum '{}' + | sort
fi
""")


def incorrect_repeat(vm, panel, command, pid, key, config):
    term = j.Terminal(vm, command, "front-grant")
    try:
        j.require(term.confirm(panel.pin) == term.prompt, "changed grants requested a new credential")
        # Environment defaults only apply at first installation. A repeat
        # with the same locked action list opens the original journal and
        # cannot change permissions. Different action lists must be refused.
        if "HOPAXIS_ALLOW_MANAGEMENT_RELAYS=0 " in command and "--kernel-actions" in command:
            j.require(term.finish() == 0 and "识别到本脚本的原机安装".encode() in term.data,
                      "existing installation was not recognized")
        else:
            j.require(term.finish() != 0, "a command with a different action list was accepted")
            j.require(any("不符" in line or "不一致" in line or "授权" in line for line in term.safe_tail()),
                      "missing explanation for the mismatched grants")
    finally:
        term.close()
    j.require(binding(vm) == config, "reissuing a different command modified the local configuration")
    j.require(j.local_status(vm, False, False)[0] == pid and panel.api("onboarding/" + j.ID)["node_key"] == key,
              "incorrect repeat changed the service process or identity")
    check_grants(panel)


def install_realm(panel, result):
    node = check_grants(panel)

    def realm(view):
        return next(item for item in view["items"] if item["driver"] == "realm")

    j.require(realm(node)["state"] == "missing", "the clean install unexpectedly preinstalled Realm")
    target = {"node": j.ID, "driver": "realm"}
    request = {"action": "install", "targets": [target]}
    preview = panel.api("kernels/preview", request)
    j.require(len(preview["targets"]) == 1 and not preview["impact"], "wrong kernel preview scope")
    tasks = panel.api("kernels/apply", request | {"review": preview["review"]})["tasks"]
    j.require(len(tasks) == 1 and tasks[0]["manifest"] == panel.digest, "kernel task was not manifest-bound")

    def completed():
        directory = panel.api("kernels?node=" + j.ID)
        task = next(t for t in directory["tasks"] if t["id"] == tasks[0]["id"])
        j.require(task["status"] not in ("failed", "cancelled", "expired"), "authorized Realm install failed")
        item = realm(directory["nodes"][0])
        if task["status"] == "succeeded" and item["state"] == "ready" and item.get("managed"):
            return item
        return None

    installed = j.wait(completed, "the node did not report a managed Realm installation", timeout=100, interval=.8)
    j.wait(lambda: "realm" in panel.api("onboarding/" + j.ID)["drivers"], "Realm not visible on heartbeat", 45)
    result["installed"] = {"driver": "realm", "version": installed["version"], "managed": True}
    result["denied"] = []
    for action in ("upgrade", "remove"):
        reply = panel.page.request.post(panel.origin + "/api/v2/kernels/preview",
                                        data={"action": action, "targets": [target]})
        j.require(reply.status in (403, 409, 422) and "未授权" in reply.text(),
                  f"the restricted kernel grant did not block {action}")
        result["denied"].append(action)
    j.require(len(panel.api("kernels")["tasks"]) == 1, "denied action unexpectedly created a kernel task")


def exercise(vm, panel, tmp, published, result):
    page = panel.page
    modern = relay.scope_permissions(page, install=True)
    result["default_off"] = not modern
    other = [copy_permissions(panel, installer=i, front=f)
             for i, f in ((False, False), (True, False), (False, True))]
    chosen = copy_permissions(panel, installer=True, front=True)
    j.require(len(set(other + [chosen])) == 4, "wizard did not regenerate each distinct grant combination")
    page.locator("#join-grants" if modern else "#join-advanced").scroll_into_view_if_needed()
    panel.shot("install-and-front-only")
    result["clipboard_sha256"] = j.sha(chosen.encode())
    # No service drop-in, config upload or guest-side change outside this
    # exact copied command. Other combinations are tried only after enrollment.
    target = SimpleNamespace(vm=vm, ssh_config=vm / "ssh_config", alias="vm")
    key, result["heartbeat"] = relay.install(panel, target, chosen, tmp)
    pid, result["runtime"] = j.local_status(vm, False, False)
    config = binding(vm)
    first = check_grants(panel)
    result["grants"] = {"front": True, "allowed": first["allowed"], "manifest": first["manifest"]}
    result["initial_policy_sha256"] = j.sha(config.encode())
    print("Approved manifest, install-only action and management front reported", flush=True)
    for changed in other:
        incorrect_repeat(vm, panel, changed, pid, key, config)
    result["unchanged_grant_retries"] = len(other)
    result["rejected_action_list_changes"] = 2 if modern else len(other)
    print("All three repeated selections left the original grants and identity unchanged", flush=True)
    install_realm(panel, result)
    j.require(binding(vm) == config and j.local_status(vm, False, False)[0] == pid,
              "kernel install overwrote policy or restarted the Node")
    check_grants(panel)
    panel.catalog["templates"] = [{"id": "loop", "name": "Realm 新装验证", "driver": "realm",
                                   "protocol": "tcp", "allow": [j.HOST], "paths": [{"entry": j.ID}]}]
    panel.catalog["services"] = [{"id": "echo", "template_id": "loop",
                                  "target": f"{j.HOST}:{j.ECHO}", "port": j.ENTRY}]
    panel.apply()
    result["realm_tcp_bytes"] = j.echo(vm, published)
    page.locator("#sheet [data-do=close]").first.click()
    page.locator("#sheet").wait_for(state="hidden")
    page.goto(panel.origin + "/admin#kernels")
    page.reload(wait_until="networkidle")
    panel.shot("managed-realm")
    # Confirm that boot loads the same local permissions and managed driver.
    j.guest_task("stop", vm.name)
    before = panel.api("onboarding/" + j.ID)["last_seen"]
    j.guest_task("start", vm.name)

    def resumed():
        record = panel.api("onboarding/" + j.ID)
        return record if record["online"] and record["last_seen"] > before else None

    current = j.wait(resumed, "no fresh authenticated heartbeat after reboot", timeout=55)
    j.require(current["node_key"] == key and "realm" in current["drivers"] and binding(vm) == config,
              "reboot changed grant, identity or managed driver")
    check_grants(panel)
    result["post_boot_heartbeat"] = current["last_seen"]
    result["after_reboot_bytes"] = j.echo(vm, published)
    print("Realm installed and forwarded 64 KiB. Upgrade and removal remained restricted.", flush=True)


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--packages", type=Path, required=True)
    parser.add_argument("--sha256", required=True)
    parser.add_argument("--binary", type=Path)
    parser.add_argument("--port", type=int, default=19471)
    parser.add_argument("--publish", type=int, default=33125)
    args = parser.parse_args()
    j.require(1024 <= args.port <= 65534 and 1024 <= args.publish <= 65535, "invalid loopback ports")
    j.guest_task("prepare")
    os.environ["TMPDIR"] = str(lab.TOOL / "tmp")
    evidence = lab.ROOT / "evidence/front-grant-current"
    evidence.mkdir(parents=True, exist_ok=True)
    result = dict(case="front-grant", started=relay.now(), manifest=args.sha256, downloads=[], passed=False)
    try:
        with relay.verified_release(args) as (binary, releases), \
                tempfile.TemporaryDirectory(prefix="test-grants-", dir=lab.ROOT) as work, ExitStack() as stack:
            tmp = Path(work)
            pin = j.certificates(tmp)
            vm = stack.enter_context(j.machine("front-grant", tmp, args.port, args.publish))
            result["initial"] = j.initial(vm, "native")
            password = stack.enter_context(j.controller(binary, tmp, args.port, releases, pin))
            stack.enter_context(j.mirror(tmp, args.port+1, args.port, result["downloads"]))
            origin = f"https://{j.HOST}:{args.port}"
            page = stack.enter_context(j.chrome(tmp, pin, origin))
            panel = j.Panel(page, origin, f"https://{lab.IP}:{args.port}", pin, args.sha256, evidence)
            panel.login(password, f"https://{lab.IP}:{args.port+1}")
            exercise(vm, panel, tmp, args.publish, result)
            j.check_downloads(result, releases)
        result["passed"] = True
    except Exception as error:
        trace = error.__traceback__
        while trace.tb_next and trace.tb_next.tb_frame.f_code.co_filename == __file__:
            trace = trace.tb_next
        detail = str(error) if isinstance(error, (AssertionError, TimeoutError)) else type(error).__name__
        raise SystemExit(f"Initial grant check failed at line {trace.tb_lineno}: {detail[:180]}") from None
    finally:
        result["finished"] = relay.now()
        (evidence / "result.json").write_text(json.dumps(result, indent=2, ensure_ascii=False) + "\n")


if __name__ == "__main__":
    main()
