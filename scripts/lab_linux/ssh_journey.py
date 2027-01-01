#!/usr/bin/env python3
"""Run a real controller's SSH workflow against a direct host and a second
Debian guest behind a restricted jump. Never accept network targets as input.
"""
import argparse
from contextlib import ExitStack
import json
import os
from pathlib import Path
import subprocess
import tempfile
import time

import journey as j
import lab
from ssh_hosts import ssh_hosts

BASE = "ssh-installs"


def grant(name, host, **fields):
    return dict(id=name, fingerprint=host.fingerprint, host=host.host, user=host.user, port=host.port) | fields


def credentials(hosts):
    return [
        {"host": {"password": hosts.front.password}},
        {"host": {"private_key": hosts.ix.encrypted_key.read_text(), "passphrase": hosts.ix.passphrase},
         "jump": {"private_key": hosts.jump.key.read_text()}},
    ]


def login(panel, password):
    page = panel.page
    page.goto(panel.origin + "/admin#resources", wait_until="networkidle")
    page.locator("#password").fill(password)
    page.locator("#login [type=submit]").click()
    page.locator("#shell .console main").wait_for()
    state = panel.api("state")
    j.require(state["fingerprint"] == panel.pin and state["controller"] == panel.manager, "identity mismatch")


def apply(panel, preview, rows):
    ready = {item["node"] for item in preview["rows"] if not item.get("error")}
    q = {"review": preview["review"], "confirm": True,
         "rows": [{"node": row["node"], "credentials": row["credentials"]} for row in rows if row["node"] in ready]}
    if any(row.get("kernel_actions") or row.get("relay_front") for row in rows):
        denied = panel.page.request.post(panel.origin+"/api/v2/"+BASE+"/apply", data=q)
        j.require(denied.status==422, "local privileges did not require approval")
        q["allow_local"]=True
    r = panel.api(BASE + "/apply", q)
    dup = panel.api(BASE + "/apply", q)
    j.require(sorted(t["id"] for t in r["tasks"]) == sorted(t["id"] for t in dup["tasks"]),
              "a repeated approval created another installation")
    return [t["id"] for t in r["tasks"]]


def terminal(panel, ids):
    tasks = [t for t in panel.api(BASE)["tasks"] if t["id"] in ids]
    if len(tasks) == len(ids) and not any(t["status"] in ("queued", "running", "verifying", "cancelling") for t in tasks):
        return tasks


def redaction(hosts, tmp, records):
    h = [hosts.front, hosts.ix, hosts.jump]
    sensitive = [v for host in h for v in (host.password, host.passphrase, host.key.read_text().splitlines()[1]) if v]
    def check(data):
        for credential in sensitive:
            j.require(credential.encode() not in data, "SSH credential found in task, file, log or process")
    for name in ("controller.db", "controller.db-wal"):
        p = tmp / "data" / name
        if p.exists():
            check(p.read_bytes())
    check((tmp / "controller.log").read_bytes())
    check(json.dumps(records).encode())
    for host in (hosts.front, hosts.ix):
        check(host.run("journalctl -q --no-pager -u hopaxis-node -u ssh -u docker --output=cat").encode())
        check(host.run("cat /proc/[0-9]*/cmdline /proc/[0-9]*/environ 2>/dev/null || :").encode())
        host.run("test -z \"$(find /tmp -name 'hopaxis-transfer.*' -print -quit)\"")


def browser(panel, rows, mode):
    page = panel.page
    page.goto(panel.origin + "/admin#ssh-installs")
    page.reload(wait_until="networkidle")
    page.locator('[data-do="ssh-open"]:visible').first.click()
    j.expect(page.locator("[name=sshManager]")).to_have_value(panel.manager)
    page.locator(".ssh-form > details > summary").click()
    csv = "node,target,mode,drivers\n" + "".join(
        f"{r['node']},{r['target']},{r['mode']},{int(r['drivers'])}\n" for r in rows)
    page.locator("[name=sshCSV]").set_input_files({"name": "lab.csv", "mimeType": "text/csv", "buffer": csv.encode()})
    j.expect(page.locator("#ssh-rows .ssh-row")).to_have_count(2)
    for width in [1440, 360]:
        page.set_viewport_size({"width": width, "height": 900})
        j.require(page.evaluate("""() => {
            const panel=document.querySelector('#sheet .sheet-body')
            return panel.scrollWidth<=panel.clientWidth+2 && document.documentElement.scrollWidth<=innerWidth
        }"""), "SSH deployment form overflows")
        panel.shot("ssh-setup-" + str(width))
    page.set_viewport_size({"width": 1440, "height": 950})
    for i, row in enumerate(rows):
        card = page.locator("#ssh-rows .ssh-row").nth(i)
        j.expect(card.locator("[name=sshNode]")).to_have_value(row["node"])
        j.expect(card.locator("[name=sshTarget]")).to_have_value(row["target"])
        j.expect(card.locator("[name=sshMode]")).to_have_value(row["mode"])
        if row.get("kernel_actions"):
            card.locator(".ssh-grants summary").click()
            card.locator("[name=sshGrant-install]").check()
            if row.get("relay_front"):
                card.locator("[name=sshFront]").check()
        for who, auth in row["credentials"].items():
            box = card.locator('[data-auth="' + who + '"]')
            if "password" in auth:
                box.locator("[name=sshAuth]").select_option("password")
                box.locator("[name=sshPassword]").fill(auth["password"])
            else:
                box.locator("[name=sshKey]").set_input_files({
                    "name": "id_ed25519", "mimeType": "application/octet-stream",
                    "buffer": auth["private_key"].encode()})
                if "passphrase" in auth:
                    box.locator("[name=sshPassphrase]").fill(auth["passphrase"])
    page.locator("[name=sshAuthorize]").check()
    page.locator('#sheet [type=submit]').click()
    page.locator("[name=sshConfirm]").wait_for(timeout=60000)
    j.expect(page.locator(".ssh-check .ssh-row")).to_have_count(2)
    j.require(page.locator('.ssh-check input[type="password"],.ssh-check input[type="file"]').count()==0,
              "review contains credential fields")
    panel.shot("ssh-review")
    if page.locator("[name=sshAllowLocal]").count():
        page.locator("[name=sshAllowLocal]").check()
    page.locator("[name=sshConfirm]").check()
    with page.expect_response(lambda resp: resp.url.endswith("/ssh-installs/apply")) as response:
        page.locator('#sheet [type=submit]').click()
    j.require(response.value.ok, "UI deployment not accepted")
    page.locator("#ssh-ledger article").first.wait_for()
    return [t["id"] for t in response.value.json()["tasks"]]


def exercise(hosts, panel, mode, tmp, results, ui=False, grants=False):
    conn = credentials(hosts)
    nodes = ["front", "ix"]
    panel.catalog = {"nodes": [{"id": name, "name": name, "address": f"127.0.0.{i+1}",
                               "bind": j.HOST, "pool": str(j.ENTRY)} for i, name in enumerate(nodes)]}
    panel.apply()
    rows = [{"target": "direct" if i == 0 else "jump-ix", "node": name, "credentials": conn[i],
             "mode": mode if i == 0 or mode == "native" else "docker",
             "drivers": i == 1 and mode == "native", "controller": panel.manager} for i, name in enumerate(nodes)]
    request = {"version": "dev", "digest": panel.digest, "authorized": True, "rows": rows}
    initial = panel.api(BASE)
    j.require(initial["enabled"] and initial["parallel"] == 2, "target policy is not active")
    for host in (hosts.front, hosts.ix):
        j.initial(host.vm, "ssh")
    if grants:
        blocked = panel.api(BASE+"/preview",request | {"rows":[rows[0] | {"kernel_actions":"remove"}]})
        j.require(not blocked["review"] and blocked["rows"][0].get("error"), "excess grant accepted")
        for i, row in enumerate(rows):
            row.update(kernel_actions="install",relay_front=i==0)
    wrong = panel.api(BASE + "/preview", request | {"rows": [rows[0] | {"target": "changed"}]})
    j.require(not wrong["review"] and "指纹不符" in wrong["rows"][0]["error"], "wrong host key not rejected")
    results["wrong_key_blocked"] = True
    print("SSH host key mismatch rejected", flush=True)
    if ui:
        ids = browser(panel, rows, mode)
    else:
        preview = panel.api(BASE + "/preview", request)
        for row in preview["rows"]:
            if row.get("error"):
                print("Failed preflight", row["node"], row["error"], flush=True)
        j.require(all(not row.get("error") and row["environment"]["architecture"] == "arm64"
                      for row in preview["rows"]), "environment preflight did not pass")
        for host in (hosts.front, hosts.ix):
            host.run("test ! -e /etc/hopaxis && ! command -v hopaxis")
        ids = apply(panel, preview, rows)
    j.require(len(ids) == 2, "expected two individual tasks")
    print("SSH authorized deployment started", flush=True)
    tasks = j.wait(lambda: terminal(panel, ids), "deployment deadline exceeded", timeout=210, interval=.4)
    results["tasks"] = tasks
    for t in tasks:
        print(t["node"], t["mode"], t["status"], t.get("error", ""),
              [s["stage"] for s in t["steps"]], flush=True)
    j.require(all(t["status"] == "succeeded" for t in tasks), "SSH deployment failed")
    if grants:
        def grants_ready():
            directory = panel.api("kernels")
            return len(directory["nodes"])==2 and all(n.get("allowed")==["install"] and
                n.get("manifest")==panel.digest for n in directory["nodes"])
        j.wait(grants_ready, "local grants were not reported", timeout=20)
        j.require("management-relay-front-v1" in panel.api("onboarding/front")["drivers"] and
                  "management-relay-front-v1" not in panel.api("onboarding/ix")["drivers"], "relay permission mismatch")
        results["per_host_authorization"]=True
    redaction(hosts, tmp, results)
    panel.catalog["templates"] = [{"id": "echo", "name": "SSH 回环", "protocol": "tcp", "driver": "native",
                                  "meter": True, "allow": [j.HOST], "paths": [{"entry": n} for n in nodes]}]
    panel.catalog["services"] = [{"id": "test", "template_id": "echo", "target": f"{j.HOST}:{j.ECHO}", "port": j.ENTRY}]
    panel.apply()
    results["verified"] = []
    for i, host in enumerate((hosts.front, hosts.ix)):
        row = rows[i]
        n = row["node"]
        state = panel.api("onboarding/" + n)
        j.require(state["phase"] == "online" and state["version"] == "dev" and state["node_key"], "heartbeat missing")
        if row["drivers"] or row["mode"] != "native":
            j.require({"realm", "gost"} <= set(state["drivers"]), "drivers missing")
        _, local = j.local_status(host.vm, row["mode"] != "native", row["mode"] == "compose")
        results["verified"].append(dict(node=n, heartbeat=state["last_seen"], local=local,
                                        tcp_bytes=j.echo(host.vm, results["publish"] + i)))
    second = panel.api(BASE + "/preview", request)
    j.require(not second["review"] and all(v.get("error") for v in second["rows"]),
              "a live identity was offered fresh SSH enrollment")
    results["repeat_blocked"] = True
    if ui:
        # The deployed dashboard should show final receipts without a manual refresh.
        j.expect(panel.page.locator('#ssh-ledger article .status').filter(has_text='已上线')).to_have_count(2, timeout=16000)
        panel.page.locator('[data-do=ssh-refresh]').click()
        j.expect(panel.page.locator('#ssh-ledger article .status').filter(has_text='已上线')).to_have_count(2, timeout=12000)
        panel.page.locator('#ssh-ledger article summary').first.click()
        panel.shot("ssh-complete")


def main():
    os.umask(0o077)
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--binary", type=Path, required=True)
    p.add_argument("--packages", type=Path, required=True)
    p.add_argument("--sha256", required=True)
    p.add_argument("--port", type=int, default=19520)
    p.add_argument("--publish", type=int, default=32020)
    p.add_argument("--docker", action="store_true")
    p.add_argument("--ui", action="store_true")
    p.add_argument("--grants", action="store_true")
    args = p.parse_args()
    mode = "compose" if args.docker else "native"
    binary = args.binary.resolve()
    j.require(j.sha((args.packages / "SHA256SUMS").read_bytes()) == args.sha256, "manifest mismatch")
    j.guest_task("prepare")
    evidence = lab.ROOT / "evidence" / ("ssh-" + mode + ("-ui" if args.ui else "") + ("-grants" if args.grants else ""))
    evidence.mkdir(parents=True, exist_ok=True, mode=0o700)
    results = {"mode": mode, "digest": args.sha256, "passed": False, "publish": args.publish}
    try:
        with tempfile.TemporaryDirectory(dir=lab.ROOT) as work, ExitStack() as stack:
            tmp = Path(work)
            releases = tmp / "releases"
            subprocess.run([binary, "mirror", "prepare", "--from", args.packages.resolve(), "--to", releases,
                            "--version", "dev", "--sha256", args.sha256], check=True)
            pin = j.certificates(tmp)
            port = args.port
            hosts = stack.enter_context(ssh_hosts(allow=[port], ix_allow=[port], password=True, docker=args.docker,
                        ca=tmp / "ca.crt", front_publish=[(args.publish, j.ENTRY)], ix_publish=[(args.publish+1, j.ENTRY)]))
            targets = tmp / "targets.json"
            auth = dict(kernel_actions="install",relay_front=True) if args.grants else {}
            targets.write_text(json.dumps({"parallel": 2, "hosts": [
                grant("direct", hosts.front, user="lab", node="front", **auth),
                grant("changed", hosts.front, user="lab", fingerprint=hosts.ix.fingerprint, node="front", **auth),
                grant("jump", hosts.jump, jump_only=True),
                grant("jump-ix", hosts.ix_via_front, jump="jump", node="ix", kernel_actions="install" if args.grants else ""),
            ]}))
            password = stack.enter_context(j.controller(binary, tmp, port, releases, pin, ssh_targets=targets))
            origin = f"https://{j.HOST}:{port}"
            page = stack.enter_context(j.chrome(tmp, pin, origin))
            panel = j.Panel(page, origin, f"https://{lab.IP}:{port}", pin, args.sha256, evidence)
            login(panel, password)
            exercise(hosts, panel, mode, tmp, results, args.ui, args.grants)
            results["passed"] = True
    finally:
        (evidence / "result.json").write_text(json.dumps(results, ensure_ascii=False, indent=2) + "\n")


if __name__ == "__main__":
    main()
