#!/usr/bin/env python3
"""PTY tests for private, relocated installer copies. No root, network, Docker or systemd."""
import hashlib
import json
import os
from pathlib import Path
import pty
import select
import shutil
import subprocess
import tempfile
import time
import unittest

REPO = Path(__file__).resolve().parents[1]
TOKEN = "SYNTHETICFAKETOKENFORTEST"
PROXY = "socks5h://proxy.example.org:1080"
PUBLIC = ["--controller", "https://[::1]:9810", "--id", "edge", "--fingerprint", "a"*64]
CHOOSE = ("末 8 位", "a"*8)
SECRET = ("隐藏输入）", TOKEN)
CONFIRM = ("容器已运行", "")
COMPOSE = ["docker", "--compose", *PUBLIC]
VERSION = "v2.2.0"

SYSTEMCTL = r'''
case "$*" in
 --version) echo 'systemd 253';;
 *LoadState*hopaxis-controller.service*|*hopaxis-controller.service*LoadState*) echo not-found;;
 *LoadState*) echo loaded;;
 *ActiveState*) cat "$ROOT/state";;
 *DropInPaths*) echo "";;
 *FragmentPath*) echo "$ROOT/etc/systemd/system/hopaxis-node.service";;
 *is-active*) grep -q '^active' "$ROOT/state";;
 *disable*|*daemon-reload*|*enable*) : ;;
 *start*)
   if [ -s "$ROOT/etc/hopaxis/enrollment-token" ]; then
     cp "$ROOT/etc/hopaxis/enrollment-token" "$ROOT/captured"
   fi
   echo active > "$ROOT/state";;
 *) exit 9;;
esac'''

# The simulated Docker CLI is also invoked via env -i. Fail closed for every
# unknown operation and validate project, path, options and call order.
DOCKER = r'''
[ "$DOCKER_HOST" = "unix://$ROOT/var/run/docker.sock" ]
[ -z "${DOCKER_CONTEXT:-}${DOCKER_TLS_VERIFY:-}${DOCKER_CERT_PATH:-}" ]
fault=$(cat "$ROOT/fault")
version=$(cat "$ROOT/version")
image=sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
cid=cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc
folder=$ROOT/etc/hopaxis/compose-node
file=$folder/compose.yaml
volume=hopaxis-node-data
bin=$ROOT/usr/local/bin/hopaxis
role=node
case "$*" in
    info*) echo amd64 ;;
    load*) : ;;
    'image inspect --format '*org.opencontainers*)
        if [ "$fault" = source ]; then echo wrong; exit 0; fi
        echo "linux 65532:65532 1 $bin https://github.com/Loong1996/HopAxis $version" ;;
    'image inspect --format '*.Config.Env*)
        echo HOPAXIS_DATA=/data
        if [ "$fault" = update ]; then echo HOPAXIS_ALLOW_UPDATES=1; fi ;;
    'image inspect '*) echo "$image" ;;
    'run --pull never --rm --network none '*" $image version")
        if [ "$fault" = version ]; then echo wrong; else echo "$version"; fi ;;
    'run --pull never -d '*)
        cp "$ROOT"/etc/hopaxis/docker-node.*/token "$ROOT/captured"
        echo "$cid" ;;
    "container ls --all --quiet --filter name=^/hopaxis-node$")
        if [ "$fault" = container ]; then echo old; fi ;;
    "container ls --all --quiet --filter label=com.docker.compose.project=hopaxis-node")
        if [ "$fault" = project ]; then echo old; fi ;;
    "container ls --all --quiet --no-trunc --filter volume=$volume")
        echo "$cid"
        if [ "$fault" = shared ]; then echo old; fi ;;
    "network ls --quiet --filter label=com.docker.compose.project=hopaxis-node")
        if [ "$fault" = network ]; then echo old; fi ;;
    "volume ls --quiet --filter label=com.docker.compose.project=hopaxis-node")
        if [ "$fault" = orphan ]; then echo old; fi ;;
    "volume ls --quiet --filter name=^$volume$")
        if [ "$fault" = old ]; then echo "$volume"; fi ;;
    "volume create --driver local --label io.hopaxis.install="*" $volume")
        [ ! -e "$ROOT/marker" ]
        echo "${6#*=}" >"$ROOT/marker"
        echo "$volume" ;;
    'volume inspect --format '*io.hopaxis.install*" $volume")
        marker=$(cat "$ROOT/marker")
        if [ "$fault" = race ]; then marker=foreign; fi
        echo "$volume local local default $marker" ;;
    'compose version')
        [ "$fault" != plugin ]
        [ "$PWD" != "$ROOT" ]
        [ "$COMPOSE_DISABLE_ENV_FILE" = 1 ]
        [ "$DOCKER_CONFIG" = "$HOME/docker" ] ;;
    "compose -p hopaxis-node -f $file "*)
        [ "$PWD" = "$folder" ]
        [ -z "${COMPOSE_FILE:-}${COMPOSE_ENV_FILES:-}${COMPOSE_PROJECT_NAME:-}${COMPOSE_PROFILES:-}" ]
        shift 5
        case "$*" in
            'config -q') [ "$fault" != config ] ;;
            'create --no-recreate --no-build --pull never node')
                [ ! -s "$folder/token" ] && [ -s "$ROOT/marker" ] || exit 9
                if [ "$fault" = edit ]; then echo ' ' >>"$file"; fi
                echo created > "$ROOT/status" ;;
            'ps --all -q node')
                echo "$cid"
                if [ "$fault" = many ]; then echo "$cid"; fi ;;
            'ps -q node')
                [ "$(cat "$ROOT/status")" = running ]
                if [ "$fault" = replaced ]; then echo unknown; else echo "$cid"; fi ;;
            *) exit 9 ;;
        esac ;;
    "container inspect $cid --format {{.State.Running}}") echo true ;;
    'container inspect --format '*.Config.Env*" $cid")
        echo HOPAXIS_DATA=/data
        if [ "$fault" = bridge ]; then echo HOPAXIS_UPDATE_BRIDGE=/other; fi ;;
    'container inspect --format '*com.docker.compose.project.config_files*" $cid")
        status=$(cat "$ROOT/status")
        if [ "$status" = created ]; then [ ! -s "$folder/token" ]; fi
        case "$fault" in
            role) role=controller ;;
            mount) volume=other ;;
            image) image=other ;;
            file) file="$file,extra.yaml" ;;
            restart) if [ "$status" = running ]; then status=restarting; fi ;;
        esac
        printf '%s\n' "$cid $status $image 65532:65532" "hopaxis-node node $folder $file" \
            "false true host unless-stopped" \
            "1 $bin 13 $role --data /data --id edge --controller https://[::1]:9810 --fingerprint aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --token-file /run/secrets/token --proxy-file /run/secrets/proxy" \
            "3 volume $volume true" "bind $folder/token false" "bind $folder/proxy false" ;;
    "container start $cid")
        [ "$(cat "$ROOT/status")" = created ]
        [ -s "$folder/token" ]
        cp "$folder/token" "$ROOT/captured"
        [ "$fault" != start ]
        echo running > "$ROOT/status" ;;
    'inspect --format '*com.docker.compose.project.config_files*" $cid") echo "$file" ;;
    "exec $cid $bin node --help") echo '-update-bridge' ;;
    *) exit 9 ;;
esac
'''

CURL = r'''
case "$*" in *"--max-redirs 0"*) ;; *) exit 9;; esac
for item in "$@"; do
    case "$item" in
        https://download.example.cn/hopaxis/"$HOPAXIS_VERSION"/*) src="$ROOT/release/${item##*/}" ;;
        http:*|https:*) exit 5 ;;
    esac
done
while [ "$1" != -o ]; do shift; done
cp "$src" "$2"
'''


def write(path, src):
    path.write_text("#!/bin/sh\nset -eu\n" + src + "\n")
    path.chmod(0o700)


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


class TestJoinNode(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        root = self.root = Path(temp.name).resolve()
        release = self.release = root / "release"
        self.tools = root / "tools"
        for name in ("tools", "release", "etc/systemd/system", "usr/local/bin", "tmp",
                     "var/lib", "var/run", "run/systemd/system", "proc/self"):
            (root / name).mkdir(parents=True)
        for name in "cut grep dirname awk cat chmod cp mktemp mkdir rm sha256sum sh stty tr mv env".split():
            (self.tools / name).symlink_to(shutil.which(name))
        (root / "var/run/docker.sock").touch()  # regular file in place of the socket type test
        for name, src in {
            "id": "echo 0",
            "uname": 'case "$1" in -s) echo Linux;; -m) echo x86_64;; esac',
            "stat": 'case "$2" in %u) echo 0;; %a) echo 700;; %u:%a) echo 0:700;; *) exit 9;; esac',
            "install": 'case "$*" in *" -o 65532 -g 65532 "*) m=$2; shift 6; set -- -m "$m" "$@";; esac\n'
                       'for arg in "$@"; do case "$arg" in "$ROOT"/*|-d|-m|0[0-7][0-7][0-7]) ;; *) exit 9;; esac; done\n'
                       'exec /usr/bin/install "$@"',
            "systemctl": SYSTEMCTL, "docker": DOCKER, "curl": CURL
        }.items():
            write(self.tools / name, 'ROOT=${0%/tools/*}\nprintf "%s %s\\n" "${0##*/}" "$*" >> "$ROOT/trace"\n' + src)
        for src in ("scripts/join-node.sh", "scripts/hopaxis-manage.sh", "install.sh",
                    "deploy/docker/load-image.sh", "scripts/setup-updates.sh"):
            self.relocate(src)
        write(release / "hopaxis-linux-amd64", '[ "$1" = version ]; echo "$HOPAXIS_VERSION"')
        (release / "hopaxis-node.service").write_text("[Service]\nType=exec\n")
        (release / "hopaxis-docker-linux-amd64.tar.gz").write_bytes(b"test-image")
        manifest = release / "SHA256SUMS"
        manifest.write_text("".join(sha(p) + "  " + p.name + "\n" for p in sorted(release.iterdir())))
        self.mirror = dict(HOPAXIS_MIRRORS="https://download.example.cn/hopaxis",
                           HOPAXIS_MIRROR_ONLY="1", HOPAXIS_SUMS_SHA256=sha(manifest))
        self.cfg = root / "etc/hopaxis"
        self.folder = self.cfg / "compose-node"
        self.state = root / "state"
        self.state.write_text("inactive\n")
        self.unit = root / "etc/systemd/system/hopaxis-node.service"
        self.offline = ["--offline", str(release)]

    def relocate(self, src):
        raw = (REPO / src).read_text()
        for path in ("PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"):
            raw = raw.replace(path, 'PATH="$ROOT/tools"')
        if not src.endswith("load-image.sh"):
            self.assertIn('PATH="$ROOT/tools"', raw)
        raw = raw.replace("work=$(mktemp -d)", 'work=$(mktemp -d "$ROOT/tmp/load.XXXXXXXX")')
        raw = raw.replace("[ -S /var/run/docker.sock ]", "[ -f /var/run/docker.sock ]")
        raw = raw.replace('[ "$check" != / ]', '[ "$check" != "$ROOT" ]')
        for prefix in ("/etc/hopaxis", "/etc/systemd/system", "/var/lib", "/usr/local/bin",
                       "/tmp/hopaxis", "/run/systemd", "/proc/", "/var/run/docker.sock"):
            raw = raw.replace(prefix, str(self.root) + prefix)
        (self.release / Path(src).name).write_text(raw)

    def invoke(self, args, answers=(), ok=True, script="join-node.sh", fault="", version=VERSION, **extra):
        trace = self.root / "trace"
        trace.write_text("")
        (self.root / "fault").write_text(fault)
        (self.root / "version").write_text(version)
        env = dict(ROOT=str(self.root), PATH=str(self.tools), TMPDIR=str(self.root / "tmp"),
                   HOPAXIS_VERSION=version, **extra)
        if script == "join-node.sh":
            env.update(DOCKER_HOST="tcp://foreign", DOCKER_CONTEXT="other",
                       DOCKER_CERT_PATH="wrong", DOCKER_TLS_VERIFY="1", DOCKER_CONFIG="untrusted",
                       COMPOSE_FILE="other.yaml", COMPOSE_PROJECT_NAME="other", COMPOSE_PROFILES="bad",
                       COMPOSE_ENV_FILES="wrong.env")
        master, slave = pty.openpty()
        p = subprocess.Popen(["/bin/sh", self.release / script, *args], cwd=self.root,
                             env=env, stdin=slave, stdout=slave, stderr=slave)
        os.close(slave)
        out = b""
        pending = list(answers)
        start = time.monotonic()
        try:
            while time.monotonic() - start < 10:
                if select.select([master], [], [], .05)[0]:
                    try:
                        part = os.read(master, 8192)
                    except OSError:
                        break
                    if not part:
                        break
                    out += part
                    if pending and pending[0][0].encode() in out:
                        value = pending.pop(0)[1]
                        os.write(master, b"\x04" if value is None else (value + "\n").encode())
                elif p.poll() is not None:
                    break
            rc = p.wait(timeout=1)
        finally:
            os.close(master)
            if p.poll() is None:
                p.kill()
                p.wait()
        self.out = out.decode(errors="replace")
        log = trace.read_text()
        self.assertNotIn(TOKEN, self.out + log)
        self.assertNotIn(PROXY, self.out + log)
        self.assertEqual(rc == 0, ok, (args, fault, self.out, log))
        self.assertFalse(pending, self.out)
        self.assertFalse(list((self.root / "tmp").iterdir()))
        self.assertNotIn(" up ", log)
        if not ok:
            for action in (" start hopaxis-", "run --pull never -d"):
                self.assertNotIn(action, log)
            if fault not in ("start", "replaced", "restart", "eof"):
                self.assertNotIn("docker container start", log)
        return log

    def test_validation_and_integrity(self):
        args = ["native", *PUBLIC, *self.offline]
        self.invoke(args, [("末 8 位", "no")], ok=False)
        for bad in ("http://foo", "https://x:y@manager", "https://127.0.0.1:0", "https://host\nx"):
            self.invoke([*args[:2], bad, *args[3:]], ok=False)
        self.invoke([*args, "--token", "forbidden"], ok=False)
        for mode in ("native", "repair", "retry", "upgrade"):
            self.invoke([mode, "--compose", *args[1:]], ok=False)
        for choice in ("--compose", "--drivers"):
            self.invoke([*COMPOSE, choice, *self.offline], ok=False)
        self.invoke([*COMPOSE, "--proxy", *self.offline],
                    [CHOOSE, ("请输入管理代理", "http://user:password@proxy.invalid:1080")], ok=False)
        self.assertNotIn("password", self.out)
        self.invoke(COMPOSE + self.offline, [CHOOSE, ("隐藏输入）", "invalid")], ok=False)
        self.assertFalse(self.folder.exists())
        self.invoke(COMPOSE, ok=False, **{**self.mirror, "HOPAXIS_MIRRORS": "https://github.com"})
        self.invoke(args, [CHOOSE], ok=False, HOPAXIS_SUMS_SHA256="5"*64)
        for bad in ("install.sh", "hopaxis-node.service", "hopaxis-linux-amd64",
                    "load-image.sh", "hopaxis-docker-linux-amd64.tar.gz"):
            path = self.release / bad
            original = path.read_bytes()
            path.write_bytes(original + b"bad")
            cmd = COMPOSE + self.offline if bad.startswith(("load-image", "hopaxis-docker")) else args
            log = self.invoke(cmd, [CHOOSE], ok=False)
            self.assertNotIn("docker load", log)
            path.write_bytes(original)
        self.assertFalse(self.unit.exists())

    def test_native_maintenance(self):
        args = ["native", *PUBLIC, "--proxy", *self.offline]
        log = self.invoke(args, [CHOOSE, ("请输入管理代理", PROXY), SECRET])
        self.assertIn("systemctl --system start hopaxis-node.service", log)
        self.assertEqual((self.root / "captured").read_text().strip(), TOKEN)
        self.assertEqual((self.cfg / "enrollment-token").read_bytes(), b"")
        proxy = self.cfg / "node-proxy"
        self.assertEqual(proxy.read_text().strip(), PROXY)
        self.assertEqual(proxy.stat().st_mode & 0o777, 0o600)
        config = (self.cfg / "node.env").read_text()
        self.assertIn("HOPAXIS_FINGERPRINT=" + "a"*64, config)
        self.assertNotIn(TOKEN, config)
        self.invoke(args, ok=False)
        self.invoke(COMPOSE + self.offline, ok=False)

        def manage(action, *answers, ok=True):
            self.invoke(["node", action], answers, ok=ok, script="hopaxis-manage.sh")

        manage("uninstall", ok=False)
        self.state.write_text("inactive\n")
        retry = "retry hopaxis-node.service"
        manage("menu", ("本机维护", "2"), ("管理代理", ""), (retry, retry), SECRET)
        self.assertEqual((self.cfg / "enrollment-token").read_bytes(), b"")
        data = self.root / "var/lib/hopaxis/node/node.db"
        data.parent.mkdir(parents=True)
        data.write_text("SYNTHETIC")
        for action in ("repair", "upgrade"):
            self.state.write_text("inactive\n")
            answers = [("离线发布目录", ""), ("Realm", "")]
            if action == "repair":
                self.unit.unlink()
                answers.append(("管理代理", ""))
            confirm = action + " hopaxis-node.service"
            manage(action, *answers, (confirm, confirm))
            self.assertTrue(self.unit.exists())
            self.assertEqual(data.read_text(), "SYNTHETIC")
        self.state.write_text("inactive\n")
        original = self.unit.read_bytes()
        self.unit.write_bytes(b"edited")
        manage("uninstall", ok=False)
        self.unit.write_bytes(original)
        manage("uninstall", ("请输入 uninstall", "cancel"), ok=False)
        self.assertTrue(self.unit.exists())
        manage("uninstall", ("请输入 uninstall", "uninstall hopaxis-node.service"), ("remove hopaxis", ""))
        self.assertFalse(self.unit.exists())
        self.assertTrue((self.cfg / "node.env").exists())
        self.assertEqual(data.read_text(), "SYNTHETIC")

    def test_standalone_container(self):
        log = self.invoke(["docker", *PUBLIC], [CHOOSE, SECRET, CONFIRM], version="dev", **self.mirror)
        self.assertIn("docker load -i", log)
        self.assertIn("docker run --pull never -d", log)
        self.assertIn("type=volume,dst=/data", log)
        self.assertNotIn("docker compose", log)
        self.assertNotIn("github.com", log)
        token, = self.cfg.glob("docker-node.*/token")
        self.assertEqual(token.read_bytes(), b"")
        self.invoke(COMPOSE + self.offline, ok=False)

    def test_fresh_only(self):
        for fault in ("plugin", "container", "project", "network", "orphan", "old"):
            with self.subTest(fault=fault):
                log = self.invoke(COMPOSE + self.offline, ok=False, fault=fault)
                self.assertNotIn("docker load", log)
        self.folder.mkdir(parents=True)
        env = self.folder / ".env"
        env.write_text("keep")
        self.invoke(COMPOSE + self.offline, ok=False)
        self.assertEqual(env.read_text(), "keep")
        shutil.rmtree(self.folder)
        self.folder.symlink_to(self.release)
        self.invoke(COMPOSE + self.offline, ok=False)
        self.assertFalse((self.release / "compose.yaml").exists())

    def test_compose_fail_closed(self):
        for fault in ("version", "source", "update", "config", "race", "many", "file", "role",
                      "edit", "image", "mount", "shared", "bridge", "start", "restart", "replaced", "eof"):
            with self.subTest(fault=fault):
                answers = [CHOOSE]
                if fault not in ("version", "source", "update"):
                    answers.append(SECRET)
                if fault == "eof":
                    answers.append(("容器已运行", None))
                self.invoke(COMPOSE + self.offline, answers, ok=False, fault=fault)
                self.assertNotIn("setup-updates.sh", self.out)
                if self.folder.exists():
                    self.assertEqual((self.folder / "token").read_bytes(), b"")
                    shutil.rmtree(self.folder)
                (self.root / "marker").unlink(missing_ok=True)

    def test_compose_offline(self):
        log = self.invoke(COMPOSE + self.offline, [CHOOSE, SECRET, CONFIRM], version="dev")
        self.assertNotIn("curl ", log)
        self.assertIn("开发版仅用于测试", self.out)
        self.assertNotIn("--apply", self.out)

    def test_compose_and_update_preflight(self):
        log = self.invoke([*COMPOSE, "--proxy"], [CHOOSE, ("请输入管理代理", PROXY), SECRET, CONFIRM], **self.mirror)
        for action in ("docker run --pull never -d", "github.com", "systemctl ", "update-host", "--apply"):
            self.assertNotIn(action, log)
        self.assertIn("docker load -i", log)
        self.assertIn("create --no-recreate --no-build --pull never node", log)
        self.assertIn("docker container start " + "c"*64, log)
        self.assertIn("-m 0600 -o 65532 -g 65532", log)
        self.assertIn("-m 0400 -o 65532 -g 65532", log)
        self.assertEqual((self.root / "captured").read_text().strip(), TOKEN)
        self.assertEqual((self.folder / "token").read_bytes(), b"")
        self.assertEqual((self.folder / "proxy").read_text().strip(), PROXY)
        file = self.folder / "compose.yaml"
        for path, mode in ((self.folder, 0o700), (file, 0o600), (self.folder / "token", 0o600),
                           (self.folder / "proxy", 0o400)):
            self.assertEqual(path.stat().st_mode & 0o777, mode)
        for text in (TOKEN, PROXY, "docker.sock", "HOPAXIS_UPDATE", "ALLOW_UPDATES", "privileged"):
            self.assertNotIn(text, file.read_text())
        config = json.loads(file.read_text())
        self.assertEqual(list(config["services"]), ["node"])
        service = config["services"]["node"]
        self.assertEqual(service["image"], "ghcr.io/loong1996/hopaxis:2.2.0")
        self.assertEqual(service["pull_policy"], "never")
        self.assertEqual(service["network_mode"], "host")
        self.assertEqual(service["restart"], "unless-stopped")
        self.assertEqual(service["cap_drop"], ["ALL"])
        self.assertEqual(service["security_opt"], ["no-new-privileges:true"])
        self.assertTrue(service["read_only"])
        self.assertEqual(service["command"], ["node", "--data", "/data", "--id", "edge", "--controller",
                                             PUBLIC[1], "--fingerprint", PUBLIC[-1], "--token-file",
                                             "/run/secrets/token", "--proxy-file", "/run/secrets/proxy"])
        self.assertEqual(config["volumes"], {"data": dict(name="hopaxis-node-data", external=True)})
        self.assertEqual(service["volumes"], [
            dict(type="volume", source="data", target="/data"),
            *(dict(type="bind", source=str(self.folder / name), target="/run/secrets/" + name,
                   read_only=True, bind=dict(create_host_path=False)) for name in ("token", "proxy"))
        ])
        preflight = ["docker", "node", "--project", "hopaxis-node", "--file", str(file)]
        self.assertIn("sh ./setup-updates.sh " + " ".join(preflight), self.out)
        self.assertIn("--apply", self.out)
        self.invoke(COMPOSE + self.offline, ok=False)
        # Only the relocated, non-applying setup script with synthetic host and CLI.
        write(self.root / "usr/local/bin/hopaxis", """
case "$*" in
    'update-host --help') echo '-bridge' ;;
    version) echo "$HOPAXIS_VERSION" ;;
    *) exit 9 ;;
esac""")
        log = self.invoke(preflight, script="setup-updates.sh")
        self.assertIn("docker exec " + "c"*64, log)
        self.assertNotIn("systemctl ", log)


if __name__ == "__main__":
    unittest.main(verbosity=2)
