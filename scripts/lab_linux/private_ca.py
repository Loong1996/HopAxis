#!/usr/bin/env python3
"""Check first-download trust against a real controller with its own default CA."""
import argparse
from contextlib import contextmanager, ExitStack
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import socket
import ssl
import subprocess as sp
import sys
import tempfile

sys.dont_write_bytecode = True
import journey as j
import lab
import relay_journey as relay
from ssh_journey import login

INVALID = "outside-san.test"
# The stock controller also covers this DNS name. It represents a different
# HTTPS origin on the same approved loopback listener, with a valid leaf SAN.
ALIAS = "controller"
CASES = ("curl", "wget", "san", "mirror", "wget-mirror")


def verified_leaf(ca, port, hostname):
    context = ssl.create_default_context(cafile=ca)
    with socket.create_connection((j.HOST, port), timeout=5) as raw, \
            context.wrap_socket(raw, server_hostname=hostname) as tls:
        leaf = tls.getpeercert(binary_form=True)
    key = sp.run(["openssl", "x509", "-inform", "DER", "-pubkey", "-noout"], input=leaf,
                 capture_output=True, check=True).stdout
    der = sp.run(["openssl", "pkey", "-pubin", "-outform", "DER"], input=key,
                 capture_output=True, check=True).stdout
    return j.sha(der)


@contextmanager
def controller(binary, tmp, port, releases, host):
    data = tmp / "data"
    ca = data / "controller-ca.pem"
    log = tmp / "controller.log"
    command = [binary, "controller", "--listen", f"{j.HOST}:{port}", "--data", data,
               "--release-dir", releases, "--advertise", f"https://{host}:{port}"]
    env = {k: v for k, v in os.environ.items() if not k.startswith("HOPAXIS_")}
    with log.open("wb") as out, sp.Popen(command, cwd=tmp, stdout=out, stderr=out, env=env) as task:
        try:
            def ready():
                j.require(task.poll() is None, "default controller did not start")
                return ca.is_file() and "公钥指纹".encode() in log.read_bytes()
            j.wait(ready, "the controller did not generate its public CA", 30)
            pin = verified_leaf(ca, port, j.HOST)
            j.require(pin.encode() in log.read_bytes(), "controller SPKI and startup fingerprint differ")
            # Host-side browser/API trust only. The guest is never given --ca.
            shutil.copyfile(ca, tmp / "ca.crt")
            yield ca, pin, (data / "admin-password").read_text().strip()
        finally:
            if task.poll() is None:
                task.terminate()
                try:
                    task.wait(timeout=12)
                except sp.TimeoutExpired:
                    task.kill()
                    task.wait()


@contextmanager
def machine(case, port, publish):
    name = f"ca-{case}-{secrets.token_hex(3)}"
    vm = lab.VMS / name
    args = ["create", name, "--allow", str(port), "--publish", f"{publish}:{j.ENTRY}"]
    if case in ("san", "mirror", "wget-mirror"):
        args += ["--hostname", INVALID if case == "san" else ALIAS]
    try:
        j.guest_task(*args)
        policy = json.loads((vm / "instance.json").read_text())
        j.require(not policy["ca"] and policy["allow"] == [[port, port]], "unexpected guest trust or egress")
        yield vm
    finally:
        if (vm / "instance.json").is_file():
            j.guest_task("destroy", name, "--force")


def store_hash(vm):
    return j.ssh(vm, """set -eu
test ! -e /usr/local/share/ca-certificates/lab.crt
{
  find /etc/ssl/certs /usr/share/ca-certificates /usr/local/share/ca-certificates \
      -type f -exec sha256sum '{}' +
  find /etc/ssl/certs -type l -printf '%p -> %l\\n'
  sha256sum /etc/ca-certificates.conf
} | LC_ALL=C sort | sha256sum | cut -d' ' -f1""")


def untrusted_by_os(vm, case, origin):
    # Execute the actual remaining downloader without any injected PEM or
    # custom environment. A host name resolution error does not count.
    path = origin + "/releases/dev/SHA256SUMS"
    if case in ("wget", "wget-mirror"):
        command = "wget --no-config --no-netrc --no-hsts --tries=1 --timeout=5 --https-only -qO /dev/null "
        expected = "5"
    else:
        command = "curl -q -fsS --proto '=https' --max-time 6 -o /dev/null "
        expected = "60"
    status = j.ssh(vm, command + path + " 2>/dev/null; echo $?")
    j.require(status == expected, "ordinary guest TLS did not reject the private chain")


def temporary_files_clean(vm, public_ca):
    # The prefix contains public certificate data, never a private key.
    prefix = public_ca.splitlines()[1]
    j.require(re.fullmatch(r"[A-Za-z0-9+/=]{32,96}", prefix), "unexpected public CA encoding")
    temporary = j.ssh(vm, """find /tmp /var/tmp -name 'hopaxis-*' -print""")
    if temporary:
        paths = j.ssh(vm, "find /tmp /var/tmp -path '*/hopaxis-*' -printf '%p %s\\n'")
        print("  Unexpected staging files", re.sub(r"[a-zA-Z0-9]{18,}", "[redacted]", paths)[:380])
        raise AssertionError("staging files left in guest")
    remaining = j.ssh(vm, f"find /tmp /var/tmp -type f -size -128k -exec grep -lF '{prefix}' '{{}}' + || :")
    j.require(not remaining, "public CA not removed from temporary files")


def wizard(panel, password):
    login(panel, password)
    release = panel.api("node-packages")
    j.require(not release["settings"].get("public_url") and
              any(r["digest"] == panel.digest and r["version"] == "dev" and
                  r["kind"] == "local" for r in release["releases"]),
              "not the default verified controller catalog")
    panel.apply()
    panel.page.reload(wait_until="networkidle")
    panel.page.locator(f'[data-do="enroll"][data-id="{j.ID}"]:visible').first.click()
    j.expect(panel.page.locator("[name=deploy]")).to_have_value("native")
    j.expect(panel.page.locator("[name=source]")).to_have_value("auto")
    j.expect(panel.page.locator("[name=manager]")).to_have_value(panel.manager)
    j.expect(panel.page.locator("[name=joinCA]")).to_have_value("")
    j.expect(panel.page.locator("#join-token")).to_have_count(0)


def clipboard(panel, source, public_ca, trusted):
    page = panel.page
    button = page.locator('[data-do="copy"][data-id="join-recipe"]')
    j.expect(button).to_be_enabled()
    button.scroll_into_view_if_needed()
    shown = page.locator("#join-recipe").input_value()
    button.click()
    j.wait(lambda: page.evaluate("navigator.clipboard.readText()") == shown, "clipboard mismatch", 6)
    command = page.evaluate("navigator.clipboard.readText()")
    j.require(command == shown and source in command and panel.digest in command and panel.pin in command,
              "copy omitted its source, manifest or enrollment pin")
    j.require("HOPAXIS_MIRROR_ONLY=1" in command and "PRIVATE KEY" not in command
              and "--no-check-certificate" not in command and "--insecure" not in command
              and not re.search(r"\bcurl[^\n]*\s-k(?:\s|$)", command), "invalid public launcher TLS policy")
    if trusted:
        j.require(command.count("-----BEGIN CERTIFICATE-----") == 1
                  and ("download_root='" + public_ca + "'") in command,
                  "copied public CA differs from this controller's own CA")
    else:
        j.require("-----BEGIN CERTIFICATE-----" not in command and public_ca.splitlines()[1] not in command,
                  "the controller's CA was incorrectly delegated to an unapproved origin")
    return command


def rejected(panel, vm, source, public_ca, label):
    button = panel.page.locator('[data-do="copy"][data-id="join-recipe"]')
    if not button.is_enabled():
        j.expect(panel.page.locator("#join-recipe")).to_have_count(0)
        panel.shot("disabled-" + label)
        return "copy disabled"
    command = clipboard(panel, source, public_ca, False)
    panel.shot("rejected-" + label)
    term = j.Terminal(vm, command, "negative")
    try:
        j.require(term.read(term.prompt, term.fingerprint) == term.prompt and term.finish() != 0,
                  "an untrusted source was allowed to reach the verified installer")
        j.require(any(any(x in line for x in ("证书", "SSL", "TLS", "CA")) for line in term.safe_tail()),
                  "the untrusted download did not produce certificate guidance")
        j.require(panel.api("onboarding/" + j.ID)["phase"] == "new", "unexpected credential or registration")
        j.ssh(vm, "test ! -e /etc/hopaxis && ! command -v hopaxis")
    finally:
        term.close()
    return "no embedded CA, HTTPS refused"


def enrollment(panel, vm, case, public_ca, tmp, report, publish):
    command = clipboard(panel, panel.manager + "/releases", public_ca, True)
    panel.shot("auto-controller")
    report.update(clipboard_sha256=j.sha(command.encode()), embedded_controller_ca=True)
    term = j.Terminal(vm, command, case)
    try:
        j.require(term.confirm(panel.pin) == term.token_prompt, "verified command did not reach hidden prompt")
        term.hidden(panel.issue())
        j.require(term.read(term.prompt, term.token_prompt, timeout=150) == term.prompt and term.finish() == 0,
                  "enrollment with the automatic private CA failed")
        j.inspect_logs(vm, term, False, tmp)
        term.clean(command.encode())
        (panel.evidence / "command.txt").write_bytes(command.encode())
    except Exception:
        print("  Installer diagnostics", term.safe_tail(), flush=True)
        raise
    finally:
        term.close()
    key, report["heartbeat"] = panel.online(False)
    _, report["runtime"] = j.local_status(vm, False, False)
    temporary_files_clean(vm, public_ca)
    j.require(store_hash(vm) == report["original_trust_store"], "installation changed the OS trust store")
    untrusted_by_os(vm, case, panel.manager)
    panel.route()
    report["tcp_bytes"] = j.echo(vm, publish)
    j.guest_task("stop", vm.name)
    last = panel.api("onboarding/" + j.ID)["last_seen"]
    j.guest_task("start", vm.name)

    def fresh():
        record = panel.api("onboarding/" + j.ID)
        return record if record.get("online") and record["last_seen"] > last else None

    state = j.wait(fresh, "failed to reconnect without a system CA", 60)
    j.require(state["node_key"] == key, "reboot changed the registered identity")
    j.local_status(vm, False, False)
    report["post_boot_heartbeat"] = state["last_seen"]
    report["after_reboot_bytes"] = j.echo(vm, publish)


def exercise(args, binary, releases, case, report, evidence):
    port = args.port
    with tempfile.TemporaryDirectory(prefix="test-private-ca-", dir=lab.ROOT) as work, ExitStack() as stack:
        tmp = Path(work)
        if case == "san":
            # Existing internal CA and certificate, then an advertised origin
            # not covered by that certificate. No certificate material edited.
            with controller(binary, tmp, port, releases, lab.IP) as (_, first_pin, _):
                pass
        host = INVALID if case == "san" else lab.IP
        ca, pin, password = stack.enter_context(controller(binary, tmp, port, releases, host))
        public_ca = ca.read_text().strip()
        j.require(public_ca.startswith("-----BEGIN CERTIFICATE-----") and "PRIVATE KEY" not in public_ca,
                  "invalid default controller CA")
        report["public_ca_der_sha256"] = j.sha(ssl.PEM_cert_to_DER_cert(public_ca))
        j.require(verified_leaf(ca, port, lab.IP) == pin, "unexpected management address certificate")
        if case == "san":
            j.require(first_pin == pin, "unexpected change of controller identity")
            try:
                verified_leaf(ca, port, INVALID)
            except ssl.SSLCertVerificationError as err:
                j.require(err.verify_code == 62, "unexpected certificate verification error")
            else:
                raise AssertionError("the negative host was unexpectedly covered by the controller certificate")
        if case in ("mirror", "wget-mirror"):
            j.require(verified_leaf(ca, port, ALIAS) == pin, "expected alias covered by the same certificate")
        vm = stack.enter_context(machine(case, port, args.publish))
        report["initial"] = j.initial(vm, "wget" if case == "wget-mirror" else case)
        report["original_trust_store"] = store_hash(vm)
        origin = f"https://{j.HOST}:{port}"
        manager = f"https://{host}:{port}"
        page = stack.enter_context(j.chrome(tmp, pin, origin))
        panel = j.Panel(page, origin, manager, pin, args.sha256, evidence)
        wizard(panel, password)
        untrusted_by_os(vm, case, manager)
        if case == "san":
            report["invalid_san"] = rejected(panel, vm, manager + "/releases", public_ca, "san")
        elif case in ("mirror", "wget-mirror"):
            page.locator("[name=source]").select_option("mirror")
            for label, base in (("manual-same", manager), ("other-origin", f"https://{ALIAS}:{port}")):
                page.locator("[name=mirrorRoot]").fill(base + "/releases")
                j.expect(page.locator("[name=manifest]")).to_have_value(args.sha256)
                untrusted_by_os(vm, case, base)
                report[label] = rejected(panel, vm, base + "/releases", public_ca, label)
                temporary_files_clean(vm, public_ca)
        else:
            enrollment(panel, vm, case, public_ca, tmp, report, args.publish)
        report["final_trust_store"] = store_hash(vm)
        j.require(report["final_trust_store"] == report["original_trust_store"], "changed OS trust store")
        untrusted_by_os(vm, case, manager)
        temporary_files_clean(vm, public_ca)
        report["temporary_files_removed"] = True


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--packages", required=True, type=Path)
    parser.add_argument("--sha256", required=True)
    parser.add_argument("--binary", type=Path)
    parser.add_argument("--case", action="append", dest="cases", choices=CASES)
    parser.add_argument("--port", default=19474, type=int)
    parser.add_argument("--publish", default=33127, type=int)
    args = parser.parse_args()
    j.require(1024 <= args.port <= 65535 and 1024 <= args.publish <= 65535, "invalid loopback ports")
    j.guest_task("prepare")
    os.environ["TMPDIR"] = str(lab.TOOL / "tmp")
    failed = []
    with relay.verified_release(args) as (binary, releases):
        for case in args.cases or CASES:
            name = "private-ca-" + case
            evidence = lab.ROOT / "evidence" / name
            evidence.mkdir(mode=0o700, parents=True, exist_ok=True)
            report = dict(case=name, started=relay.now(), manifest=args.sha256,
                          guest_ca_preinstalled=False, allowed_ports=[args.port], passed=False)
            print("Testing " + name, flush=True)
            try:
                exercise(args, binary, releases, case, report, evidence)
                report["passed"] = True
                print(name + " passed", flush=True)
            except Exception as err:
                location = err.__traceback__
                while location.tb_next and location.tb_next.tb_frame.f_code.co_filename == __file__:
                    location = location.tb_next
                message = str(err) if isinstance(err, (AssertionError, TimeoutError)) else type(err).__name__
                print(f"{name} failed at line {location.tb_lineno}: {message[:160]}", flush=True)
                failed.append(case)
            finally:
                report["finished"] = relay.now()
                (evidence / "result.json").write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n")
    if failed:
        raise SystemExit("Failed CA scenarios: " + ", ".join(failed))


if __name__ == "__main__":
    main()
