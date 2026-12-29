#!/usr/bin/env python3
"""Exercise the one-time Linux update enrollment against isolated fixtures.

Only a temporary copy is executed. All service paths are below a temporary
root. Its private PATH contains no real Docker, privilege or service commands.
"""
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
SCRIPT = ROOT / "scripts/setup-updates.sh"
CID = "f" * 64
STUB = r"""#!/bin/sh
set -eu
name=${0##*/}
printf '%s %s\n' "$name" "$*" >> "$TRACE"
case "$name" in
    id) echo 0 ;;
    uname) echo Linux ;;
    stat)
        case "$2" in
            %u) echo 0 ;;
            %a) case "$4" in "$BAD_MODE") echo 775;; *) echo 700;; esac ;;
            %u:%a) echo "${MAIL_MODE:-65532:700}" ;;
            *) exit 40 ;;
        esac ;;
    chown) [ "$1" = 65532:65532 ] ;;
    hopaxis)
        case "$*" in
            'update-host --help') echo '-bridge' ;;
            version) echo "${TAG:-v2.2.0}" ;;
            'update-host --check-setup '*) [ "${DRIFT:-}" != yes ] ;;
            *) exit 41 ;;
        esac ;;
    systemctl)
        case "$*" in
            "is-active --quiet "*) [ "${STOPPED:-}" != yes ] ;;
            "show "*" --property=FragmentPath --value") echo "$ROOT/etc/systemd/system/$2" ;;
            daemon-reload|"restart hopaxis-"*|"enable --now hopaxis-update-"*) : ;;
            *) exit 42 ;;
        esac ;;
    docker)
        [ "$DOCKER_HOST" = "unix://$ROOT/var/run/docker.sock" ]
        [ -z "${DOCKER_CONTEXT:-}${DOCKER_TLS_VERIFY:-}${DOCKER_CONFIG:-}${COMPOSE_ENV_FILES:-}${COMPOSE_FILE:-}${COMPOSE_PROJECT_NAME:-}" ]
        case "$*" in
            'compose -p sample -f '*' ps -q '*)
                echo "$CID"
                if [ "${MANY:-}" = yes ]; then echo "$CID"; fi ;;
            'inspect --format '*) echo "${EXISTING:-$BASE}" ;;
            "exec $CID "*" --help") echo '-update-bridge' ;;
            'compose -p sample -f '*' up -d --no-deps --no-build --pull never '*) : ;;
            *) exit 43 ;;
        esac ;;
    *) exit 44 ;;
esac
"""


class TestUpdateSetup(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(prefix="update-test-")
        self.addCleanup(temp.cleanup)
        self.root = r = Path(temp.name).resolve()
        tools = r / "commands"
        self.units = r / "etc/systemd/system"
        self.base = r / "opt/hopaxis/compose.yaml"
        self.host = r / "usr/local/bin/hopaxis"
        self.trace = r / "trace"
        self.state = r / "var/lib/hopaxis-updates/sample"
        for folder in [tools, self.units, self.host.parent, self.base.parent,
                       r / "etc/hopaxis", r / "var/run"]:
            folder.mkdir(parents=True)
        self.base.write_text("services: {}")
        for role in ("controller", "node"):
            shutil.copyfile(ROOT / "deploy/systemd" / ("hopaxis-" + role + ".service"),
                            self.units / ("hopaxis-" + role + ".service"))
            p = self.units / ("hopaxis-" + role + ".service")
            p.write_text(p.read_text().replace("/usr/local/bin/hopaxis", str(self.host)))
        for name in "cat chmod cmp dirname grep ln mkdir mktemp rm".split():
            (tools / name).symlink_to(shutil.which(name))
        for name in "uname stat chown id systemctl docker".split():
            (tools / name).write_text(STUB)
            (tools / name).chmod(0o700)
        self.host.write_text(STUB)
        self.host.chmod(0o700)
        # Bind a local, unconnected file only to exercise the socket type check.
        sock = socket.socket(socket.AF_UNIX)
        self.addCleanup(sock.close)
        sock.bind(str(r / "var/run/docker.sock"))
        raw = SCRIPT.read_text()
        for path in ("/etc/systemd", "/etc/hopaxis", "/usr/local/bin/hopaxis",
                     "/var/lib/hopaxis-updates", "/var/run/docker.sock"):
            self.assertIn(path, raw)
            raw = raw.replace(path, str(r) + path)
        path = "PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
        self.assertEqual(raw.count(path), 1)
        raw = raw.replace(path, "PATH=" + str(tools))
        raw = raw.replace('[ "$check" != / ]', '[ "$check" != "$ROOT" ]')
        self.copy = r / "setup-updates.sh"
        self.copy.write_text(raw)
        self.env = dict(ROOT=str(r), TRACE=str(self.trace), BASE=str(self.base), CID=CID,
                        BAD_MODE="", DOCKER_CONFIG="wrong", COMPOSE_ENV_FILES="wrong.env", DOCKER_CONTEXT="foreign", DOCKER_TLS_VERIFY="1",
                        COMPOSE_FILE="wrong", COMPOSE_PROJECT_NAME="wrong")

    def invoke(self, *args, success=True, **env):
        self.trace.write_text("")
        p = subprocess.run(["/bin/sh", self.copy, *args], cwd=self.root,
                           text=True, capture_output=True, timeout=15,
                           env={**self.env, **env})
        log = self.trace.read_text()
        self.assertEqual(p.returncode == 0, success, p.stderr + "\n" + log)
        return log

    def docker(self, role, *extras, **kwargs):
        return self.invoke("docker", role, "--project", "sample", "--file", self.base,
                           *extras, **kwargs)

    def test_native_dry_run_and_idempotent_role(self):
        for role in ("controller", "node"):
            unit = "hopaxis-" + role + ".service"
            drop = self.units / (unit + ".d/90-hopaxis-updates.conf")
            self.assertNotIn("restart", self.invoke("native", role))
            self.assertFalse(drop.exists())
            for _ in range(2):
                log = self.invoke("native", role, "--apply")
                self.assertIn("systemctl restart " + unit, log)
                self.assertEqual(log.count("systemctl restart"), 1)
                self.assertEqual(drop.read_text(), "[Service]\nEnvironment=HOPAXIS_ALLOW_UPDATES=1\nKillMode=mixed\n")
            drop.write_text("operator change\n")
            log = self.invoke("native", role, "--apply", success=False)
            self.assertNotIn("restart", log)
            self.assertEqual(drop.read_text(), "operator change\n")

    def test_refuse_unsafe_or_stopped(self):
        for opts in [dict(STOPPED="yes"), dict(TAG="dev"), dict(TAG="v2.02.0"), dict(BAD_MODE=str(self.host))]:
            self.assertNotIn("restart", self.invoke("native", "controller", "--apply", success=False, **opts))
        conf = self.root / "etc/hopaxis/node.env"
        conf.write_text("HOPAXIS_ALLOW_UPDATES=0\n")
        self.assertNotIn("restart", self.invoke("native", "node", "--apply", success=False))
        self.invoke("docker", "node", "--file", "relative.yml", "--project", "sample", success=False)
        self.invoke("native", "node", "--project", "sample", success=False)
        self.invoke("docker", "node", "--file", self.base, "--project", "-other", success=False)
        self.invoke("docker", "web", success=False)

    def test_docker_dry_run_and_enrollment(self):
        for role in ("controller", "node"):
            base = self.state / role
            unit = self.units / ("hopaxis-update-sample-" + role + ".service")
            log = self.docker(role)
            self.assertNotIn(" up ", log)
            self.assertFalse(base.exists() or unit.exists())
            log = self.docker(role, "--apply")
            self.assertLess(log.index("update-host --check-setup"), log.index(" up -d "))
            self.assertIn(f" up -d --no-deps --no-build --pull never {role}\n", log)
            self.assertIn("systemctl enable --now " + unit.name, log)
            self.assertIn("--service " + role + " --file " + str(self.base), unit.read_text())
            overlay = base / "bridge.json"
            self.assertEqual(json.loads(overlay.read_text()), {"services": {role: {
                "environment": {"HOPAXIS_UPDATE_BRIDGE": "/run/hopaxis-update"},
                "volumes": [str(base / "mailbox") + ":/run/hopaxis-update"]}}})
            existing = f"{self.base},{overlay},{base}/private/image.override.json"
            self.assertNotIn(" up ", self.docker(role, "--apply", EXISTING=existing))

    def test_docker_refusal_before_recreate(self):
        for change in [dict(MANY="yes"), dict(EXISTING="another-project"),
                       dict(BAD_MODE=str(self.base)), dict(MAIL_MODE="0:777"), dict(DRIFT="yes")]:
            log = self.docker("node", "--apply", success=False, **change)
            self.assertNotIn(" up ", log)
            self.assertNotIn("enable --now", log)
        (self.state / "node/bridge.json").write_text("custom overlay\n")
        self.assertNotIn(" up ", self.docker("node", "--apply", success=False))


if __name__ == "__main__":
    unittest.main(verbosity=2)
