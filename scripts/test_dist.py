"""Exercise one signed, multi-architecture release through all three clients.

Only synthetic executables and a loopback HTTPS server are used. See
docs/mirror-checks.md for the boundaries of these checks.
"""
import gzip
import http.client
import json
import os
from pathlib import Path
import shutil
import socket
import ssl
import subprocess
import sys
import tempfile
import time
import unittest

import test_china_install as sandbox

ROOT = sandbox.ROOT
VERSION = sandbox.VERSION
MACHINES = {"amd64": "x86_64", "arm64": "aarch64", "armv7": "armv7l"}
DRIVERS = ("realm", "gost", "LICENSE.realm", "LICENSE.gost")
SUMS = "SHA256SUMS"
GO_ENV = {k: v for k, v in os.environ.items() if not k.startswith("HOPAXIS_")}
GO_ENV.update(GOPROXY="off", GONOPROXY="none", GOVCS="*:off", GOWORK="off", GOFLAGS="")


def program(arch):
    return f'#!/bin/sh\n# {arch}\n[ "$1" = version ] && echo {VERSION}\n'.encode()


def run(*args, cwd=ROOT, env=GO_ENV, ok=True):
    result = subprocess.run(args, env=env, cwd=cwd, text=True, capture_output=True, timeout=180)
    if (result.returncode == 0) != ok:
        raise AssertionError(f"{args} returned {result.returncode}\n{result.stdout}{result.stderr}")
    return result.stdout.strip()


def package(work):
    # Run the release script in a disposable project with no real binaries,
    # upstream archives, Docker socket, or access to the checkout's dist/.
    source = work / "project"
    for name in ("install.sh", "compose.yaml", "README.md", "README.zh-CN.md", "deploy/docker/load-image.sh",
                 "internal/geodata/README.md", "internal/geodata/labels.json", "scripts/build_map_labels.py",
                 "scripts/build_market_offline.sh", "scripts/package_forwardxwg.py", "scripts/build_geodata.py", "scripts/build_province_map.py",
                 "go.mod", "go.sum", "scripts/build-forwardxwg.sh", "integrations/forwardxwg/adapter.go.in",
                 "scripts/package_live2d.py", "scripts/live2d_bridge.js", "scripts/package.sh", "scripts/fetch-drivers.sh", "scripts/hopaxis-manage.sh", "scripts/hopaxis-manage-linux.py",
                 "scripts/join-node.sh", "scripts/setup-bbr.sh", "scripts/setup-updates.sh", "scripts/install-panel-docker.sh",
                 "deploy/systemd/hopaxis-node.service", "deploy/systemd/hopaxis-controller.service",
                 "docs/api.md", f"docs/releases/{VERSION}.md"):
        (source / name).parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(ROOT / name, source / name)
    # Build the real embedded market against the already verified, local Go cache.
    for pkg in ("plugins", "market", "spec", "identity"):
        shutil.copytree(ROOT / "internal" / pkg, source / "internal" / pkg)
    for folder in ("licenses", "sdk", "plugins", "bin", "modules", "themes"):
        (source / folder).mkdir()
    for arch in MACHINES:
        (source / "bin" / f"hopaxis-linux-{arch}").write_bytes(program(arch))
        (source / "bin" / f"hopaxis-claim-linux-{arch}").write_bytes(program(arch))
        (source / "bin" / f"hopaxis-archive-linux-{arch}").write_bytes(program("archive-" + arch))
        drivers = source / f"fetch-{arch}"
        drivers.mkdir()
        for name in DRIVERS:
            (drivers / name).write_text(f"{arch}/{name}")
    # The disposable installers below are shell fixtures, not Linux ELFs.
    # Exercise IPK distribution with a placeholder and run openwrt_test.py
    # separately for actual opkg layout and architecture enforcement.
    (source / "scripts/openwrt.py").write_text("""from pathlib import Path
import sys
out = Path(sys.argv[sys.argv.index('--out')+1])
out.mkdir(parents=True)
(out / 'hopaxis-node_2.4.1-1_x86_64.ipk').write_bytes(b'fixture')
""")
    commands = work / "tools"
    commands.mkdir()
    (commands / "python3").symlink_to(sys.executable)
    (commands / "curl").write_text("#!/bin/sh\nexit 98\n")
    (commands / "docker").write_text("""#!/bin/sh
set -eu
[ "$1 $2" = 'buildx build' ]
while [ "$#" -gt 1 ]; do
    case "$1" in
        --platform) platform=$2 ;;
        --tag) tag=$2 ;;
        --output) dest=${2#type=docker,dest=} ;;
    esac
    shift
done
printf '%s %s' "$platform" "$tag" > "$dest"
""")
    for cmd in ("docker", "curl"):
        (commands / cmd).chmod(0o700)
    go_bin = Path(shutil.which("go")).parent
    run("/bin/sh", "scripts/package.sh", VERSION, cwd=source,
        env=dict(GO_ENV, PATH=f"{commands}:{go_bin}:/usr/bin:/bin", HOPAXIS_VERIFIED_DRIVERS=str(source),
                 GOMODCACHE=run("go", "env", "GOMODCACHE"), GOCACHE=run("go", "env", "GOCACHE"),
                 HOME=str(work), TMPDIR=str(work)))
    return source / "dist"


class NodeTools(unittest.TestCase):
    def test_architecture_manifest_isolation(self):
        from unittest import mock
        import package_node_tools as tools

        sources = set()
        for arch in MACHINES:
            platform = "linux/" + ("arm/v7" if arch == "armv7" else arch)
            with mock.patch.object(tools.subprocess, "run") as runner, \
                 mock.patch.object(tools.subprocess, "check_output", return_value="sandbox-only") as create:
                tools.nginx_image(arch, Path("fixture.tar"))
            pull, export, remove = [c.args[0] for c in runner.call_args_list]
            self.assertEqual(pull[:-1], ["docker", "pull", "--platform", platform])
            self.assertRegex(pull[-1], r"^nginx@sha256:[0-9a-f]{64}$")
            self.assertNotIn(pull[-1], sources | {tools.INDEX})
            sources.add(pull[-1])
            cmd = create.call_args.args[0]
            self.assertEqual(cmd[cmd.index("--platform")+1], platform)
            self.assertEqual(cmd[cmd.index("--network")+1], "none")
            self.assertIn(pull[-1], cmd)
            self.assertEqual(export[:2], ["docker","export"])
            self.assertEqual(remove, ["docker","rm","sandbox-only"])


class Distribution(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        tmp = tempfile.TemporaryDirectory()
        cls.addClassCleanup(tmp.cleanup)
        cls.work = Path(tmp.name)
        cls.binary = cls.work / "hopaxis"
        run("go", "build", "-p", "2", "-mod=readonly", "-buildvcs=false",
            "-o", cls.binary, "./cmd/hopaxis")
        cls.dist = package(cls.work)
        cls.pin = sandbox.digest((cls.dist / SUMS).read_bytes())
        cls.public = cls.work / "public"
        cls.release = cls.public / VERSION
        key = cls.work / "signing.key"
        cls.pub = run(cls.binary, "mirror", "keygen", "--key", key).split("=", 1)[1]
        run(cls.binary, "mirror", "prepare", "--from", cls.dist, "--to", cls.public,
            "--version", VERSION, "--sha256", cls.pin, "--key", key)

        cls.cert = cls.work / "server.pem"
        tls_key = cls.work / "server.key"
        config = cls.work / "openssl.cnf"
        config.write_text("[req]\nprompt=no\ndistinguished_name=dn\nx509_extensions=ext\n"
                          "[dn]\nCN=127.0.0.1\n[ext]\nsubjectAltName=IP:127.0.0.1\n")
        run("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
            "-config", config, "-out", cls.cert, "-keyout", tls_key)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            cls.port = sock.getsockname()[1]
        addr = f"127.0.0.1:{cls.port}"
        cls.base = "https://" + addr
        server = subprocess.Popen([cls.binary, "mirror", "serve", "--listen", addr,
                                   "--root", cls.public, "--tls-cert", cls.cert,
                                   "--tls-key", tls_key], env=GO_ENV, cwd=cls.work)
        cls.addClassCleanup(server.wait, timeout=5)
        cls.addClassCleanup(server.terminate)
        for _ in range(100):
            if server.poll() is not None:
                raise RuntimeError("mirror serve exited early")
            try:
                if cls.request(SUMS) == (200, (cls.dist / SUMS).read_bytes()):
                    return
            except ConnectionRefusedError:
                pass
            time.sleep(0.05)
        raise RuntimeError("mirror serve was not ready")

    @classmethod
    def request(cls, name, method="GET", **headers):
        conn = http.client.HTTPSConnection("127.0.0.1", cls.port, timeout=3,
                                           context=ssl.create_default_context(cafile=str(cls.cert)))
        try:
            conn.request(method, f"/{VERSION}/{name}", headers=headers)
            response = conn.getresponse()
            return response.status, response.read()
        finally:
            conn.close()

    def test_read_only_mirror(self):
        self.assertEqual(self.request(SUMS, "HEAD"), (200, b""))
        self.assertEqual(self.request(SUMS, Range="bytes=1-6"), (206, (self.dist / SUMS).read_bytes()[1:7]))
        self.assertEqual(self.request(SUMS, "PUT")[0], 405)
        for name in ("", "../signing.key", "server.key", "notes.md"):
            self.assertEqual(self.request(name)[0], 404)
        self.assertEqual(self.request(SUMS + ".sig"), (200, (self.release / (SUMS + ".sig")).read_bytes()))

    def test_archive_service_assets(self):
        import tarfile
        sums = {f: h for h, f in (line.split() for line in (self.dist / SUMS).read_text().splitlines())}
        with tarfile.open(self.dist / "hopaxis-offline-linux.tar.gz") as package:
            inner = {f: h for h, f in (line.split() for line in package.extractfile("hopaxis/" + SUMS).read().decode().splitlines())}
            for arch in MACHINES:
                name = f"hopaxis-archive-linux-{arch}"
                raw = program("archive-" + arch)
                self.assertEqual((self.dist / name).read_bytes(), raw)
                self.assertEqual(package.extractfile("hopaxis/" + name).read(), raw)
                self.assertEqual(sums[name], sandbox.digest(raw))
                self.assertEqual(inner[name], sums[name])
                self.assertEqual(self.request(name), (200, raw))

    def test_market_archives(self):
        import tarfile
        import zipfile
        names = ["HopAxis-market.zip", "HopAxis-market.tgz"]
        with tarfile.open(self.dist / "hopaxis-offline-linux.tar.gz") as package:
            for readme in ("README.md", "README.zh-CN.md"):
                self.assertEqual(package.extractfile("hopaxis/" + readme).read(), (ROOT / readme).read_bytes())
            for name in names:
                raw = (self.dist / name).read_bytes()
                self.assertEqual(package.extractfile("hopaxis/" + name).read(), raw)
                self.assertEqual(self.request(name), (200, raw))
        with zipfile.ZipFile(self.dist / names[0]) as z, tarfile.open(self.dist / names[1]) as tgz:
            self.assertEqual(sorted(z.namelist()), sorted(tgz.getnames()))
            self.assertIn("market.json", z.namelist())
            sums = {f: h for h, f in (line.split() for line in z.read(SUMS).decode().splitlines())}
            self.assertEqual(set(sums), set(z.namelist()) - {SUMS})
            for name in z.namelist():
                self.assertEqual(z.read(name), tgz.extractfile(name).read())
                if name != SUMS:
                    self.assertEqual(sums[name], sandbox.digest(z.read(name)))

    def test_prepare_is_atomic(self):
        dest = self.work / "reject"
        damaged = self.work / "damaged"
        shutil.copytree(self.dist, damaged)
        (damaged / "hopaxis-linux-armv7").write_bytes(b"incomplete")
        for src, target, pin in ((self.dist, dest, "0" * 64), (damaged, dest, self.pin),
                                 (self.dist, self.public, self.pin)):
            run(self.binary, "mirror", "prepare", "--from", src, "--to", target,
                "--version", VERSION, "--sha256", pin, ok=False)
            self.assertEqual(list(dest.glob("*")), [])
        self.assertEqual((self.release / "hopaxis-linux-armv7").read_bytes(), program("armv7"))

    def client(self, machine):
        # Reuse the temporary-root installer and stubs, replacing only the
        # download stub with a TLS client restricted to this exact server.
        case = sandbox.Downloads()
        self.addCleanup(case.doCleanups)
        case.setUp()
        case.stub("uname", 'case "$1" in -s) echo Linux;; -m) echo "$MACHINE";; esac')
        case.stub("docker", """
case "$1" in
    info) echo "$MACHINE" ;;
    load) [ "$2" = -i ] && cp "$3" "$ROOT/loaded" ;;
    image) [ "$2" = inspect ] && echo "$3" >"$ROOT/tag" ;;
    *) exit 1 ;;
esac""")
        case.stub("curl", r"""
for url do :; done
printf '%s\n' "$url" >> "$ROOT/requests"
case "$url" in "$BASE/"*) ;; *) exit 90 ;; esac
while [ "$#" -gt 1 ]; do
    case "$1" in
        -o) out=$2 ;;
        --max-redirs) redirects=$2 ;;
    esac
    shift
done
[ "$redirects" = 0 ] || exit 91
"$CURL" -q -fsS --globoff --proto '=https' --cacert "$CERT" --max-time 4 -o "$out" "$url"
# Damage only the downloaded fixture copy, after the real TLS transfer.
# The mirror itself now withholds files that disagree with the manifest.
if [ "${url##*/}" = "${CORRUPT_DOWNLOAD:-}" ]; then printf tampered > "$out"; fi
""")
        env = dict(MACHINE=machine, BASE=self.base, CERT=str(self.cert), CURL=shutil.which("curl"),
                   HOPAXIS_MIRROR_ONLY="1", HOPAXIS_MIRRORS=self.base, HOPAXIS_VERSION=VERSION,
                   HOPAXIS_SUMS_SHA256=self.pin)
        return case, env

    def test_install_and_docker(self):
        for arch, machine in MACHINES.items():
            for offline in (False, True):
                with self.subTest(arch=arch, offline=offline):
                    case, env = self.client(machine)
                    args = ["--offline", self.release] if offline else []
                    binary = "hopaxis-linux-" + arch
                    image = f"hopaxis-docker-linux-{arch}.tar.gz"
                    services = ["hopaxis-controller.service", "hopaxis-node.service"]
                    for script, options, files in (
                        (case.local_install, ["both", "--drivers"], [binary, services[0], "setup-bbr.sh", services[1], f"hopaxis-drivers-linux-{arch}.tar.gz"]),
                        (sandbox.IMAGE, [], [image]),
                    ):
                        urls = case.run_script(script, *options, *args, **env)
                        expected = [f"{self.base}/{VERSION}/{name}" for name in [SUMS, *files]]
                        self.assertEqual(urls, [] if offline else expected)
                    self.assertEqual(case.program.read_bytes(), program(arch))
                    helper = (case.root / "etc/systemd/system/hopaxis-bbr.service").read_text()
                    self.assertIn("bbr-host --mode native --from-config", helper)
                    self.assertIn("PartOf=hopaxis-node.service", helper)
                    self.assertIn("RestrictAddressFamilies=AF_UNIX", helper)
                    for name in services:
                        self.assertEqual((case.root / "etc/systemd/system" / name).read_bytes(),
                                         (self.dist / name).read_bytes())
                    for name in DRIVERS:
                        self.assertEqual((case.root / "usr/local/lib/hopaxis" / name).read_text(), f"{arch}/{name}")
                    tag = "ghcr.io/loong1996/hopaxis:" + VERSION[1:]
                    platform = "linux/" + ("arm/v7" if arch == "armv7" else arch)
                    self.assertEqual(gzip.decompress(case.loaded.read_bytes()).decode(), f"{platform} {tag}")
                    self.assertEqual((case.root / "tag").read_text().strip(), tag)

    def test_reject_corruption_and_origin(self):
        case, env = self.client("x86_64")
        case.program.parent.mkdir(parents=True)
        case.program.write_bytes(b"previous installation")
        metadata = case.root / "etc/hopaxis"
        metadata.mkdir(parents=True)
        (metadata / ".installed-hopaxis").write_text(sandbox.digest(case.program.read_bytes()))
        for script, asset in ((case.local_install, "hopaxis-linux-amd64"),
                              (sandbox.IMAGE, "hopaxis-docker-linux-amd64.tar.gz")):
            for bad in ({"HOPAXIS_MIRRORS": "https://github.com"}, {"HOPAXIS_SUMS_SHA256": ""}):
                self.assertEqual(case.run_script(script, ok=False, **{**env, **bad}), [])
            path = self.release / asset
            try:
                path.write_bytes(b"tampered")
                options = ["--upgrade"] if script == case.local_install else []
                self.assertEqual(self.request(asset)[0], 404)
                self.assertEqual(self.request(asset, Range="bytes=0-3")[0], 404)
                self.assertEqual(case.run_script(script, *options, "--offline", self.release, ok=False, **env), [])
                self.assertEqual(case.program.read_bytes(), b"previous installation")
                self.assertFalse(case.loaded.exists())
            finally:
                shutil.copyfile(self.dist / asset, path)
            self.assertEqual(self.request(asset), (200, (self.dist / asset).read_bytes()))
            urls = case.run_script(script, *options, ok=False, CORRUPT_DOWNLOAD=asset, **env)
            self.assertEqual(urls, [f"{self.base}/{VERSION}/{f}" for f in (SUMS, asset)])
            self.assertEqual(case.program.read_bytes(), b"previous installation")
            self.assertFalse(case.loaded.exists())

    def test_node_updater(self):
        # Add only a test file through a temporary Go overlay. The real fetch,
        # signature, version, cache and staging code stays unchanged.
        probe = self.work / "probe_test.go"
        probe.write_text(NODE_TEST)
        overlay = self.work / "overlay.json"
        virtual = ROOT / "internal/updater/dist_acceptance_test.go"
        overlay.write_text(json.dumps({"Replace": {str(virtual): str(probe)}}))
        env = dict(GO_ENV, HOPAXIS_MIRRORS=self.base, HOPAXIS_MIRROR_ONLY="1",
                   HOPAXIS_RELEASE_KEY=self.pub, HOPAXIS_SUMS_SHA256=self.pin,
                   DIST_CERT=str(self.cert), DIST_ROOT=str(self.public), DIST_VERSION=VERSION)
        output = run("go", "test", "-p", "2", "-mod=readonly", "-count=1", "-v", "-overlay", overlay,
                     "-run", "^TestDistributionAcceptance$", "./internal/updater", env=env)
        for arch in MACHINES:
            self.assertIn(f"--- PASS: TestDistributionAcceptance/{arch} ", output)


NODE_TEST = r'''package updater

import (
    "context"
    "crypto/sha256"
    "crypto/tls"
    "crypto/x509"
    "fmt"
    "net"
    "net/http"
    "os"
    "path/filepath"
    "strings"
    "sync/atomic"
    "testing"
)

func TestDistributionAcceptance(t *testing.T) {
    base := os.Getenv("HOPAXIS_MIRRORS")
    addr := strings.TrimPrefix(base, "https://")
    cert, err := os.ReadFile(os.Getenv("DIST_CERT"))
    roots := x509.NewCertPool()
    if err != nil || !roots.AppendCertsFromPEM(cert) || !strings.HasPrefix(addr, "127.0.0.1:") {
        t.Fatal("expected loopback mirror and certificate")
    }
    previous := http.DefaultTransport
    defer func() { http.DefaultTransport = previous }()
    var calls atomic.Int32
    http.DefaultTransport = &http.Transport{
        TLSClientConfig: &tls.Config{RootCAs: roots},
        DialContext: func(ctx context.Context, network, host string) (net.Conn, error) {
            calls.Add(1)
            if host != addr {
                t.Errorf("unexpected connection to %s", host)
                return nil, net.ErrClosed
            }
            return (&net.Dialer{}).DialContext(ctx, network, host)
        },
    }
    version, local := os.Getenv("DIST_VERSION"), os.Getenv("DIST_ROOT")
    for _, arch := range []string{"amd64", "arm64", "armv7"} {
        t.Run(arch, func(t *testing.T) {
            dir := t.TempDir()
            asset := "hopaxis-linux-" + arch
            staged := filepath.Join(dir, "hopaxis-"+version)
            cache := filepath.Join(dir, "update-cache", version, asset)
            want, err := os.ReadFile(filepath.Join(local, version, asset))
            if err != nil { t.Fatal(err) }
            test := func(source string, success, network bool) {
                t.Helper()
                before := calls.Load()
                err := fetch(t.Context(), dir, source, version, asset, "direct")
                if (err == nil) != success || (calls.Load() != before) != network {
                    t.Fatalf("source %q success=%t network=%t: %v", source, success, network, err)
                }
                checkFile(t, staged, string(want))
            }
            test("", true, true)
            checkFile(t, cache, string(want))
            test("", true, false)
            put(t, cache, "broken cache")
            test("", true, true)
            checkFile(t, cache, string(want))
            test(local, true, false)
            test(t.TempDir(), false, false)
            bad := t.TempDir()
            pkg := filepath.Join(bad, version)
            if err := os.Mkdir(pkg, 0700); err != nil { t.Fatal(err) }
            put(t, filepath.Join(pkg, "SHA256SUMS"), fmt.Sprintf("%x  %s\n", sha256.Sum256(want), asset))
            stale := "#!/bin/sh\necho v2.99.99\n"
            put(t, filepath.Join(pkg, asset), stale)
            test(bad, false, false) // Bytes differ from the expected digest.
            put(t, filepath.Join(pkg, "SHA256SUMS"), fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(stale)), asset))
            test(bad, false, false) // Digest is correct but the version differs.
            t.Setenv("HOPAXIS_MIRRORS", "https://github.com")
            test("", false, false)
            t.Setenv("HOPAXIS_MIRRORS", base)
            t.Setenv("HOPAXIS_RELEASE_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
            test("", false, true)
            test(local, true, false)
        })
    }
}
'''


if __name__ == "__main__":
    unittest.main(verbosity=2)
