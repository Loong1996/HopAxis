#!/usr/bin/env python3
"""Test node grants using fresh private Debian guests only. No target input."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import time

import bbr
import ingress
import journey
import lab


def prepare(vm, run):
    # Install just the verified tools in this disposable VM. Keep job
    # creation and guest networking completely separate from the Mac host.
    if not vm.name.startswith("bbr-") or vm.parent != lab.VMS:
        raise ValueError("temporary guest required")
    run("""test "$(uname -m)" = aarch64
test -z "$(ip route show default)"
test -z "$(ip -6 route show default)"
test ! -e /etc/hopaxis
mkdir -p /root/nettools""")
    for path in ingress.checked_packages():
        run("cat >/root/nettools/" + path.name, input=path.read_bytes())
    run("""cd /root/nettools
for pkg in *.deb; do dpkg-deb -x "$pkg" unpack; done
find unpack -name '*.so.*' -exec cp -a -t /usr/lib/aarch64-linux-gnu/ {} +
find unpack -path '*/sbin/*' -type f '(' -name nft -o -name ipset ')' -exec install -m755 -t /usr/sbin/ {} +
nft add table inet lab_sentinel
iptables -N LAB_SENTINEL
ip netns add client
ip netns add echo
for side in client echo;do ip -n $side link set lo up;done
ip link add guest0 type veth peer name test0 netns client
ip link add guest1 type veth peer name test1 netns echo
ip addr add 198.18.1.1/24 dev guest0
ip addr add 198.18.2.1/24 dev guest1
ip link set guest0 up
ip link set guest1 up
ip -n client addr add 198.18.1.2/24 dev test0
ip -n echo addr add 198.18.2.2/24 dev test1
ip -n client link set test0 up
ip -n echo link set test1 up
sysctl -qw net.ipv4.ip_forward=1
iptables -I FORWARD 1 -i guest0 -o guest1 -j ACCEPT
iptables -I FORWARD 1 -i guest1 -o guest0 -j ACCEPT
systemd-run -q --unit=lab-tcp ip netns exec echo socat tcp-listen:22244,reuseaddr,fork exec:/bin/cat
systemd-run -q --unit=lab-udp ip netns exec echo socat udp-recvfrom:22244,reuseaddr,fork exec:/bin/cat
""")


def echo(run, expect=True):
    script = """import socket
for kind in (socket.SOCK_STREAM, socket.SOCK_DGRAM):
    with socket.socket(socket.AF_INET,kind) as s:
        s.settimeout(2)
        try:
            s.connect(('198.18.1.1',23000))
            s.sendall(b'only-in-test-lab')
            ok = s.recv(256) == b'only-in-test-lab'
        except OSError:
            ok = False
        assert ok is %s, (kind, ok)
""" % expect
    run("ip netns exec client python3 -", input=script.encode())


def apply(panel, mode, driver):
    catalog = dict(nodes=[dict(id=mode, address="198.18.1.1", bind="198.18.1.1", pool="23000")])
    if driver:
        catalog.update(templates=[dict(id="trial", driver=driver, protocol="both", allow=["198.18.1.2/32"],
                                       paths=[dict(entry=mode)], meter=True)],
                       services=[dict(id="network", template_id="trial", port=23000, target="198.18.2.2:22244")])
    rev = panel.api("state")["revision"]
    plan = panel.api("plans", dict(revision=rev, catalog=catalog))
    job = panel.api("plans/"+plan["id"]+"/apply", {})["job"]
    def finished():
        result = panel.api("jobs/"+job["id"])
        if result["status"] == "failed":
            raise AssertionError(result.get("error", result["status"]))
        return result["status"] == "succeeded"
    journey.wait(finished, "no deployment receipt", timeout=42)


def region(panel, mode, run):
    body = (journey.REPO/"internal/plugins/catalog/ingress.json").read_bytes()
    target = dict(id="regional-ingress", source="hopaxis-store", sha256=hashlib.sha256(body).hexdigest())
    panel.api("plugins/sources", dict(manifest=body.decode(), source=target["source"], sha256=target["sha256"]))
    panel.api("plugins/manage", dict(target, operation="install"))
    trust = panel.api("plugins/permissions", target)
    panel.api("plugins/permissions/change", dict(target, action="ingress.manage", node=mode,
              revision=trust["revision"], allow=True, confirm=True))
    trust = panel.api("plugins/permissions", target)
    def status():
        view = panel.api("plugins/ingress/status", target)
        node = view["nodes"][0]
        if node.get("error"):
            raise AssertionError(node["error"])
        return view, node
    for backend in ["nft","iptables"]:
        for op in ["set","clear"]:
            view, entry = status()
            req = dict(node=mode, revision=entry["revision"], operation=op)
            if op == "set":
                req["policy"] = dict(backend=backend,sha256=view["data"]["sha256"],add=["198.18.1.3/32"],
                    rules=[dict(rule,mode="filter") for rule in entry["choices"]])
            prev = panel.api("plugins/ingress/preview",dict(target,revision=trust["revision"],requests=[req]))
            panel.api("plugins/ingress/apply",dict(review=prev["review"],confirm=True))
            journey.wait(lambda: not status()[1].get("pending"),"policy receipt",timeout=35)
            echo(run,op=="clear")
        print("PASS",mode,backend,"controlled ingress and release",flush=True)


def verify(panel, pin, binary, mode, drivers, tools):
    with bbr.guest(panel,pin,binary,mode,drivers,prepare=prepare,tools=tools) as (run,_,_,_):
        features = panel.api("onboarding/"+mode)["drivers"]
        for feature in ["node-auth-v1-"+"1"*15,"ingress-nft-v1","ingress-iptables-v1","support-pack-v1","wg-managed-v1",
                        "nftables","iptables","nftables-managed","iptables-managed","management-relay-front-v1"]:
            journey.require(feature in features,(feature,features))
        engines = ["nftables","iptables","nftables-managed","iptables-managed","native"]
        if tools:
            for name in ("nginx","forwardxwg-v1","nginx-stream-v1"):
                journey.require(name in features,(name,features))
            engines.insert(0,"nginx")
        sentinel = """nft list table inet lab_sentinel >/dev/null
iptables -S LAB_SENTINEL >/dev/null
if (nft list tables; iptables -S; iptables -t nat -S; iptables -t mangle -S) | grep -Eq 'hopaxis_|HXG|HA[0-9a-f]{20}';then exit 5;fi"""
        run(sentinel)
        for engine in engines:
            apply(panel, mode, engine)
            echo(run)
            print("PASS",mode,engine,"TCP and UDP",flush=True)
            if engine=="nftables":
                service = "hopaxis-bbr" if mode=="native" else "hopaxis-bbr-docker"
                run("systemctl restart "+service)
                journey.wait(lambda: run("nft list tables | grep hopaxis_ || true").strip(),
                             "host service did not restore the signed rules", timeout=45)
                echo(run)
                print("PASS",mode,"host service restart with signed re-attach",flush=True)
                run("systemctl restart hopaxis-node" if mode=="native" else "docker restart -t 5 hopaxis-node")
                first=panel.api("onboarding/"+mode)
                journey.wait(lambda: panel.api("onboarding/"+mode)["last_seen"]>first["last_seen"],
                             "fresh heartbeat after node restart",timeout=40)
                echo(run)
                state=next(n for n in panel.api("state")["nodes"] if n["id"]==mode)
                journey.require(not state.get("diverged") and not state.get("error"),state.get("error"))
                print("PASS",mode,"persisted signed rules after node restart",flush=True)
            if engine=="native":
                region(panel,mode,run)
            apply(panel,mode,None)
            run(sentinel)
        print("PASS",mode,"owned rules removed, unrelated tables retained",flush=True)


def disabled(panel, pin, binary, mode, drivers, tools):
    grants = {"HOPAXIS_ALLOW_"+key:"0" for key in (
        "KERNELS","SUPPORT","STREAM","UPDATES","MANAGEMENT_RELAYS","MANAGED_WG","FORWARDXWG",
        "MIMIC","INGRESS","BBR","BBR_PERSIST")}
    grants.update(HOPAXIS_ENABLE_NFT="0",HOPAXIS_ENABLE_IPTABLES="0")
    with bbr.guest(panel,pin,binary,mode,drivers,prepare=prepare,tools=tools,
                   version="v2.5.0",grants=grants) as (run,_,_,_):
        forbidden = {"ingress-v1","support-pack-v1","wg-managed-v1","nginx-stream-v1",
            "updates-v1","docker-updates-v1","nftables","iptables","nftables-managed",
            "iptables-managed","management-relay-front-v1","bbr-write-v1","forwardxwg-v1","mimic-0.7.1"}
        for step in ("initial","restart"):
            if step=="restart":
                first=panel.api("onboarding/"+mode)
                run("systemctl restart hopaxis-node" if mode=="native" else "docker restart -t 5 hopaxis-node")
                def restarted():
                    item=panel.api("onboarding/"+mode)
                    return item["last_seen"]>first["last_seen"] and item["online"] and item["node_key"]==first["node_key"]
                journey.wait(restarted,"restart",timeout=30)
            flags=panel.api("onboarding/"+mode)["drivers"]
            journey.require("node-auth-v1-"+"0"*15 in flags and not forbidden.intersection(flags),flags)
            run("test ! -e /etc/systemd/system/hopaxis-update-hopaxis-node-node.service")
            if step=="initial":
                apply(panel,mode,"native")
            echo(run)
            if step=="restart":
                apply(panel,mode,None)
                apply(panel,mode,"native")
                echo(run)
                apply(panel,mode,None)
            print("PASS",mode,step,"all node permissions disabled, basic TCP and UDP retained",flush=True)


def main():
    cli=argparse.ArgumentParser(description=__doc__)
    cli.add_argument("--mode",choices=("native","docker","compose"),required=True)
    cli.add_argument("--drivers",type=Path)
    cli.add_argument("--tools",type=Path)
    cli.add_argument("--disabled",action="store_true",help="Verify all opt-outs and restart in a fresh guest")
    args=cli.parse_args()
    if args.mode!="native" and args.drivers is None:
        cli.error("Docker requires --drivers")
    lab.ROOT.mkdir(parents=True,exist_ok=True)
    with tempfile.TemporaryDirectory(dir=lab.ROOT) as tmp:
        work=Path(tmp)
        (work/"public").mkdir()
        binary=work/"hopaxis-linux-arm64"
        version="v2.5.0" if args.disabled else "dev"
        for out,target in [(binary,dict(GOOS="linux",GOARCH="arm64")),(work/"ctl",{})]:
            subprocess.run(["go","build","-p","2","-trimpath","-mod=readonly","-ldflags=-s -w -X main.version="+version,
                            "-o",out,"./cmd/hopaxis"],env=dict(os.environ,GOPROXY="off",CGO_ENABLED="0",**target),
                            cwd=journey.REPO,check=True)
        pin=journey.certificates(work)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1",0))
            port=sock.getsockname()[1]
        with journey.controller(work/"ctl",work,port,work/"public",pin) as pw:
            panel=bbr.Panel(port,work/"ca.crt",pw,[args.mode])
            (disabled if args.disabled else verify)(panel,pin,binary,args.mode,args.drivers,args.tools)


if __name__=="__main__":
    main()
