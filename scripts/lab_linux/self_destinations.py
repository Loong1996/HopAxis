#!/usr/bin/env python3
"""Verify self-service IPv4 for socat and kernel NAT in an offline Debian VM.

Only the disposable Apple Virtualization guest runs network tools. The two
private namespaces have no default route. One veth carries local test data.
The application receives the same grant, enrollment and job requests as a
real panel. No global host settings or services are used.
"""
import argparse
import hashlib
import inspect
import json
import os
from pathlib import Path
import sys

import ingress

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts"))
import test_selfservice_next as client


NETWORK = """set -eu
test -f /run/ingress-lab-only
test -z "$(ip route show default)"
chmod 700 /root/hopaxis
install -m 755 /root/hopaxis /tmp/hopaxis-test
ip -n ingress-a link add front type veth peer name client netns ingress-b
ip -n ingress-a addr add 198.18.0.1/30 dev front
ip -n ingress-b addr add 198.18.0.2/30 dev client
ip -n ingress-a link set front up
ip -n ingress-b link set client up
for addr in 45.244.189.3 45.244.189.4; do
 ip -n ingress-b addr add "$addr"/32 dev lo
 ip -n ingress-a route add "$addr"/32 via 198.18.0.2
done
for n in ingress-a ingress-b; do
 test -z "$(ip -n "$n" route show default)"
 test -z "$(ip -n "$n" -6 route show default)"
done
ip netns exec ingress-a sysctl -qw net.ipv4.ip_forward=1
ip -n ingress-a addr add 198.18.0.5/32 dev front
ip -n ingress-a addr add 198.18.0.6/32 dev front
ip -n ingress-b route add 198.18.0.4/30 via 198.18.0.1
# Independent upstream translations in the private VM, outside the managed
# tables. Tests must not succeed by connecting directly to the local port.
ip netns exec ingress-a nft -f - <<'END_NAT'
add table ip lab_uplink
add chain ip lab_uplink translate { type nat hook prerouting priority -110; policy accept; }
add rule ip lab_uplink translate ip daddr 198.18.0.5 tcp dport 20018 counter dnat to 198.18.0.5:20003
add rule ip lab_uplink translate ip daddr 198.18.0.6 tcp dport 20019 counter dnat to 198.18.0.6:20003
add rule ip lab_uplink translate ip daddr 198.18.0.5 udp dport 20018 counter dnat to 198.18.0.5:20003
add rule ip lab_uplink translate ip daddr 198.18.0.6 udp dport 20019 counter dnat to 198.18.0.6:20003
END_NAT
systemd-run --quiet --unit=isolated-echo ip netns exec ingress-b /usr/bin/python3 /root/echo.py
systemd-run --quiet --unit=isolated-controller ip netns exec ingress-a /root/hopaxis controller \
 --data /root/ctl --profile full --listen 127.0.0.1:9810 --advertise https://127.0.0.1:9810
timeout 15 bash -c 'until test -s /root/ctl/admin-password && test -s /root/ctl/controller-ca.pem && test -e /run/echo-ready; do sleep .2; done'
"""

ECHO = r"""
import socketserver, threading
from pathlib import Path
class Reply(socketserver.BaseRequestHandler):
    def handle(self):
        prefix = self.server.marker
        if isinstance(self.request, tuple):
            body, sock = self.request
            sock.sendto(prefix + body, self.client_address)
        else:
            f = self.request.makefile("rb")
            start = f.read(12)
            if start.startswith(b'PROXY TCP4 '):
                start += f.readline(128) + f.read(128)
            elif start == b"\r\n\r\n\0\r\nQUIT\n":
                start += f.read(16) + f.read(128)
            else:
                start += f.read(116)
            self.request.sendall(prefix + start)
for host, port, label in (("45.244.189.3",8443,"A:8443/"), ("45.244.189.4",443,"B:443/")):
    for base in (socketserver.ThreadingTCPServer, socketserver.ThreadingUDPServer):
        service = base((host,port), Reply)
        service.marker = label.encode()
        threading.Thread(target=service.serve_forever,daemon=True).start()
Path("/run/echo-ready").touch()
threading.Event().wait()
"""

EVALUATE = r"""
import socket, sys, os
request = b"DATA" + os.urandom(124)
expected = sys.argv[3].encode() + request
tcp = sys.argv[1] == 'tcp'
with socket.socket(socket.AF_INET, socket.SOCK_STREAM if tcp else socket.SOCK_DGRAM) as s:
    s.settimeout(3)
    try:
        s.connect((sys.argv[5] if len(sys.argv) == 6 else "198.18.0.1",int(sys.argv[2])))
        if len(sys.argv) == 5:
            src, sport = s.getsockname()
            dst, dport = s.getpeername()
            if sys.argv[4] == 'v1':
                header = f"PROXY TCP4 {src} {dst} {sport} {dport}\r\n".encode()
            elif sys.argv[4] == 'v2':
                header = (b"\r\n\r\n\0\r\nQUIT\n\x21\x11\x00\x0c" + socket.inet_aton(src) +
                          socket.inet_aton(dst) + sport.to_bytes(2,"big") + dport.to_bytes(2,"big"))
            else:
                header = b""
            expected = sys.argv[3].encode() + header + request
        s.sendall(request)
        data = s.makefile("rb").read(len(expected)) if tcp else s.recv(4096)
    except (TimeoutError, ConnectionRefusedError):
        data = b''
    if sys.argv[3] == 'closed':
        assert not data
    else:
        assert data == expected
"""


def exercise_nat(admin, call, command, act, first_node, templates):
    # Keep both customer-facing Nodes unprivileged. Neither receives a
    # kernel-management capability or runs the translation commands.
    aliases = [("front-a", "198.18.0.5", 20018), ("front-b", "198.18.0.6", 20019)]
    nodes = [dict(id=name, address=addr, bind=addr, pool="20000-20029", excluded=[20000+i],
                  nat=[dict(port=20002, external=20031), dict(port=20003, external=port)])
             for i, (name, addr, port) in enumerate(aliases)]
    pair = dict(id="pair", name="Pair", driver="native", protocol="both", meter=True,
                allow=["198.18.0.2"], paths=[dict(entry=n["id"]) for n in nodes])
    catalog = dict(nodes=[first_node] + nodes, templates=templates + [pair])
    plan = admin("plans", dict(revision=admin("state")["revision"], catalog=catalog))
    assert admin("plans/" + plan["id"] + "/apply", {})["job"]["status"] == "succeeded"
    procs = []
    try:
        for name, _, _ in aliases:
            token = admin("nodes/" + name + "/enroll", {})
            root = Path("/tmp") / name
            root.mkdir(mode=0o700)
            secret = root / "credential"
            secret.write_text(token["token"])
            for path in (secret, root):
                os.chown(path, 65534, 65534)
            procs.append(sp.Popen(["/usr/bin/setpriv", "--reuid=65534", "--regid=65534", "--clear-groups",
                                   "--no-new-privs", "/tmp/hopaxis-test", "node", "--id", name,
                                   "--data", str(root / "data"), "--controller", "https://127.0.0.1:9810",
                                   "--fingerprint", token["fingerprint"], "--token-file", str(secret)],
                                  stdout=sp.DEVNULL))
        wait(lambda: sum(row["online"] for row in admin("state")["nodes"]) == 3, "NAT entries ready")
        grant = dict(destination_mode="custom", manual=True, auto=True, first=20000, last=20029,
                     protocols=["both"], limit=1, target_ports="443,8443", address_mode="allow",
                     addresses=["45.244.189.3", "45.244.189.4"], templates=[dict(id="pair", label="Pair")])
        admin("selfservice", command("grant", grant=grant))
        path = "portal/selfservice"
        opt, = call(path)["grant"]["templates"]
        fields = dict(name="Pair", template=opt["id"], protocol="both", destination_mode="custom")
        rule = act("create", port=0, auto=True, target_host="45.244.189.3", target_port=8443, **fields)
        endpoints = [f"{addr}:{port}" for _, addr, port in aliases]
        seen = []
        for label in ("A:8443/", "B:443/"):
            if label == "B:443/":
                act("update", id=rule, port=20003, target_host="45.244.189.4", target_port=443, **fields)
            row, = call(path)["rules"]
            assert row["id"] == rule and row["port"] == 20003 and sorted(row["endpoints"]) == endpoints
            for _, addr, port in aliases:
                for proto in ("tcp", "udp"):
                    sp.run(["ip", "netns", "exec", "ingress-b", "python3", "-c", EVALUATE,
                            proto, str(port), label, "-", addr], check=True, timeout=10)
                    seen.append([addr, port, proto, label])
        act("delete", id=rule)
        assert not call(path).get("rules")
        counters = json.loads(sp.check_output(["nft", "-j", "list", "table", "ip", "lab_uplink"]))
        hits = [expr["counter"]["packets"] for row in counters["nftables"]
                for expr in row.get("rule", {}).get("expr", []) if "counter" in expr]
        assert len(hits) == 4 and min(hits) >= 2, hits
        return dict(selected=20003, endpoints=endpoints, echoes=seen, translations=hits)
    finally:
        for proc in procs:
            proc.terminate()
            proc.wait(timeout=15)


def exercise():
    os.umask(0o077)
    assert Path("/run/ingress-lab-only").is_file()
    assert sp.check_output(["ip", "netns", "identify"]).strip() == b"ingress-a"
    assert not sp.check_output(["ip", "route", "show", "default"])
    base = Path("/root/ctl")
    pem = (base / "controller-ca.pem").read_text()
    admin = API(9810, pem).call
    admin("login", {"password": (base / "admin-password").read_text().strip()})
    drivers = ["socat", "nftables", "iptables"]
    node = dict(id="edge", address="198.18.0.1", bind="198.18.0.1", pool="22000-22020")
    templates = [dict(id=d, name="via " + d, driver=d, protocol="tcp" if d == "socat" else "both",
                      meter=True, paths=[dict(entry=node["id"])], allow=["198.18.0.2"]) for d in drivers]
    plan = admin("plans", dict(revision=admin("state")["revision"], catalog=dict(nodes=[node], templates=templates)))
    assert admin("plans/" + plan["id"] + "/apply", {})["job"]["status"] == "succeeded"
    enroll = admin("nodes/edge/enroll", {})
    token = Path("/root/enroll")
    token.write_text(enroll["token"])
    proc = sp.Popen(["/root/hopaxis", "node", "--id", "edge", "--data", "/root/node",
                     "--controller", "https://127.0.0.1:9810", "--fingerprint", enroll["fingerprint"],
                     "--token-file", str(token), "--enable-iptables", "--enable-nft"], stdout=sp.DEVNULL)
    try:
        ready = wait(lambda: admin("state")["nodes"][0]["online"], "mTLS node ready")
        assert ready
        features = admin("state")["nodes"][0]["drivers"]
        assert not set(drivers + ["ipt-meter-v1", "nft-meter-v1"]).difference(features), features
        config = admin("management-traffic")["config"]
        admin("management-traffic", dict(action="override", revision=config["revision"],
                                         nodes=["edge"], policy=dict(mode="realtime")))
        f = dict(email="lab@destinations.test", password=secrets.token_urlsafe(20))
        account = admin("commerce/accounts", f)["id"]
        call = API(9810, pem).call
        call("portal/login", f)
        path = "portal/selfservice"

        def command(action, **fields):
            st = call(path)
            return dict(action=action, revision=st["revision"], version=st["version"], account=account, **fields)

        grant = dict(destination_mode="custom", manual=True, auto=True, first=22001, last=22020,
                     protocols=["both", "tcp"], limit=6, target_ports="443,8443", address_mode="allow",
                     addresses=["45.244.189.3", "45.244.189.4"], templates=[dict(id=d, label=d) for d in drivers])
        for extra in (dict(expires_at="2099-01-01T00:00:00Z"), dict(domains=["customer.test"]), dict(allow_proxy=True)):
            admin("selfservice", command("grant", grant=dict(grant, **extra)), 422)
        admin("selfservice", command("grant", grant=grant))

        def done():
            state = call(path)["status"]
            if state == "failed":
                raise AssertionError(admin("state")["jobs"][0]["error"][:150])
            return state == "succeeded"

        def act(op, **v):
            result = call(path, command(op, key=secrets.token_hex(12), **v))
            wait(done, "customer job", 50)
            return result.get("id")

        events, readings = [], []
        for i, tpl in enumerate(templates):
            d, port = tpl["driver"], 22001 + i
            ref = next(t["id"] for t in call(path)["grant"]["templates"] if t["label"] == d)
            base_rule = dict(template=ref, name="Customer " + str(port), port=port,
                             protocol=tpl["protocol"], destination_mode="custom")

            def probe(label):
                for proto in (["tcp"] if d == "socat" else ["tcp", "udp"]):
                    sp.run(["ip", "netns", "exec", "ingress-b", "python3", "-c", EVALUATE,
                            proto, str(port), label], check=True, timeout=10)
                    events.append(dict(driver=d, entry=port, proto=proto, expected=label, matched=True))

            rule = act("create", target_host="45.244.189.3", target_port=8443, **base_rule)
            def increased(prev):
                view = call(path)["rules"][0]
                assert view["id"] == rule and view["port"] == port
                usage = view["usage"]
                if usage["rx"] < prev["rx"] + 128 or usage["tx"] < prev["tx"] + 128:
                    return None
                return dict(rx=usage["rx"], tx=usage["tx"])

            probe("A:8443/")
            first = wait(lambda: increased(dict(rx=0, tx=0)), "meter A", 45)
            act("update", id=rule, target_host="45.244.189.4", target_port=443, **base_rule)
            probe("B:443/")
            second = wait(lambda: increased(first), "cumulative meter after target change", 45)
            readings.append(dict(driver=d, first=first, second=second))
            act("delete", id=rule)
            probe("closed")
            assert not call(path).get("rules") and not admin("state")["plan"].get("listeners")
        proxy_grant = dict(grant, templates=[grant["templates"][0]], protocols=["tcp"], allow_proxy=True)
        admin("selfservice", command("grant", grant=proxy_grant))
        opt, = call(path)["grant"]["templates"]
        tcp = dict(name="only TCP", template=opt["id"], port=22008, protocol="tcp",
                   destination_mode="custom", target_host="45.244.189.3", target_port=8443)
        rule = act("create", proxy="v1", **tcp)
        modes = ["v1", "v2", "off", "inherit"]
        for mode in modes:
            if mode != "v1":
                act("update", id=rule, proxy=mode, **tcp)
            sp.run(["ip", "netns", "exec", "ingress-b", "python3", "-c", EVALUATE,
                    "tcp", str(tcp["port"]), "A:8443/", mode], check=True, timeout=10)
        act("delete", id=rule)
        dual_nat = exercise_nat(admin, call, command, act, node, templates)
        print(json.dumps(dict(events=events, dual_nat=dual_nat, readings=readings, unsupported_grants_refused=3, socat_headers=modes,
                              nft_meter_supported="nft-meter-v1" in features)))
    finally:
        proc.terminate()
        proc.wait(timeout=15)


def run(args):
    for name in ingress.PACKAGES:
        if not (ingress.lab.CACHE / name).is_file() and not (ingress.OUT / name).is_file():
            raise RuntimeError("offline package missing " + name)
    guest_script = "\n".join([
        "import http.client, ssl, subprocess as sp, time, json, os, secrets\nfrom pathlib import Path",
        inspect.getsource(client.API), inspect.getsource(client.wait),
        inspect.getsource(exercise_nat), inspect.getsource(exercise),
        "EVALUATE = " + repr(EVALUATE), "exercise()"])
    binary = args.binary.read_bytes()
    digest = hashlib.sha256(binary).hexdigest()
    with ingress.guest() as machine:
        machine.run("umask 077; cat >/root/hopaxis", binary)
        assert machine.run("sha256sum /root/hopaxis", capture=True).decode().split()[0] == digest
        machine.run("umask 077; cat >/root/echo.py", ECHO.encode())
        machine.run(NETWORK)
        report = json.loads(machine.run("ip netns exec ingress-a python3 -", guest_script.encode(),
                                        capture=True, timeout=440))
        machine.check()
        assert len(report["events"]) == 15
    report.update(binary=digest, passed=True, existing_chains_preserved=True)
    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(json.dumps(report, indent=2) + "\n")
    print("PASS socat, nftables, iptables, TCP/UDP, actual retarget and removal in two offline guest namespaces")


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("requires Python assertions")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--out", type=Path, default=ROOT/"bin/next-release/self/linux-self.json")
    run(parser.parse_args())
