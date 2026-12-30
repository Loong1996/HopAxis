#!/usr/bin/env python3
"""Exercise customer literal-only destinations over operator-managed carriers.

Requires local, matching Linux Docker images, a HopAxis build and an authorized
FXP 2.2.126 binary. The secondary container shares only the isolated fixture's
network namespace, never its filesystem or the host network.
"""
import argparse
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import socket
import subprocess as sp
import tempfile

import test_selfservice_next as lab


@contextmanager
def carriers(ctl, args, report):
    digest = hashlib.sha256(args.fxp.read_bytes()).hexdigest()
    if digest not in {
        "65b00a52a62df1689c1cb69e5828fc5c003c668aa33818babff48f4e17efcca9",
        "ae7e11b102e41d37178bb6be95a4c3dbb8eea097825c970ca96e370789aef961",
        "03b13cb9cb921a2db3e80a5131571f18b26042365a16f2540b334a6ab9e92116",
        "1f9a7e658b0d54f3e119b046e32afff90e20cf7fa4879c544c8d157583e3740a",
    }:
        raise ValueError("FXP 2.2.126 digest mismatch")
    image = lab.docker("image", "inspect", "nginx:stable-alpine", "--format", "{{.Id}}")
    report.update(fxp_sha256=digest, image=image)
    for path in [args.binary, args.fxp]:
        if not path.is_file() or any(c in str(path) for c in ',\n\r"'):
            raise ValueError("invalid mount")
    mounts = []
    if args.drivers:
        for name, hashes in [
            ("realm", {"386f1f3845d3ccf07541b00fcf7e9ba51209666134265ef49cf63dc1896e7326",
                       "6a1733bfc51e3d19743757ca08f4c81f36afe7972eab0607bef264fc99064208"}),
            ("gost", {"54e51ce27ade96e6908d4b5e013bee07721f8a2c5fb31c8a14c038162f17d69c",
                      "a60f87707d679d154fad93d05313284baf3dea71fdb9ec18afecaac35db946dd"}),
        ]:
            path = args.drivers.resolve() / name
            if path.is_symlink() or not path.is_file() or any(c in str(path) for c in ',\n\r"'):
                raise ValueError("invalid " + name + " mount")
            report[name + "_sha256"] = hashlib.sha256(path.read_bytes()).hexdigest()
            if report[name + "_sha256"] not in hashes:
                raise ValueError("use the verified public v2.2.0 " + name + " driver")
            mounts.extend(["--mount", f"type=bind,source={path},target=/{name},readonly",
                           "--env", f"HOPAXIS_{name.upper()}=/{name}"])
    instance = lab.docker(
        "run", "--pull=never", "--network=container:" + ctl, "--read-only", "--cap-drop=ALL",
        "--security-opt=no-new-privileges", "--user=65534:65534", "--log-driver=none",
        "--tmpfs", "/tmp:rw,nosuid,nodev,noexec,size=192m,mode=1777", "--memory=1g",
        "--pids-limit=280", "--env", "GOMAXPROCS=2", "--env", "HOPAXIS_ALLOW_STREAM=1",
        "--env", "HOPAXIS_NGINX=/usr/sbin/nginx", "--env", "HOPAXIS_FXP=/fxp",
        "--env", "HOPAXIS_FXP_SHA256=" + digest, "--env", "HOPAXIS_FXP_TRUSTED_PEERS=yes",
        "--mount", f"type=bind,source={args.fxp},target=/fxp,readonly",
        "--mount", f"type=bind,source={args.binary},target=/hopaxis,readonly",
        *mounts, "-d", "--entrypoint", "/bin/sh", image, "-ec", "sleep 900")
    try:
        routes = lab.docker("exec", instance, "cat", "/proc/net/route")
        assert not any(line.split()[1] == "00000000" for line in routes.splitlines()[1:])
        routes6 = lab.docker("exec", instance, "cat", "/proc/net/ipv6_route")
        assert not any(line.startswith("0"*32 + " 00") and line.split()[-1] != "lo"
                       for line in routes6.splitlines())
        assert lab.docker("exec", instance, "id", "-u") == "65534"
        yield instance
    finally:
        lab.docker("rm", "-f", instance)


def stream_certificate(work):
    """Generate a one-use private CA and a DNS-only leaf for the isolated Stream endpoints."""
    with tempfile.TemporaryDirectory(dir=work) as folder:
        root = Path(folder)

        def openssl(*params):
            sp.run(["openssl", *params], cwd=root, check=True, capture_output=True, timeout=15)

        openssl("req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                "-subj", "/CN=Local CA", "-keyout", "ca.key", "-out", "ca.crt",
                "-addext", "basicConstraints=critical,CA:TRUE")
        openssl("req", "-newkey", "rsa:2048", "-nodes", "-subj", "/CN=stream.test",
                "-keyout", "leaf.key", "-out", "leaf.csr")
        (root / "leaf.conf").write_text("subjectAltName=DNS:stream.test\nbasicConstraints=CA:FALSE\n")
        openssl("x509", "-req", "-in", "leaf.csr", "-out", "leaf.crt", "-days", "1",
                "-CA", "ca.crt", "-CAkey", "ca.key", "-CAcreateserial", "-extfile", "leaf.conf")
        chain = (root / "leaf.crt").read_text() + (root / "ca.crt").read_text()
        return dict(sni="stream.test", certificate=chain, key=(root / "leaf.key").read_text())


def provision(admin, box, args):
    nodes = []
    for i, name in enumerate(("entry", "first", "second", "west", "east")):
        ip = "127.0.0." + str(i + 1)
        nodes.append(dict(id=name, address=ip, bind=ip, egress_ip="127.0.0.1",
                          pool=f"{20001+i*100}-{20099+i*100}"))

    def apply(templates):
        rev = admin("state")["revision"]
        plan = admin("plans", dict(revision=rev, catalog=dict(nodes=nodes, templates=templates)))
        assert admin("plans/" + plan["id"] + "/apply", {})["job"]["status"] == "succeeded"

    apply([])
    for row in nodes:
        name = row["id"]
        cred = admin("nodes/" + name + "/enroll", {})
        token_file = "/tmp/" + name + ".token"
        lab.docker("exec", "-i", box, "/bin/sh", "-c", 'umask 077; cat > "$1"', "join", token_file,
                   stdin=cred["token"].encode())
        lab.docker("exec", "-d", box, "/hopaxis", "node", "--data", "/tmp/" + name, "--id", name,
                   "--controller", "https://127.0.0.1:9810", "--token-file", token_file,
                   "--fingerprint", cred["fingerprint"])
    lab.wait(lambda: sum(n["online"] for n in admin("state")["nodes"]) == 5, "5 mTLS Nodes")
    profile = admin("streams", dict(action="save", name="Stream", version=0, confirm=True,
                                   entries=["entry"], exits=["west", "east"], protocol="both"))
    templates = []
    for driver in ("fxp-v1", "fxp-v3", "fxp-v2udp", "nginx"):
        hops = ["west"]
        extra = {}
        if driver in ("fxp-v2udp", "nginx"):
            hops = ["first", "second"] if driver == "fxp-v2udp" else []
            extra["policy"] = dict(strategy="ip_hash", exits=["west", "east"])
        if driver == "nginx":
            extra["stream_profile"] = profile["id"]
        templates.append(dict(id=driver, name="Test " + driver, driver=driver, protocol="both",
                              allow=["127.0.0.1"], meter=True, paths=[dict(entry="entry", hops=hops)],
                              **extra))
    secure = admin("streams", dict(action="save", name="Stream TLS", version=1, confirm=True,
                                  entries=["entry"], exits=["west", "east"], protocol="both",
                                  **stream_certificate(args.work)))
    assert secure["sha256"] and "PRIVATE KEY" not in json.dumps(secure)
    templates.append(dict(templates[-1], id="stream-tls", name="Stream TLS", stream_profile=secure["id"]))
    for label, driver, hops in [("direct", "native", []), ("managed", "gost", ["first", "west"]),
                                ("reverse", "gost", []), ("nginx-direct", "nginx", []),
                                *([("realm", "realm", []), ("gost", "gost", [])] if args.drivers else [])]:
        tpl = dict(id=label, name="Test " + label, driver=driver, protocol="both", allow=["127.0.0.1"],
                   meter=True, paths=[dict(entry="entry", hops=hops)])
        if label == "reverse":
            tpl["policy"] = dict(strategy="reverse", exits=["west"])
        templates.append(tpl)
    apply(templates)
    return templates


def exercise(args, report):
    with lab.isolated(args) as (ctl, block, admin, client, _, _), carriers(ctl, args, report) as box:
        templates = provision(admin, box, args)
        credentials = dict(email="owner@carriers.test", password=secrets.token_urlsafe(20))
        account = admin("commerce/accounts", credentials)["id"]
        portal = client()
        portal("portal/login", credentials)
        path = "portal/selfservice"

        def command(op, **fields):
            cur = portal(path)
            return dict(account=account, action=op, revision=cur["revision"], version=cur["version"], **fields)

        grant = dict(destination_mode="custom", manual=True, auto=True, first=20001, last=20099,
                     protocols=["both", "udp", "tcp"], limit=6, allow_proxy=True, target_ports="443,8443", address_mode="allow",
                     addresses=[block + "3", block + "4"],
                     templates=[dict(id=t["id"], label=t["id"]) for t in templates])
        admin("selfservice", command("grant", grant=grant))

        def ready():
            row = portal(path)
            if row["status"] == "failed":
                raise AssertionError(admin("state")["jobs"][0].get("error", "deployment failed")[:160])
            return row if row["status"] == "succeeded" else None

        def act(op, want=200, **fields):
            resp = portal(path, command(op, key=secrets.token_hex(16), **fields), want=want)
            if want == 200:
                lab.wait(ready, "customer job acknowledgement", 65)
            return resp.get("id")

        def header(port, version, label):
            nonce = secrets.token_hex(16)
            reply = lab.docker("exec", ctl, "node", "-e", lab.TRAFFIC, str(port), "tcp", nonce)
            dest, remote, prefix, observed = reply.split(":")
            assert (dest, remote, observed) == ("B", "443", nonce)
            raw = bytes.fromhex(prefix)
            if version == "v1":
                assert re.fullmatch(rb"PROXY TCP4 127\.0\.0\.1 127\.0\.0\.1 [0-9]+ " +
                                    str(port).encode() + b"\r\n", raw)
            elif version == "v2":
                assert len(raw) == 28 and raw.startswith(b"\r\n\r\n\0\r\nQUIT\n\x21\x11\x00\x0c")
                assert socket.inet_ntoa(raw[16:20]) == socket.inet_ntoa(raw[20:24]) == "127.0.0.1"
                assert int.from_bytes(raw[26:28], "big") == port
            else:
                assert not raw
            report["headers"].append(dict(driver=label, mode=version, source_verified=True))

        def confirmed(port, proto, label, driver):
            if driver != "reverse":
                return lab.echo(ctl, port, proto, label)

            def linked():
                try:
                    return lab.echo(ctl, port, proto, label)
                except AssertionError as err:
                    if "Docker exec returned" not in str(err):
                        raise
            return lab.wait(linked, "reverse connector", 25)

        for i, tpl in enumerate(templates):
            driver = tpl["id"]
            print("PROBE", driver, flush=True)
            port = 20001 + i
            visible = portal(path)["grant"]["templates"]
            ref = next(t["id"] for t in visible if t["label"] == driver)
            base = dict(name="Via " + driver, port=port, protocol="both",
                        template=ref, destination_mode="custom", target_port=8443)
            item = act("create", target_host=block + "3", **base)
            for proto in ("tcp", "udp"):
                report["events"].append(dict(confirmed(port, proto, "A:8443", driver), driver=driver))
            before = admin("state")["revision"]
            act("update", want=422, id=item, target_host="customer.test", **base)
            assert admin("state")["revision"] == before
            act("update", id=item, target_host=block + "4", **dict(base, target_port=443))
            for proto in ("tcp", "udp"):
                report["events"].append(dict(confirmed(port, proto, "B:443", driver), driver=driver))
            print("PASS", driver, "A:8443 to B:443, unchanged entry, TCP+UDP, DNS refused", flush=True)
            single = dict(base, id=item, target_host=block + "4", target_port=443, protocol="udp")
            act("update", want=403, proxy="v1", **single)
            act("update", **single)
            confirmed(port, "udp", "B:443", driver)
            for mode in ("off", "v2", "v1", "inherit"):
                act("update", proxy=mode, **dict(single, protocol="tcp"))
                header(port, mode, driver)
                current = portal(path)
                assert "PRIVATE KEY" not in json.dumps(current) and "BEGIN CERTIFICATE" not in json.dumps(current)
                assert current["rules"][0]["proxy_effective"] == ("off" if mode == "inherit" else mode)
            print("PASS", driver, "UDP only, header off, v2, v1 and inherit", flush=True)
            act("delete", id=item)
            assert not portal(path).get("rules") and not admin("state")["plan"].get("listeners")
        assert len(report["events"]) == len(report["headers"]) == 4 * len(templates)
        report["passed"] = True


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("requires Python assertions")
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--fxp", type=Path, required=True)
    parser.add_argument("--drivers", type=Path, help="extracted matching v2.2.0 Realm and GOST")
    parser.add_argument("--work", type=Path, default=lab.ROOT / "bin/next-release/self-carriers")
    args = parser.parse_args()
    args.binary, args.fxp = args.binary.resolve(), args.fxp.resolve()
    args.work.mkdir(parents=True, exist_ok=True)
    report = dict(passed=False, events=[], headers=[], binary=hashlib.sha256(args.binary.read_bytes()).hexdigest())
    exercise(args, report)
    (args.work / "results.json").write_text(json.dumps(report, indent=2) + "\n")
