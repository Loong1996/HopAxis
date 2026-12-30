#!/usr/bin/env python3
"""Isolated Debian ARM64 guests for testing Linux installers on Apple Silicon."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import signal
import socket
import subprocess as sp
import sys
import tempfile
import time
import uuid

SOURCE = Path(__file__).resolve().parent
ROOT = SOURCE.parents[1] / "bin/node-linux-lab"
CACHE = ROOT / "cache"
TOOL = ROOT / "tool"
VMS = ROOT / "vm"
IMAGE = "https://cloud.debian.org/images/cloud/bookworm/20261217-2695/debian-12-generic-arm64-20261217-2695.tar.xz"
ARCHIVE_HASH = "560fcce2ba3eb72fd1d56e28ebcf35975e0069b2cc5ec3d9dc34b35a7364181c326e3ae56fe73a180dd7efa2271c716194f2d36ace71115c95d2937a4e99ea29"
DISK_HASH = "8bfd552b7206d270805a0a571a9eceea413458633573ee2ece288f2db652e1f11f4397ac61d793a97eddad23e1171a7772bd43c59b36ba7f03c776ab53e50f1d"
IP = "192.0.2.1"
SSH = "/usr/bin/ssh"
KEYGEN = "/usr/bin/ssh-keygen"


def run(*args, **opts):
    return sp.run(args, check=True, **opts)


def seed(vm, port):
    keys = {}
    for key in ("identity", "host"):
        run(KEYGEN, "-q", "-t", "ed25519", "-C", "lab-" + key, "-N", "", "-f", vm / key)
        keys[key] = (vm / (key + ".pub")).read_text().strip()
    (vm / "known_hosts").write_text(f"[127.0.0.1]:{port} {keys['host']}\n")
    (vm / "ssh_config").write_text(f"""Host vm
  HostName 127.0.0.1
  Port {port}
  User root
  IdentityFile "{vm}/identity"
  UserKnownHostsFile "{vm}/known_hosts"
  GlobalKnownHostsFile /dev/null
  StrictHostKeyChecking yes
  HostKeyAlgorithms ssh-ed25519
  UpdateHostKeys no
  IdentitiesOnly yes
  IdentityAgent none
  ForwardAgent no
  ForwardX11 no
  BatchMode yes
  ConnectTimeout 3
  ExitOnForwardFailure yes
""")
    files = {
        "/etc/systemd/system/lab-ssh.socket": """[Unit]
Description=Lab SSH on the isolated virtio socket
[Socket]
ListenStream=vsock::2222
[Install]
WantedBy=sockets.target
""",
        "/etc/systemd/system/lab-ssh.service": """[Unit]
Description=Forward guest virtio socket to SSH
Wants=ssh.service
After=ssh.service
[Service]
ExecStart=/lib/systemd/systemd-socket-proxyd 127.0.0.1:22
""",
        "/etc/systemd/system/lab-address.service": f"""[Unit]
Description=Local-only endpoint for approved TCP forwards
Before=ssh.service
[Service]
Type=oneshot
ExecStart=/usr/sbin/ip address replace {IP}/32 dev lo
RemainAfterExit=yes
[Install]
WantedBy=multi-user.target
""",
        "/etc/ssh/sshd_config.d/10-lab.conf": """ListenAddress 127.0.0.1
PasswordAuthentication no
PermitRootLogin prohibit-password
GatewayPorts clientspecified
AllowAgentForwarding no
X11Forwarding no
""",
    }
    config = {
        "users": [{"name": name, "lock_passwd": True, "ssh_authorized_keys": [keys["identity"]]}
                  for name in ("root", "lab")],
        "bootcmd": [["systemctl", "mask", "--now", "systemd-networkd-wait-online.service"]],
        "disable_root": False,
        "ssh_pwauth": False,
        "ssh_keys": {"ed25519_private": (vm / "host").read_text(), "ed25519_public": keys["host"]},
        "write_files": [{"path": path, "content": content} for path, content in files.items()],
        "runcmd": [["systemctl", "daemon-reload"],
                   ["systemctl", "enable", "--now", "lab-address.service", "lab-ssh.socket"]],
    }
    with tempfile.TemporaryDirectory(dir=vm) as tmp:
        seed_dir = Path(tmp)
        (seed_dir / "user-data").write_text("#cloud-config\n" + json.dumps(config) + "\n")
        (seed_dir / "meta-data").write_text(json.dumps(
            {"instance-id": str(uuid.uuid4()), "dsmode": "local", "local-hostname": "lab-" + vm.name}))
        (seed_dir / "network-config").write_text("version: 2\nethernets: {}\n")
        run("/usr/bin/hdiutil", "makehybrid", "-quiet", "-iso", "-joliet", "-default-volume-name",
            "cidata", "-o", vm / "seed.iso", seed_dir)
    (vm / "host").unlink()


def launch(vm, port, memory):
    with (vm / "hypervisor.log").open("ab") as log:
        task = sp.Popen([vm / "linux-vm", str(port), str(memory)], cwd=vm,
                        stdin=sp.DEVNULL, stdout=log, stderr=log, start_new_session=True)
    (vm / "vm.pid").write_text(str(task.pid))
    deadline = time.monotonic() + 165
    while time.monotonic() < deadline and task.poll() is None:
        time.sleep(1)
        result = sp.run([SSH, "-F", vm / "ssh_config", "vm", "true"],
                        stdout=sp.DEVNULL, stderr=sp.DEVNULL)
        if result.returncode == 0:
            return
    raise SystemExit(f"SSH did not start. Inspect {vm}/hypervisor.log and console.log")


# Fixed hashes from Debian's Bookworm Packages and Docker's stable Bookworm
# arm64 Packages indexes. Only the Mac fetches these prerequisites.
DEBIAN_POOL = "https://deb.debian.org/debian/pool/main/"
DOCKER_POOL = "https://download.docker.com/linux/debian/dists/bookworm/pool/stable/arm64/"
DEBS = {
    DEBIAN_POOL + "j/jansson/libjansson4_2.14-2_arm64.deb":
        "49fda2bcfdf6b78098a5cdc9eaee23ef1f3b331559f02f1e32bc26f1fb6b4aec",
    DEBIAN_POOL + "n/nftables/libnftables1_1.0.6-2+deb12u2_arm64.deb":
        "7470db9de55d13b40bf7d4c928adce4b1e58aada8a22d614907b52a9724906b2",
    DEBIAN_POOL + "n/nftables/nftables_1.0.6-2+deb12u2_arm64.deb":
        "f5906f44fffdb190f84e3fdd6c07cba399205de5173f67e8742876a7865e2fc9",
    DOCKER_POOL + "containerd.io_2.4.3-1~debian.12~bookworm_arm64.deb":
        "85c5557ae88ec1720863d52db3b7991e3f455877970c71b01600a3766408f3a4",
    DOCKER_POOL + "docker-ce-cli_29.9.3-1~debian.12~bookworm_arm64.deb":
        "50c7e64dec8530341f9137613e4b8127c5269f3d45219dcf1a197cd8ef5b8512",
    DOCKER_POOL + "docker-ce_29.9.3-1~debian.12~bookworm_arm64.deb":
        "8fff6ababa422c4a35562817c109a4b1a71870e9572f82fd9283a69df23f35e9",
    DOCKER_POOL + "docker-compose-plugin_5.8.1-1~debian.12~bookworm_arm64.deb":
        "567d0eb7d000cefd3ec22c5215cbef8ed23d23e7452756b397d6487a2db0fb60",
}


def verified(path, expected):
    if not path.is_file() or path.is_symlink():
        return False
    h = hashlib.sha512() if len(expected) == 128 else hashlib.sha256()
    with path.open("rb") as handle:
        for data in iter(lambda: handle.read(1024 * 1024), b""):
            h.update(data)
    return h.hexdigest() == expected


def fetch(url, path, expected):
    if verified(path, expected):
        return
    print("Downloading and checking", path.name, flush=True)
    with tempfile.TemporaryDirectory(dir=CACHE) as tmp:
        out = Path(tmp) / path.name
        run("/usr/bin/curl", "-q", "-fsSL", "--proto", "=https", "--proto-redir", "=https",
            "--connect-timeout", "15", "--retry", "2", "--max-time", "900", "-o", out, url)
        if not verified(out, expected):
            raise SystemExit("Rejected download: checksum mismatch for " + path.name)
        out.replace(path)


def prepare(docker):
    if not verified(CACHE / "disk.raw", DISK_HASH):
        fetch(IMAGE, CACHE / "debian.tar.xz", ARCHIVE_HASH)
        with tempfile.TemporaryDirectory(dir=CACHE) as tmp:
            run("/usr/bin/tar", "-xJf", CACHE / "debian.tar.xz", "-C", tmp, "disk.raw")
            raw = Path(tmp) / "disk.raw"
            if not verified(raw, DISK_HASH):
                raise SystemExit("Unexpected raw Debian disk checksum")
            raw.replace(CACHE / "disk.raw")
    if docker:
        for url, digest in DEBS.items():
            fetch(url, CACHE / Path(url).name, digest)
    executable = TOOL / "linux-vm"
    inputs = [SOURCE / "VirtualMachine.swift", SOURCE / "entitlements.plist"]
    if not executable.exists() or any(p.stat().st_mtime > executable.stat().st_mtime for p in inputs):
        with tempfile.TemporaryDirectory(dir=TOOL) as tmp:
            out = Path(tmp) / "linux-vm"
            run("/usr/bin/swiftc", "-module-cache-path", TOOL / "modules", inputs[0], "-o", out)
            run("/usr/bin/codesign", "--force", "--sign", "-", "--entitlements", inputs[1], out)
            out.replace(executable)


def remote(vm, command, **opts):
    return run(SSH, "-F", vm / "ssh_config", "vm", command, **opts)


def install_docker(vm):
    # Send only locked OS packages through SSH. No Docker daemon or Docker
    # socket is shared with the host, and no container image is preloaded.
    with tempfile.TemporaryFile(dir=vm) as bundle:
        run("/usr/bin/tar", "-cf", "-", "--no-xattrs", *(Path(url).name for url in DEBS),
            cwd=CACHE, stdout=bundle, env=dict(os.environ, COPYFILE_DISABLE="1"))
        bundle.seek(0)
        remote(vm, """set -eu
d=$(mktemp -d)
cd "$d"
tar -xf -
dpkg -i ./*.deb >/dev/null
rm -f -- ./*.deb
cd /
rmdir "$d"
systemctl is-active --quiet docker
docker version --format 'Docker Engine {{.Server.Version}}'
docker compose version
test -z "$(docker images -q)" """, stdin=bundle)


def certificate(path):
    data = Path(path).read_bytes().strip()
    if not re.fullmatch(rb"-----BEGIN CERTIFICATE-----\s+[A-Za-z0-9+/=\r\n]+-----END CERTIFICATE-----", data):
        raise SystemExit("--ca expects a single PEM-encoded public CA certificate")
    run("/usr/bin/openssl", "x509", "-noout", "-checkend", "0", input=data, stdout=sp.DEVNULL)
    return data + b"\n"


def forward(vm, config):
    if not (config["allow"] or config["publish"]):
        return
    args = []
    for guest, host in config["allow"]:
        args.extend(["-R", f"{IP}:{guest}:127.0.0.1:{host}"])
    for host, guest in config["publish"]:
        args.extend(["-L", f"127.0.0.1:{host}:127.0.0.1:{guest}"])
    with (vm / "tunnel.log").open("ab") as log:
        run(SSH, "-F", vm / "ssh_config", "-S", "./tunnel.sock", "-M", "-fNT",
            "-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=2", *args, "vm",
            stdin=sp.DEVNULL, stdout=log, stderr=log, cwd=vm)


def check(vm, pristine=False):
    command = """set -eu
test "$(cat /proc/1/comm)" = systemd
test "$(uname -m)" = aarch64
test -z "$(ip route show default)"
test -z "$(ip -6 route show default)"
systemctl is-active --quiet lab-address.service
systemctl is-active --quiet lab-ssh.socket
ip -brief address show dev lo
printf 'Debian %s, %s, PID 1 %s, state %s\\n' "$(cat /etc/debian_version)" "$(uname -m)" \
    "$(cat /proc/1/comm)" "$(systemctl is-system-running --wait)"
"""
    if pristine:
        command += """command -v curl wget
if command -v hopaxis || find / -xdev -iname '*hopaxis*' -o -xdev -iname 'join-node.sh' | grep -q .; then
    echo 'Unexpected project files in fresh guest' >&2
    exit 1
fi
"""
    remote(vm, command, timeout=35)


def info(vm, config):
    print(f"{vm.name}: SSH 127.0.0.1:{config['port']} as root or lab")
    print(f"ssh -F '{vm}/ssh_config' vm")
    print(run(KEYGEN, "-E", "sha256", "-lf", vm / "host.pub",
              capture_output=True, text=True).stdout.strip())
    for guest, host in config["allow"]:
        print(f"guest {IP}:{guest} -> host 127.0.0.1:{host}")
    for host, guest in config["publish"]:
        print(f"host 127.0.0.1:{host} -> guest 127.0.0.1:{guest}")


def start(vm, config, fresh=False):
    port = config["port"]
    if running(vm, config):
        raise SystemExit("VM already running")
    (vm / "tunnel.sock").unlink(missing_ok=True)
    launch(vm, port, config["memory"])
    if fresh:
        if config["ca"]:
            remote(vm, "cat > /usr/local/share/ca-certificates/lab.crt && update-ca-certificates >/dev/null",
                   input=certificate(config["ca"]))
        if config["hostnames"]:
            remote(vm, "cat >> /etc/hosts", input=("\n" + IP + " " + " ".join(config["hostnames"]) + "\n").encode())
        if config["docker"]:
            install_docker(vm)
    forward(vm, config)
    check(vm, pristine=fresh)
    info(vm, config)


def create(vm, config):
    if config["ca"]:
        certificate(config["ca"])
    if vm.exists():
        raise SystemExit("Instance already exists. Choose a new name or explicitly reset the existing one.")
    prepare(config["docker"])
    vm.mkdir(mode=0o700)
    (vm / "instance.json").write_text(json.dumps(config, indent=2) + "\n")
    os.link(TOOL / "linux-vm", vm / "linux-vm")
    seed(vm, config["port"])
    run("/bin/cp", "-c", CACHE / "disk.raw", vm / "disk.raw")
    os.truncate(vm / "disk.raw", 8 * 1024**3)
    start(vm, config, fresh=True)


def running(vm, config):
    pid_path = vm / "vm.pid"
    if not pid_path.exists():
        return False
    pid = int(pid_path.read_text())
    if pid <= 1:
        return False
    result = sp.run(["/bin/ps", "-ww", "-p", str(pid), "-o", "command="], capture_output=True, text=True)
    expected = f"{vm}/linux-vm {config['port']} {config['memory']}"
    return result.returncode == 0 and result.stdout.strip() == expected


def stop(vm, config, force=False):
    if not running(vm, config):
        return
    try:
        sp.run([SSH, "-F", vm / "ssh_config", "vm", "systemctl poweroff"], timeout=8,
               stdin=sp.DEVNULL, stdout=sp.DEVNULL, stderr=sp.DEVNULL)
    except sp.TimeoutExpired:
        pass
    for _ in range(60):
        if not running(vm, config):
            return
        time.sleep(0.25)
    if force:
        # Only destroy's explicitly selected, disposable guest can get here.
        # Check the instance-specific executable again before signalling.
        pid = int((vm / "vm.pid").read_text())
        if running(vm, config):
            os.kill(pid, signal.SIGTERM)
            for _ in range(30):
                if not running(vm, config):
                    return
                time.sleep(.15)
    raise SystemExit("Guest did not shut down. Inspect the instance before using destroy --force.")


def mapping(value):
    ports = value.split(":")
    if len(ports) not in (1, 2) or not all(p.isdecimal() and 1 <= int(p) <= 65535 for p in ports):
        raise argparse.ArgumentTypeError("Expected PORT or PORT:PORT")
    return [int(ports[0]), int(ports[-1])]


def validate_ports(pairs, host_idx):
    if any(pair[host_idx] < 1024 for pair in pairs):
        raise SystemExit("Use unprivileged host TCP ports 1024–65535")
    if len({p[0] for p in pairs}) != len(pairs):
        raise SystemExit("Reused listener port")


def options(args):
    validate_ports(args.allow, 1)
    validate_ports(args.publish, 0)
    for label in args.hostname:
        if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9.-]{0,251}", label):
            raise SystemExit("Invalid endpoint hostname")
    port = args.ssh_port
    if port is None:
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            port = s.getsockname()[1]
    if not 1024 <= port <= 65535 or port in {p[0] for p in args.publish}:
        raise SystemExit("Invalid or conflicting SSH port")
    if not 768 <= args.memory <= 4096:
        raise SystemExit("Use 768–4096 MiB of guest memory")
    return dict(kind="isolated-debian-v1", port=port, memory=args.memory, docker=args.docker,
                allow=args.allow, publish=args.publish, hostnames=args.hostname,
                ca=str(args.ca.resolve()) if args.ca else None)


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    tasks = parser.add_subparsers(dest="action", required=True)
    prep = tasks.add_parser("prepare", help="Fetch and verify the official base disk and build the local launcher")
    prep.add_argument("--docker", action="store_true")
    tasks.add_parser("clear-cache", help="Remove local OS archives, base disk and Swift build cache")
    new = tasks.add_parser("create", help="Create a clean instance")
    new.add_argument("name")
    new.add_argument("--ssh-port", type=int)
    new.add_argument("--memory", type=int, default=1024, metavar="MIB")
    new.add_argument("--allow", type=mapping, action="append", default=[], metavar="GUEST[:HOST]")
    new.add_argument("--publish", type=mapping, action="append", default=[], metavar="HOST[:GUEST]")
    new.add_argument("--ca", type=Path, help="Install one public PEM CA in this guest")
    new.add_argument("--hostname", action="append", default=[], help=f"Resolve a test hostname to {IP}")
    new.add_argument("--docker", action="store_true", help="Install Docker and Compose into this guest offline")
    for action in ("start", "stop", "reset", "destroy", "check", "info"):
        command = tasks.add_parser(action)
        command.add_argument("name")
        if action == "destroy":
            command.add_argument("--force", action="store_true",
                                 help="Terminate this private VM if a graceful guest shutdown fails")
    args = parser.parse_args()
    if sys.platform != "darwin" or os.uname().machine != "arm64":
        raise SystemExit("Requires Apple Silicon macOS and Swift command line tools")
    for path in (ROOT, CACHE, TOOL, TOOL / "tmp", VMS):
        if path.is_symlink():
            raise SystemExit(f"Refusing symlink {path}")
        path.mkdir(mode=0o700, exist_ok=True, parents=True)
        if path.stat().st_uid != os.getuid() or path.stat().st_mode & 0o077:
            raise SystemExit(f"Lab data must be private: {path}")
    os.environ["TMPDIR"] = str(TOOL / "tmp")
    if args.action == "prepare":
        return prepare(args.docker)
    if args.action == "clear-cache":
        if any(VMS.iterdir()) or any(ROOT.glob("test-*")) or any(ROOT.glob("release-*")):
            raise SystemExit("Stop and destroy lab guests and finish any running journeys first")
        for folder in (CACHE, TOOL):
            shutil.rmtree(folder)
        return
    if not re.fullmatch(r"[a-z][a-z0-9-]{0,30}", args.name):
        raise SystemExit("Use a short lowercase instance name with letters, numbers or hyphens")
    vm = VMS / args.name
    if vm.is_symlink():
        raise SystemExit("Refusing symlinked instance")
    if args.action == "create":
        return create(vm, options(args))
    marker = vm / "instance.json"
    if not marker.is_file() or marker.is_symlink():
        raise SystemExit("Unknown lab instance")
    config = json.loads(marker.read_text())
    if config.get("kind") != "isolated-debian-v1":
        raise SystemExit("Not a managed Debian lab instance")
    if args.action == "start":
        return start(vm, config)
    if args.action == "info":
        print("running" if running(vm, config) else "stopped")
        return info(vm, config)
    if args.action == "check":
        return check(vm)
    if args.action == "reset" and config["ca"]:
        certificate(config["ca"])
    stop(vm, config, force=args.action == "destroy" and args.force)
    if args.action in ("destroy", "reset"):
        shutil.rmtree(vm)
    if args.action == "reset":
        create(vm, config)


if __name__ == "__main__":
    main()
