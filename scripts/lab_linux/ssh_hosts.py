"""Two independent, offline Debian hosts for SSH and management relay tests."""
from contextlib import contextmanager, ExitStack
from dataclasses import dataclass, field, replace
import json
from pathlib import Path, PurePosixPath
import secrets
import shlex
import shutil
import socket
import subprocess as sp
import sys

sys.dont_write_bytecode = True
import lab


@dataclass(frozen=True)
class Host:
    vm: Path
    host: str
    port: int
    user: str
    fingerprint: str
    ssh_config: Path
    key: Path
    alias: str = "vm"
    encrypted_key: Path | None = None
    passphrase: str = field(default="", repr=False)
    password: str = field(default="", repr=False)

    def run(self, args, *, input=None, timeout=30):
        command = args if isinstance(args, str) else shlex.join(map(str, args))
        result = sp.run([lab.SSH, "-F", self.ssh_config, self.alias, command],
                        capture_output=True, input=input, timeout=timeout)
        if result.returncode:
            # Avoid printing a command, output, or file payload in logs.
            raise RuntimeError(f"Remote command on {self.vm.name} exited {result.returncode}")
        return result.stdout.decode("utf-8", errors="replace").rstrip("\n")

    def put(self, src, dst, mode=0o600):
        """Copy a test fixture over a pinned SSH session. Never used by journey.py."""
        path = PurePosixPath(dst)
        if not path.is_absolute() or ".." in path.parts or not (0 < mode <= 0o777):
            raise ValueError("Expected an absolute guest path and ordinary file mode")
        body = src if isinstance(src, bytes) else Path(src).read_bytes()
        command = f"""set -eu
umask 077
target={shlex.quote(str(path))}
tmp=$(mktemp "$target.XXXXXX")
trap 'test ! -f "$tmp" || rm -- "$tmp"' EXIT
cat > "$tmp"
chmod {mode:o} "$tmp"
mv -T -- "$tmp" "$target"
"""
        self.run(command, input=body, timeout=150)


def _encrypted(key):
    copy = key.with_suffix(".encrypted")
    shutil.copyfile(key, copy)
    copy.chmod(0o600)
    secret = secrets.token_urlsafe(32)
    data = (secret + "\n").encode()
    # No controlling TTY or askpass helper. Feed both passphrase prompts
    # through an anonymous pipe and retain the passphrase in Python only.
    options = dict(capture_output=True, start_new_session=True, check=True, timeout=20,
                   env={"PATH": "/usr/bin:/bin", "SSH_ASKPASS_REQUIRE": "never"})
    sp.run([lab.KEYGEN, "-q", "-p", "-f", copy], input=data * 2, **options)
    pub = sp.run([lab.KEYGEN, "-y", "-f", copy], input=data, **options)
    if pub.stdout.split()[:2] != key.with_suffix(".pub").read_bytes().split()[:2]:
        raise RuntimeError("Unexpected public key after encryption")
    return copy, secret


def _mapping(pair):
    if isinstance(pair, (list, tuple)):
        if len(pair) != 2:
            raise ValueError("Expected a port or a pair of ports")
        return f"{pair[0]}:{pair[1]}"
    return str(pair)


@contextmanager
def _guest(name, allow, publish, ca, docker, password):
    vm = lab.VMS / name
    tool = [sys.executable, "-B", lab.SOURCE / "lab.py"]
    args = ["create", name]
    for pair in allow:
        args.extend(["--allow", _mapping(pair)])
    for pair in publish:
        args.extend(["--publish", _mapping(pair)])
    if ca:
        args += ["--ca", ca]
    if docker:
        args += ["--docker", "--memory", "1536"]
    try:
        sp.run(tool + args, check=True, capture_output=True, timeout=1200)
        port = json.loads((vm / "instance.json").read_text())["port"]
        listeners = sp.run(["/usr/sbin/lsof", "-nP", "-a", f"-iTCP:{port}", "-sTCP:LISTEN", "-Fn"],
                           capture_output=True, text=True, check=True).stdout
        sockets = {line for line in listeners.splitlines() if line.startswith("n")}
        if sockets != {f"n127.0.0.1:{port}"}:
            raise RuntimeError("SSH must listen on IPv4 loopback only")
        fingerprint = sp.run([lab.KEYGEN, "-lf", vm / "host.pub", "-E", "sha256"],
                             capture_output=True, text=True, check=True).stdout.split()[1]
        encrypted, passphrase = _encrypted(vm / "identity")
        account_password = secrets.token_urlsafe(32) if password else ""
        target = Host(vm, "127.0.0.1", port, "root", fingerprint, vm / "ssh_config", vm / "identity",
                      encrypted_key=encrypted, passphrase=passphrase, password=account_password)
        if password:
            target.run(["chpasswd"], input=("lab:" + account_password + "\n").encode())
            target.put(b"lab ALL=(root) NOPASSWD: ALL\n", "/etc/sudoers.d/lab-fixture", 0o440)
            target.run("""set -eu
visudo -cf /etc/sudoers.d/lab-fixture >/dev/null
printf '\\nMatch User lab\\n    PasswordAuthentication yes\\n    AllowTcpForwarding no\\n' >> /etc/ssh/sshd_config
sshd -t
systemctl reload ssh
runuser -u lab -- sudo -n true
""")
        yield target
    finally:
        if (vm / "instance.json").is_file():
            sp.run(tool + ["destroy", name, "--force"], check=True, capture_output=True, timeout=40)


def _jump(front, ix):
    key = front.vm / "jump"
    sp.run([lab.KEYGEN, "-q", "-t", "ed25519", "-C", "limited-jump", "-N", "", "-f", key], check=True)
    front.run("""set -eu
useradd --create-home --shell /usr/sbin/nologin labjump
install -d -o labjump -g labjump -m 0700 /home/labjump/.ssh
""")
    front.put(key.with_suffix(".pub"), "/home/labjump/.ssh/authorized_keys")
    front.run("""set -eu
chown labjump:labjump /home/labjump/.ssh/authorized_keys
cat >> /etc/ssh/sshd_config <<'END'

Match User labjump
    AuthenticationMethods publickey
    AllowTcpForwarding local
    PermitOpen 192.0.2.1:2222
    PermitListen none
    AllowStreamLocalForwarding no
    AllowAgentForwarding no
    X11Forwarding no
    PermitTTY no
    PermitTunnel no
    PermitUserRC no
    MaxSessions 0
END
sshd -t
systemctl reload ssh
""")
    aliases = front.vm / "jump-hosts"
    aliases.write_text("front " + (front.vm / "host.pub").read_text() + "ix " + (ix.vm / "host.pub").read_text())
    config = front.vm / "jump.conf"
    config.write_text(f"""Host jump
  HostName 127.0.0.1
  HostKeyAlias front
  User labjump
  Port {front.port}
  IdentityFile "{key}"
Host ix
  HostName {lab.IP}
  HostKeyAlias ix
  Port 2222
  User root
  ProxyJump jump
  IdentityFile "{ix.key}"
Host *
  UserKnownHostsFile "{aliases}"
  GlobalKnownHostsFile /dev/null
  StrictHostKeyChecking yes
  HostKeyAlgorithms ssh-ed25519
  UpdateHostKeys no
  IdentitiesOnly yes
  IdentityAgent none
  ForwardAgent no
  ForwardX11 no
  BatchMode yes
  ConnectTimeout 5
""")
    return (replace(front, user="labjump", key=key, alias="jump", ssh_config=config, password="",
                    encrypted_key=None, passphrase=""),
            replace(ix, host=lab.IP, port=2222, alias="ix", ssh_config=config))


def _spare_port():
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()[1]


@dataclass
class SSHHosts:
    front: Host
    ix: Host
    jump: Host
    ix_via_front: Host
    _links: tuple
    _enabled: bool = False

    def enable_ix_to_front(self):
        if self._enabled or not self._links:
            return
        args = []
        for port, local in self._links:
            args.extend(["-R", f"{lab.IP}:{port}:127.0.0.1:{local}"])
        sp.run([lab.SSH, "-F", self.ix.ssh_config, "-M", "-S", "./ix-out.sock", "-fNT", *args, "vm"],
               cwd=self.ix.vm, stdin=sp.DEVNULL, stdout=sp.DEVNULL, stderr=sp.DEVNULL, check=True)
        self._enabled = True

    def disable_ix_to_front(self):
        if self._enabled:
            sp.run([lab.SSH, "-F", self.ix.ssh_config, "-S", "./ix-out.sock", "-O", "exit", "vm"],
                   cwd=self.ix.vm, capture_output=True, check=True)
            self._enabled = False


@contextmanager
def ssh_hosts(*, allow=(), ca=None, ix_allow=(), docker=False, password=False, ix_to_front=(),
              front_publish=(), ix_publish=()):
    """Create front and IX guests, then verify the restricted SSH jump path.

    allow and ix_allow use the same guest:host TCP mapping as lab.py.
    ix_to_front lists only the front TCP services IX may initiate traffic to.
    Every externally reachable listener is on 127.0.0.1.
    """
    if any(type(port) is not int or not 1024 <= port <= 65535 for port in ix_to_front):
        raise ValueError("Expected unprivileged IX-to-front service ports")
    if len(set(ix_to_front)) != len(ix_to_front):
        raise ValueError("Duplicate IX-to-front service port")
    suffix = secrets.token_hex(4)
    links = tuple((port, _spare_port()) for port in ix_to_front)
    with ExitStack() as stack:
        ix = stack.enter_context(_guest("ix-" + suffix, ix_allow, ix_publish, ca, docker, password))
        front = stack.enter_context(_guest(
            "front-" + suffix, [*allow, (2222, ix.port)],
            [*front_publish, *((local, port) for port, local in links)], ca, docker, password))
        jump, indirect = _jump(front, ix)
        hosts = SSHHosts(front, ix, jump, indirect, links)
        if indirect.run(["hostname"]) != ix.run(["hostname"]):
            raise RuntimeError("The SSH jump path did not reach the intended IX")
        hosts.enable_ix_to_front()
        stack.callback(hosts.disable_ix_to_front)
        yield hosts


if __name__ == "__main__":
    with ssh_hosts() as hosts:
        print("SSH and ProxyJump verified for", hosts.front.run(["hostname"]), hosts.ix_via_front.run(["hostname"]))
