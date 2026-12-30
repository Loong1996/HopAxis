#!/usr/bin/env python3
"""Verify regional ingress on an isolated Apple Virtualization Debian guest only."""
import argparse
from contextlib import contextmanager
import hashlib
import os
from pathlib import Path
import secrets
import subprocess as sp
import sys

import lab

ROOT=Path(__file__).resolve().parents[2]
OUT=ROOT/"bin/next-release/traffic/firewall"
PACKAGES={url.split("/")[-1]:digest for url,digest in lab.DEBS.items() if url.startswith(lab.DEBIAN_POOL)}
PACKAGES.update({"ipset_7.17-1_arm64.deb":"e6e32d83569f1807ab6dc49c95f9e1a4aa02c2c6a6082ad20c19390cbb356788",
                 "libipset13_7.17-1_arm64.deb":"a4228f09e7f5138d4b2a42176988cedddad5c5e846ea8ed7e243bde9ffd3a10d"})


def checked_packages():
    for name,digest in PACKAGES.items():
        file=lab.CACHE/name
        if not file.is_file():
            file=OUT/name
        if not file.is_file():
            path="i/ipset/" if "ipset" in name else "n/nftables/" if "nftables" in name else "j/jansson/"
            lab.run("curl","--proto","=https","-fsS","--max-time","120",lab.DEBIAN_POOL+path+name,"-o",file)
        if digest!=hashlib.sha256(file.read_bytes()).hexdigest():
            raise RuntimeError("Debian package digest mismatch "+name)
        yield file


class Guest:
    def __init__(self,name):
        self.name=name
        self.path=lab.VMS/name

    def run(self,cmd,stdin=None,capture=False,timeout=90):
        return sp.run([lab.SSH,"-F",self.path/"ssh_config","vm",cmd],check=True,input=stdin,
                      stdout=sp.PIPE if capture else None,timeout=timeout).stdout

    def send(self,path,dst):
        self.run("umask 077; cat > "+dst,path.read_bytes())

    def prepare(self,packages):
        self.run("""set -eu
test "$(uname -s)" = Linux
test "$(uname -m)" = aarch64
test "$(cat /proc/1/comm)" = systemd
test -z "$(ip route show default)"
test -z "$(ip -6 route show default)"
test -z "$(ip netns list)"
touch /run/ingress-lab-only
mkdir -m 700 /run/ingress-tools
ip netns add ingress-a
ip netns add ingress-b
uname -r
cat /etc/debian_version""")
        if (OUT/"InRelease").exists():
            self.send(OUT/"InRelease","/run/ingress-tools/InRelease")
            self.run("gpgv --keyring /usr/share/keyrings/debian-archive-keyring.gpg /run/ingress-tools/InRelease")
        for file in packages:
            self.send(file,"/run/ingress-tools/"+file.name)
        # Extract files only: do not run package scripts or start a host service.
        self.run("""set -eu
cd /run/ingress-tools
for f in *.deb; do dpkg-deb -x "$f" unpack; done
find unpack -name '*.so.*' -exec cp -a -t /usr/lib/aarch64-linux-gnu/ {} +
find unpack -path "*/sbin/*" -type f '(' -name nft -o -name ipset ')' -exec install -m755 -t /usr/sbin/ {} +
for n in ingress-a ingress-b; do
 ip -n "$n" link set lo up
 ip netns exec "$n" nft add table inet sentinel
 ip netns exec "$n" iptables -N LAB_SENTINEL
 ip netns exec "$n" ip6tables -N LAB_SENTINEL
done
ip netns exec ingress-a nft --version
ip netns exec ingress-a ipset --version
ip netns exec ingress-a iptables --version
ip netns exec ingress-a ip6tables --version""")

    def check(self):
        self.run("""set -eu
for n in ingress-a ingress-b; do
 ip netns exec "$n" sh -ec '
 nft list tables inet | grep -x "table inet sentinel"
 iptables -S LAB_SENTINEL
 ip6tables -S LAB_SENTINEL
 if (nft list tables; iptables -S; ip6tables -S; ipset list -n) | grep -q HXG; then exit 1; fi
 '
done""")


@contextmanager
def guest(panel=None):
    if sys.platform!="darwin" or os.uname().machine!="arm64":
        raise RuntimeError("Requires the dedicated offline macOS ARM64 VM harness")
    packages=list(checked_packages())
    machine=Guest("d06-"+secrets.token_hex(5))
    try:
        publish=["--publish",str(panel)+":19443"] if panel else []
        lab.run(sys.executable,"-B",lab.__file__,"create",machine.name,"--memory","1536",*publish,stdout=sp.DEVNULL)
        machine.prepare(packages)
        yield machine
    finally:
        if (machine.path/"instance.json").exists():
            lab.run(sys.executable,"-B",lab.__file__,"destroy",machine.name,"--force",stdout=sp.DEVNULL)


def build():
    binary=OUT/"backend.test"
    env={**os.environ,"GOOS":"linux","GOARCH":"arm64","CGO_ENABLED":"0","GOMAXPROCS":"2"}
    lab.run("go","test","-p","2","-c","-o",binary,"./internal/ingress",env=env,cwd=ROOT)
    return binary


if __name__=="__main__":
    os.umask(0o077)
    OUT.mkdir(parents=True,exist_ok=True)
    binary=build()
    with guest() as vm:
        vm.send(binary,"/root/verify")
        vm.run("chmod 700 /root/verify; ip netns exec ingress-a env HOPAXIS_LAB_INGRESS=netns-only /root/verify -test.v -test.run '^TestIsolatedIngressBackend$'")
        vm.check()
