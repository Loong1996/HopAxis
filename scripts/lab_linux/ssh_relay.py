#!/usr/bin/env python3
"""Exercise SSH installation and a reverse management relay on an IX with no egress."""
import argparse
from contextlib import ExitStack
import json
import os
from pathlib import Path
import re
import sys
import tempfile

sys.dont_write_bytecode = True
import journey as j
import lab
import relay_journey as relay
import ssh_journey as ssh
from ssh_hosts import ssh_hosts

ENDPOINT = f"https://{j.HOST}:{relay.REVERSE}"


def untouched(hosts, panel, account):
    j.require(not panel.api(ssh.BASE)["tasks"], "a rejected request queued an installation")
    j.require(panel.api("onboarding/" + relay.IX)["phase"] == "new", "an unauthorized credential was issued")
    hosts.ix.run(f"""set -eu
test ! -e /etc/hopaxis
if command -v hopaxis || getent passwd {account} >/dev/null; then exit 1; fi
test -z "$(ss -H -lnt 'sport = :{relay.REVERSE}')" """)


def preview_check(result):
    row = result["rows"][0]
    j.require(result["review"] and not row.get("error") and row["node"] == relay.IX,
              "the jump target did not pass SSH preflight")
    j.require(row["relay"] and row["relay_setup"] and row["controller"] == ENDPOINT,
              "preflight did not bind the approved reverse SSH endpoint")
    j.require(row["environment"]["architecture"] == "arm64", "unexpected IX architecture")


def denials(hosts, panel, credentials, account, report):
    row = dict(node=relay.IX, target="restricted", mode="native", controller=panel.manager,
               credentials=credentials)
    req = dict(version="dev", digest=panel.digest, authorized=True, rows=[row])
    rejected = panel.api(ssh.BASE + "/preview", req)
    j.require(not rejected["review"] and "授权" in rejected["rows"][0].get("error", ""),
              "a target without a local relay grant was accepted")
    untouched(hosts, panel, account)
    report["missing_local_grant_rejected"] = True

    allowed = panel.api(ssh.BASE + "/preview", req | {"rows": [row | {"target": "jump-ix"}]})
    preview_check(allowed)
    body = dict(review=allowed["review"], confirm=True, relay_setup=False,
                rows=[dict(node=relay.IX, credentials=credentials)])
    reply = panel.page.request.post(panel.origin + "/api/v2/" + ssh.BASE + "/apply", data=body)
    j.require(reply.status == 422 and "授权" in reply.text(),
              "apply was not rejected without explicit reverse relay authorization")
    untouched(hosts, panel, account)
    report["missing_admin_consent_rejected"] = True


def browser_approval(panel, hosts, credentials, account, report):
    page = panel.page
    page.locator("#sheet [data-do=close]").first.click()
    page.locator("#sheet").wait_for(state="hidden")
    page.goto(panel.origin + "/admin#ssh-installs")
    page.reload(wait_until="networkidle")
    j.require(page.url.endswith("#ssh-installs"), "navigation did not reach the SSH deployment page")
    page.locator('[data-do="ssh-open"]:visible').first.click()
    card = page.locator("#ssh-rows .ssh-row").first
    j.expect(card.locator("[name=sshNode]")).to_have_value(relay.IX)
    card.locator("[name=sshTarget]").select_option("jump-ix")
    j.expect(card.locator("[name=sshProxy]")).to_be_disabled()
    j.expect(card.locator("[name=sshMode]")).to_have_value("native")
    for kind, fields in credentials.items():
        form = card.locator(f'[data-auth="{kind}"]')
        form.locator("[name=sshKey]").set_input_files(
            {"name": "id_ed25519", "mimeType": "application/octet-stream", "buffer": fields["private_key"].encode()})
        if fields.get("passphrase"):
            form.locator("[name=sshPassphrase]").fill(fields["passphrase"])
    page.locator("[name=sshAuthorize]").check()
    with page.expect_response(lambda r: r.url.endswith("/ssh-installs/preview"), timeout=60000) as checked:
        page.locator("#sheet [type=submit]").click()
    j.require(checked.value.ok, "browser SSH preflight failed")
    preview_check(checked.value.json())
    authorize = page.locator("[name=sshRelaySetup]")
    j.expect(authorize).to_be_visible()
    j.expect(authorize).not_to_be_checked()
    j.expect(page.locator('.ssh-check input[type="password"],.ssh-check input[type="file"]')).to_have_count(0)
    panel.shot("confirm-relay")
    page.locator("[name=sshConfirm]").check()
    page.locator("#sheet [type=submit]").click()
    j.expect(page.locator("#sheet-error")).to_contain_text("持续授权")
    untouched(hosts, panel, account)
    report["browser_requires_separate_authorization"] = True
    authorize.check()
    with page.expect_response(lambda r: r.url.endswith("/ssh-installs/apply"), timeout=30000) as accepted:
        page.locator("#sheet [type=submit]").click()
    j.require(accepted.value.ok, "browser SSH approval failed")
    ids = [t["id"] for t in accepted.value.json()["tasks"]]
    j.require(len(ids) == 1, "unexpected number of SSH deployment tasks")
    return ids


def exercise(hosts, panel, tmp, report, args, release):
    report["initial"] = {"front": j.initial(hosts.front.vm, "native"), "ix": j.initial(hosts.ix.vm, "native")}
    check = relay.Relay(panel, hosts, report, args.publish)
    check.check_direct_blocked()
    download = f"https://{lab.IP}:{args.port + 1}"
    relay.install_front(check, tmp, release, download)
    check.apply("create", route=relay.route_for("reverse_ssh", hosts.ix_via_front))

    def has_key():
        current = check.route("reverse_ssh")
        return current if current and current.get("authorized_key") else None

    pending = j.wait(has_key, "front did not publish its restricted SSH key", timeout=60)
    account = pending["ssh_user"]
    j.require(re.fullmatch(r"ha_r_[a-z2-7]{20}", account) and not pending["ready"],
              "an unapproved reverse account was already active")
    panel.evidence = panel.evidence.parent
    login = ssh.credentials(hosts)[1]
    denials(hosts, panel, login, account, report)
    check.mark("Both missing local grant and missing administrator consent rejected")
    ids = browser_approval(panel, hosts, login, account, report)
    check.mark("Real browser approved the restricted reverse SSH grant")
    tasks = j.wait(lambda: ssh.terminal(panel, ids), "SSH task did not finish", 200, interval=.5)
    task = tasks[0]
    steps = [s["stage"] for s in task["steps"]]
    report["steps"] = steps
    j.require(task["status"] == "succeeded", "SSH task failed during " + steps[-1])
    required = ["connect", "prepare", "transfer", "credential", "online"]
    j.require(all(s in steps for s in required) and [steps.index(s) for s in required] ==
              sorted(steps.index(s) for s in required), "deployment did not complete the required stages in order")

    # No fixture creates or authorizes the IX relay user. This inspection is
    # performed only after the production SSH worker completes installation.
    options = hosts.ix.run(["sshd", "-T", "-C", f"user={account},host=localhost,addr=127.0.0.1"]).splitlines()
    restricted = {"authenticationmethods publickey", "maxsessions 0", "allowtcpforwarding remote",
                  f"permitlisten 127.0.0.1:{relay.REVERSE}", "permitopen none", "permittty no",
                  "gatewayports no", "allowagentforwarding no", "forcecommand /bin/false"}
    j.require(restricted.issubset(options), "automated enrollment did not restrict the reverse SSH account")
    report["restricted_account_created_by_worker"] = True
    check.primary = check.ready("reverse_ssh")
    j.require(check.end_to_end(ENDPOINT), "IX did not see the pinned controller certificate")
    check.check_direct_blocked()
    status = check.status()
    j.require(status["online"] and status["node_key"] and status["version"] == "dev",
              "missing authenticated IX heartbeat")
    check.key = status["node_key"]
    report["heartbeat"] = check.active(check.primary)
    _, report["runtime"] = j.local_status(hosts.ix.vm, False, False)
    check.mark("Reverse SSH and authenticated IX heartbeat verified")
    page = panel.page
    page.locator('[data-do=ssh-refresh]').first.click()
    j.expect(page.locator('#ssh-ledger article .status').filter(has_text="已上线")).to_have_count(1, timeout=12000)
    page.locator("#ssh-ledger article summary").first.click()
    panel.shot("online")
    panel.node_id = relay.IX
    panel.route()
    report["tcp_bytes"] = j.echo(hosts.ix.vm, args.publish)
    ssh.redaction(hosts, tmp, [report, tasks])
    check.mark("SSH credentials absent in sampled logs, database and task records",
               forwarded_bytes=report["tcp_bytes"])


def run(args, report, evidence):
    with relay.verified_release(args) as (binary, releases), \
            tempfile.TemporaryDirectory(prefix="test-ssh-relay-", dir=lab.ROOT) as work, ExitStack() as stack:
        tmp = Path(work)
        pin = j.certificates(tmp)
        hosts = stack.enter_context(ssh_hosts(ca=tmp / "ca.crt", allow=[args.port, args.port + 1],
                                              ix_publish=[(args.publish, j.ENTRY)]))
        grants = [ssh.grant("jump", hosts.jump, jump_only=True),
                  ssh.grant("restricted", hosts.ix_via_front, jump="jump", node=relay.IX),
                  ssh.grant("jump-ix", hosts.ix_via_front, jump="jump", node=relay.IX, relay_setup=True)]
        policy = tmp / "targets.json"
        policy.write_text(json.dumps({"parallel": 1, "hosts": grants}))
        password = stack.enter_context(j.controller(binary, tmp, args.port, releases, pin, ssh_targets=policy))
        stack.enter_context(j.mirror(tmp, args.port + 1, args.port, report["downloads"]))
        origin = f"https://{j.HOST}:{args.port}"
        manager = f"https://{lab.IP}:{args.port}"
        page = stack.enter_context(j.chrome(tmp, pin, origin))
        panel = j.Panel(page, origin, manager, pin, args.sha256, evidence / "front")
        panel.evidence.mkdir(exist_ok=True)
        panel.catalog["nodes"][0].update(pool="33114", name="SSH 前置")
        panel.catalog["nodes"].append(dict(id=relay.IX, name="无出向 IX", bind=j.HOST, address=j.HOST, pool=str(j.ENTRY)))
        panel.login(password, f"https://{lab.IP}:{args.port+1}")
        exercise(hosts, panel, tmp, report, args, releases / "dev")
        j.check_downloads(report, releases)


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--packages", type=Path, required=True)
    parser.add_argument("--sha256", required=True)
    parser.add_argument("--binary", type=Path)
    parser.add_argument("--port", type=int, default=19466)
    parser.add_argument("--publish", type=int, default=33121)
    args = parser.parse_args()
    j.require(1024 <= args.port <= 65534 and 1024 <= args.publish <= 65535, "invalid loopback ports")
    j.guest_task("prepare")
    os.environ["TMPDIR"] = str(lab.TOOL / "tmp")
    evidence = lab.ROOT / "evidence/ssh-relay"
    evidence.mkdir(parents=True, exist_ok=True)
    report = dict(case="ssh-relay", started=relay.now(), controller_port=args.port,
                  manifest=args.sha256, events=[], downloads=[], passed=False)
    try:
        run(args, report, evidence)
        report["passed"] = True
    except Exception as error:
        trace = error.__traceback__
        while trace.tb_next and trace.tb_next.tb_frame.f_code.co_filename == __file__:
            trace = trace.tb_next
        detail = str(error) if isinstance(error, (AssertionError, TimeoutError)) else type(error).__name__
        raise SystemExit(f"SSH relay check failed at line {trace.tb_lineno}: {detail[:150]}") from None
    finally:
        report["finished"] = relay.now()
        (evidence / "result.json").write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n")


if __name__ == "__main__":
    main()
