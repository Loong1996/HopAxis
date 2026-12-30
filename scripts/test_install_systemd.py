#!/usr/bin/env python3
"""Check service ownership and repair in a single-use Debian ARM64 guest.

The default run uses locally labeled builds and verifies current grants.
--historical starts with the original tagged v2.1.0 binary, unit and installer.
"""
import argparse
from contextlib import ExitStack
import hashlib
import http.client
import json
import os
from pathlib import Path
import secrets
import select
import socket
import ssl
import subprocess
import sys
import tarfile
import tempfile
import time

REPO = Path(__file__).resolve().parents[1]
QA = REPO / "bin/bootstrap-scripts/service-audit"
sys.path.insert(0, str(REPO / "scripts/lab_linux"))
import lab
import journey


def digest(p):
    return hashlib.sha256(p.read_bytes()).hexdigest()


def build(work, historical):
    env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOVCS="*:off", GOWORK="off", TMPDIR=str(work))
    if historical:
        # Exact local release tree. Neither the user's checkout nor its index
        # is changed, and Go cannot download dependencies in this test.
        old = work / "historical"
        old.mkdir()
        commit = "1945f88cfd5e0b4844516525ec3730f499b766bd"
        actual = subprocess.check_output(["git", "rev-parse", "v2.1.0^{commit}"], cwd=REPO, text=True).strip()
        if actual != commit:
            raise RuntimeError("the local v2.1.0 tag differs from the reviewed revision")
        with tempfile.TemporaryFile(dir=work) as archive:
            subprocess.run(["git", "archive", commit, "go.mod", "go.sum", "cmd", "internal", "install.sh",
                            "deploy/systemd"], cwd=REPO, stdout=archive, check=True)
            archive.seek(0)
            subprocess.run(["tar", "-xf", "-"], stdin=archive, cwd=old, check=True)
    for version in ("v2.1.0", "v2.2.0", "v2.2.1", "controller"):
        target = dict(env, GOOS="linux", GOARCH="arm64", CGO_ENABLED="0") if version != "controller" else env
        tag = "v2.2.0" if version == "controller" else version
        subprocess.run(["go", "build", "-p", "2", "-mod=readonly", "-buildvcs=false",
                        "-ldflags=-s -w -X main.version=" + tag, "-o", work / version, "./cmd/hopaxis"],
                       cwd=old if historical and version == "v2.1.0" else REPO,
                       check=True, env=target, timeout=180)


def fixture(vm, work, historical):
    pins = {}
    with tempfile.TemporaryFile(dir=work) as stream:
        with tarfile.open(mode="w", fileobj=stream) as tar:
            for version in ("v2.1.0", "v2.2.0", "v2.2.1"):
                files = {"hopaxis-linux-arm64": work / version, "install.sh": REPO / "install.sh",
                         "join-node.sh": REPO / "scripts/join-node.sh",
                         "hopaxis-node.service": REPO / "deploy/systemd/hopaxis-node.service",
                         "hopaxis-controller.service": REPO / "deploy/systemd/hopaxis-controller.service"}
                if not historical or version != "v2.1.0":
                    files["setup-bbr.sh"] = REPO / "scripts/setup-bbr.sh"
                if version == "v2.2.0":
                    files["setup-updates.sh"] = REPO / "scripts/setup-updates.sh"
                if version == "v2.2.1":
                    files = {"hopaxis-linux-arm64": work / version}
                if historical and version == "v2.1.0":
                    del files["join-node.sh"]
                    files["install.sh"] = work / "historical/install.sh"
                    for name in ("hopaxis-node.service", "hopaxis-controller.service"):
                        files[name] = work / "historical/deploy/systemd" / name
                manifest = work / (version + ".sums")
                manifest.write_text("".join(f"{digest(file)}  {name}\n" for name, file in files.items()))
                pins[version] = digest(manifest)
                for name, file in {**files, "SHA256SUMS": manifest}.items():
                    item = tar.gettarinfo(str(file), arcname=version + "/" + name)
                    item.mtime = 1
                    with file.open("rb") as source:
                        tar.addfile(item, source)
        stream.seek(0)
        lab.remote(vm, "set -eu; mkdir -m 0700 /run/service-audit; cd /run/service-audit; tar -xf -", stdin=stream, timeout=35)
    return pins


def invoke_guest(vm, command, inputs):
    transcript = []
    with subprocess.Popen([lab.SSH, "-F", vm / "ssh_config", "vm", command],
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                          bufsize=0) as proc:
        try:
            end = time.monotonic() + 60
            while time.monotonic() < end:
                if not select.select([proc.stdout], [], [], .2)[0]:
                    continue
                raw = proc.stdout.readline()
                if not raw:
                    break
                line = raw.decode().strip()
                transcript.append(line)
                if line in inputs:
                    proc.stdin.write((inputs.pop(line)() + "\n").encode())
            else:
                raise RuntimeError("timed out waiting for the guest installer")
            if proc.wait(timeout=5) != 0 or inputs:
                raise RuntimeError("guest installer failed: " + "\n".join(transcript[-12:]))
            return transcript
        finally:
            if proc.poll() is None:
                proc.kill()


def check_ownership(vm, pins):
    lab.remote(vm, """set -eu
cd /run/service-audit/v2.2.0
export HOPAXIS_VERSION=v2.2.0 HOPAXIS_SUMS_SHA256=""" + pins["v2.2.0"] + """
unit=hopaxis-node.service
vendor=/usr/lib/systemd/system/$unit
test ! -e "$vendor"
test ! -e /etc/hopaxis
test ! -e /usr/local/bin/hopaxis
test ! -e /etc/systemd/system/$unit
printf '[Unit]\\nDescription=QA vendor service\\n[Service]\\nType=oneshot\\n#ExecStart=/usr/local/bin/hopaxis node --data /tmp/misleading\\nExecStart=/bin/true\\nRemainAfterExit=yes\\n' >"$vendor"
systemctl daemon-reload
systemctl start "$unit"
before=$(systemctl show "$unit" -p FragmentPath --value)
original=$(sha256sum "$vendor")
case "$before" in /lib/systemd/system/*|/usr/lib/systemd/system/*) ;; *) exit 91;; esac
reject(){
    if sh ./install.sh both --upgrade --offline . > /run/service-audit/rejection 2>&1; then exit 11; fi
    test ! -e /usr/local/bin/hopaxis
    test ! -e /etc/hopaxis
    test ! -e /etc/systemd/system/$unit
    test ! -e /etc/systemd/system/hopaxis-controller.service
}
reject
systemctl is-active --quiet "$unit"
test "$before" = "$(systemctl show "$unit" -p FragmentPath --value)"
test "$original" = "$(sha256sum "$vendor")"
echo "PASS active vendor service $before and all install targets preserved"
install -m0755 hopaxis-linux-arm64 /usr/local/bin/hopaxis
if sh setup-updates.sh native node --apply >/run/service-audit/rejection 2>&1; then exit 12; fi
test ! -e /etc/systemd/system/$unit.d
systemctl is-active --quiet "$unit"
test "$before" = "$(systemctl show "$unit" -p FragmentPath --value)"
test "$original" = "$(sha256sum "$vendor")"
rm /usr/local/bin/hopaxis
echo 'PASS update enrollment rejected a misleading commented ExecStart in a vendor unit'
systemctl stop "$unit"
reject
test "$before" = "$(systemctl show "$unit" -p FragmentPath --value)"
test "$original" = "$(sha256sum "$vendor")"
echo "PASS stopped vendor service retained"
mv "$vendor" "$vendor.saved-by-qa"
ln -s /dev/null /run/systemd/system/$unit
systemctl daemon-reload
reject
test "$(systemctl show "$unit" -p LoadState --value)" = masked
echo 'PASS runtime mask preserved'
rm /run/systemd/system/$unit
systemctl daemon-reload
""", timeout=40)


def check_updates(vm, pins):
    lab.remote(vm, r"""set -eu
cd /run/service-audit/v2.2.0
export HOPAXIS_VERSION=v2.2.0 HOPAXIS_SUMS_SHA256=""" + pins["v2.2.0"] + r"""
sh install.sh controller --offline .
systemctl start hopaxis-controller.service
install -d -m0755 /opt/qa-updates/v2.2.1
install -m0444 ../v2.2.1/SHA256SUMS ../v2.2.1/hopaxis-linux-arm64 /opt/qa-updates/v2.2.1
printf '%s  %s\n' """ + pins["v2.2.1"] + r""" /opt/qa-updates/v2.2.1/SHA256SUMS | sha256sum -c -
service=hopaxis-node.service
drop=/etc/systemd/system/$service.d
mkdir -p "$drop"
pid=$(systemctl show "$service" -p MainPID --value)
echo 'Node service mount namespace'
nsenter -t "$pid" -m -- stat -c '%n %F %a %u:%g' /var /var/lib /var/lib/hopaxis /var/lib/hopaxis/node \
    /var/lib/private /var/lib/private/hopaxis /var/lib/private/hopaxis/node
nsenter -t "$pid" -m -- readlink /var/lib/hopaxis/node
grep -E '^Uid:|^Gid:' "/proc/$pid/status"
printf '%s\n' '[Service]' 'ExecStart=' 'ExecStart=/bin/sleep 30' >"$drop/60-foreign.conf"
systemctl daemon-reload
if sh setup-updates.sh native node --apply >/run/service-audit/rejection 2>&1; then exit 13; fi
test "$pid" = "$(systemctl show "$service" -p MainPID --value)"
test ! -e "$drop/90-hopaxis-updates.conf"
rm "$drop/60-foreign.conf"
printf '%s\n' '[Service]' 'Environment=HOPAXIS_PACKAGE_DIR=/opt/qa-updates' >"$drop/40-qa-offline.conf"
systemctl daemon-reload
echo 'PASS update enrollment rejected a loaded command override without restarting'
for role in controller node; do
    unit=hopaxis-$role.service
    policy=/etc/systemd/system/$unit.d/90-hopaxis-updates.conf
    before=$(systemctl show "$unit" -p MainPID --value)
    sh setup-updates.sh native "$role"
    test ! -e "$policy"
    test "$before" = "$(systemctl show "$unit" -p MainPID --value)"
    if ! sh setup-updates.sh native "$role" --apply; then
        journalctl -u "$unit" -n 8 --no-pager -o cat | grep -E '目录|升级|权限|程序|监管进程|failed|Failed' || :
        exit 15
    fi
    sleep 1
    after=$(systemctl show "$unit" -p MainPID --value)
    if [ "$after" = 0 ] || [ ! -e "/proc/$after/exe" ]; then
        systemctl show "$unit" -p ActiveState -p SubState -p ExecMainStatus -p Result
        readlink -f "/var/lib/hopaxis/$role"
        journalctl -u "$unit" -n 8 --no-pager -o cat | grep -E '目录|升级|权限|程序|监管进程|failed|Failed' || :
        exit 14
    fi
    test "$before" != "$after"
    test "/proc/$after/exe" -ef /usr/local/bin/hopaxis
    tr '\000' '\n' <"/proc/$after/environ" | grep -qx HOPAXIS_ALLOW_UPDATES=1
    sh setup-updates.sh native "$role"
    test "$after" = "$(systemctl show "$unit" -p MainPID --value)"
    echo "PASS $role preflight, explicit native update authorization, PID $before -> $after"
done
""", timeout=50)


def process_proof(vm, version, executable_digest):
    # The root-owned launcher stays the systemd MainPID while the local
    # supervisor changes its child. Verify the running child, not just files.
    path = "/usr/local/bin/hopaxis" if version == "v2.2.0" else "/var/lib/hopaxis/node/hopaxis-" + version
    result = lab.remote(vm, r"""set -eu
parent=$(systemctl show hopaxis-node.service -p MainPID --value)
test "/proc/$parent/exe" -ef /usr/local/bin/hopaxis
program=""" + path + r"""
found=
for proc in /proc/[0-9]*; do
    if [ "$proc/exe" -ef "$program" ] && [ "$(awk '/^PPid:/{print $2}' "$proc/status")" = "$parent" ]; then
        test -z "$found"
        found=${proc##*/}
    fi
done
test -n "$found"
sum=$(sha256sum "/proc/$found/exe")
echo "$parent $found ${sum%% *}"
""", capture_output=True, text=True, timeout=12)
    parent, child, digest = result.stdout.split()
    assert digest == executable_digest and parent.isdigit() and child.isdigit()
    return parent, child


def run(historical):
    QA.mkdir(exist_ok=True, parents=True)
    with ExitStack() as stack:
        work = Path(stack.enter_context(tempfile.TemporaryDirectory(dir=QA)))
        build(work, historical)
        pin = journey.certificates(work)
        public = work / "public"
        public.mkdir()
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        password = stack.enter_context(journey.controller(work / "controller", work, port, public, pin))
        tls = ssl.create_default_context(cafile=str(work / "ca.crt"))
        headers = {"Content-Type": "application/json"}

        def api(endpoint, body=None):
            client = http.client.HTTPSConnection("127.0.0.1", port, context=tls, timeout=5)
            try:
                client.request("GET" if body is None else "POST", "/api/v2/" + endpoint,
                               headers=headers, body=json.dumps(body) if body is not None else None)
                resp = client.getresponse()
                assert resp.status == 200, (endpoint, resp.status)
                if endpoint == "login":
                    headers["Cookie"] = resp.getheader("Set-Cookie").split(";", 1)[0]
                return json.loads(resp.read())
            finally:
                client.close()

        api("login", {"password": password})
        plan = api("plans", {"revision": 0, "catalog": {"nodes": [{"id": "qa", "address": "127.0.0.1"}]}})
        api("plans/" + plan["id"] + "/apply", {})
        name = "kernel-protect-" + secrets.token_hex(5)
        vm = lab.VMS / name
        assert not vm.exists()
        cli = [sys.executable, "-B", str(lab.SOURCE / "lab.py")]
        try:
            subprocess.run([*cli, "create", name, "--memory", "2048", "--allow", str(port)], stdout=subprocess.DEVNULL,
                           timeout=210, check=True)
            lab.check(vm, pristine=True)
            pins = fixture(vm, work, historical)
            check_ownership(vm, pins)
            manager = "https://" + lab.IP + ":" + str(port)

            def env(ver):
                return f"cd /run/service-audit/{ver} && HOPAXIS_VERSION={ver} HOPAXIS_SUMS_SHA256={pins[ver]} "

            if historical:
                lab.remote(vm, env("v2.1.0") + "sh ./install.sh node --offline .", timeout=20)
                credential = api("nodes/qa/enroll", {})["token"]
                # The original official service reads this file once via
                # LoadCredential. Never put the old secret in argv or logs.
                lab.remote(vm, f"""set -eu
umask 077
printf '%s\n' HOPAXIS_NODE_ID=qa HOPAXIS_CONTROLLER={manager} HOPAXIS_FINGERPRINT={pin} > /etc/hopaxis/node.env
trap ': > /etc/hopaxis/enrollment-token' EXIT
cat > /etc/hopaxis/enrollment-token
systemctl enable --now hopaxis-node.service
""", input=(credential + "\n").encode(), timeout=22)
                del credential
                journey.wait(lambda: api("onboarding/qa")["online"],"legacy Node did not authenticate")
                print("PASS tagged v2.1.0 Node authenticated on current controller", flush=True)
            else:
                start = env("v2.1.0") + ("sh ./join-node.sh native --offline . --automated --kernel-actions install "
                                          f"--allow-management-relays --id qa --controller {manager} --fingerprint {pin}")
                result = invoke_guest(vm, start, {"HOPAXIS_INPUT fingerprint": lambda: pin,
                                                "HOPAXIS_INPUT token": lambda: api("nodes/qa/enroll", {})["token"]})
                assert "HOPAXIS_STAGE online" in result
            original = api("onboarding/qa")
            assert original["online"] and original["version"] == "v2.1.0" and original["node_key"]
            print("PASS managed service installed and authenticated", flush=True)

            def verify(ver):
                state = api("onboarding/qa")
                assert state["online"] and state["version"] == ver and state["node_key"] == original["node_key"]
                assert ("management-relay-front-v1" in state["drivers"]) == (not historical)
                lab.remote(vm, """set -eu
systemctl is-enabled --quiet hopaxis-node.service
systemctl is-active --quiet hopaxis-node.service
test ! -s /etc/hopaxis/enrollment-token
cd /etc/hopaxis
sha256sum -c --quiet /run/service-audit/original-config
""", timeout=10)
                if historical:
                    lab.remote(vm, "test ! -e /etc/hopaxis/.node-install && ! grep -q KERNEL /etc/hopaxis/node.env", timeout=8)
                else:
                    lab.remote(vm, """set -eu
grep -qx HOPAXIS_KERNEL_ACTIONS=install /etc/hopaxis/node.env
grep -qx HOPAXIS_KERNEL_MANIFEST=""" + pins["v2.1.0"] + """ /etc/hopaxis/node.env
grep -qx HOPAXIS_ALLOW_MANAGEMENT_RELAYS=1 /etc/hopaxis/node.env
""", timeout=10)

            saved = "node.env" if historical else "node.env node-proxy .node-install/request .node-install/manifest"
            lab.remote(vm, f"cd /etc/hopaxis && sha256sum {saved} > /run/service-audit/original-config", timeout=8)
            steps = [("repair", "v2.1.0"), ("upgrade", "v2.2.0")]
            if historical:
                steps = [("upgrade", "v2.2.0"), ("repair", "v2.2.0")]
            for action, version in steps:
                lab.remote(vm, "systemctl stop hopaxis-node.service", timeout=20)
                if action == "repair":
                    lab.remote(vm, """set -eu
mv /etc/systemd/system/hopaxis-node.service /run/service-audit/owned-unit
systemctl daemon-reload
""", timeout=15)
                text = f"{action} hopaxis-node.service"
                # Only this non-secret maintenance confirmation uses an SSH PTY.
                proc = subprocess.run([lab.SSH, "-F", vm / "ssh_config", "-tt", "vm",
                                       env(version) + f"sh ./join-node.sh {action} --offline ."],
                                      input=(text + "\n").encode(), capture_output=True, timeout=50)
                if proc.returncode:
                    raise RuntimeError(proc.stdout.decode()[-750:])
                verify(version)
                print("PASS", action, version, "unchanged identity, approval and service enabled", flush=True)
            last_seen = api("onboarding/qa")["last_seen"]
            check_updates(vm, pins)

            def fresh():
                current = api("onboarding/qa")
                return current["online"] and current["last_seen"] > last_seen and "updates-v1" in current["drivers"]

            journey.wait(fresh, "missing new authenticated heartbeat with updates", 50)
            verify("v2.2.0")
            print("PASS fresh authenticated heartbeat with native updates retained the original identity", flush=True)
            supervisor, child = process_proof(vm, "v2.2.0", digest(work / "v2.2.0"))
            for action, version in (("upgrade", "v2.2.1"), ("rollback", "v2.2.0")):
                seen = {item["id"] for item in api("maintenance")}
                payload = {"action": action, "nodes": ["qa"]}
                if action == "upgrade":
                    payload["version"] = version
                api("maintenance", payload)

                def receipt():
                    return next((item for item in api("maintenance")
                                 if item["id"] not in seen and item["status"] != "pending"), None)

                job = journey.wait(receipt, "missing native maintenance receipt", 90)
                assert job["status"] == "succeeded", (job["status"], job["result"])
                verify(version)
                parent, current = process_proof(vm, version, digest(work / version))
                assert parent == supervisor and current != child
                print(f"PASS managed {action} to {version}, supervisor {parent}, child {child} -> {current}, "
                      "verified running SHA-256 and original Node identity", flush=True)
                child = current
        finally:
            if (vm / "instance.json").is_file():
                subprocess.run([*cli, "destroy", name, "--force"], timeout=50, check=True)
            assert not vm.exists()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--historical", action="store_true", help="start with local tagged v2.1.0")
    run(parser.parse_args().historical)
