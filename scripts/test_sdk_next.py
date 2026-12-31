#!/usr/bin/env python3
"""Drive a disposable TLS controller with two simulated mTLS Nodes. No data-plane sockets."""
import argparse
import base64
from datetime import datetime, timezone
import hashlib
import json
from pathlib import Path
import ssl
import subprocess
import sys
import tempfile
import urllib.request

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "sdk/tests"))
from integration import APIError, Client, controller, local_env
from schema import validator

PINS = dict(primary_ipv4="192.0.2.7", primary_ipv6="2001:db8::7")
ADMIN_DRIVERS = ["plugins-v1", "bbr-write-v1", "bbr-tuning-v1", "self-target-v1",
                 "management-relay-v1", "management-relay-front-v1", "kernels-v1", "power-off-v1",
                 "support-pack-v1", "ingress-v1", "ingress-nft-v1", "ingress-iptables-v1", "ingress-managed-v1",
                 "host-net-v1-" + "e"*32, "node-auth-v1-" + "0"*15,
                 "bbr-host-v1-docker-" + "b"*32, "bbr-kernel-request-v1",
                 "bbr-tuning-v2", "lifecycle-v1", "external-services-v1",
                 "local-address-v1", "source-stats-v1", "source-conntrack-v1",
                 "wg-managed-v1", "forwardxwg-v1", "mimic-0.7.1", "health-probes-v1",
                 "carrier-check-v1", "mimic-needs-module", "forwardxwg-needs-version"]
WG = "gost-wg-tcp-v1"
MODES = {"http": "fxp-v3-http-v1", "ws": "fxp-v3-ws-v1"}


def digest(value):
    return base64.urlsafe_b64encode(hashlib.sha256(value.encode()).digest()).decode().rstrip("=")


class Peer:
    def __init__(self, name, tmp, origin, ca, post):
        token = post(f"nodes/{name}/enroll", {})["token"]
        key, cert = tmp / f"{name}.key", tmp / f"{name}.crt"
        csr = subprocess.check_output([
            "openssl", "req", "-new", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256",
            "-nodes", "-keyout", key, "-subj", f"/CN={name}", "-outform", "DER",
        ], env=local_env())
        request = dict(id=name, token=token, csr=base64.b64encode(csr).decode())
        cert.write_text(post("node/enroll", request)["cert"])
        tls = ssl.create_default_context(cafile=str(ca))
        tls.load_cert_chain(cert, key)
        self.client = urllib.request.build_opener(urllib.request.ProxyHandler({}),
                                                   urllib.request.HTTPSHandler(context=tls))
        self.url = origin + "/api/v2/node/exchange"
        self.drivers = ["fxp-v3", "gost-relay", "gost-carrier-v1", "wireguard-v1", *ADMIN_DRIVERS]
        sample = dict(sampled_at=datetime.now(timezone.utc).isoformat(),
                      addresses=[*PINS.values(), "192.0.2.101", "2001:db8::101"])
        self.status = dict(id=name, drivers=self.drivers, resources=sample)
        self.report = dict(status=self.status)
        self.exchange()

    def exchange(self):
        req = urllib.request.Request(self.url, json.dumps(self.report).encode(), {"Content-Type": "application/json"})
        with self.client.open(req, timeout=5) as res:
            return json.load(res)

    def acknowledge(self, expected, revision):
        target = self.exchange()["target"]
        assert target["revision"] == revision
        item, = target["listeners"]
        if "fxp" in item:
            assert len(item["fxp"].pop("key")) == 64
        # Only the FXP secret may differ. WG-only TCP carries no Relay credentials.
        assert item == expected
        self.report.update(operation=target["operation"], applied=target["generation"])
        self.status["revision"] = revision
        assert "target" not in self.exchange()


def rejected(status, call, reason=""):
    try:
        call()
    except APIError as error:
        assert error.status == status and reason in str(error), error
    else:
        raise AssertionError(f"expected HTTP {status}")


def exercise(binary, tmp):
    with controller(tmp, binary) as (origin, ca, _, request, read, write):
        reader, writer = (Client(origin, token, ca_file=str(ca)) for token in (read, write))
        state = reader.state()
        catalog = state["catalog"]
        catalog["nodes"] = [
            dict(id="edge", address="127.0.0.1", egress_ip="10.77.0.1", pool="18080",
                 nat=[dict(port=18080, external=28080)], **PINS),
            dict(id="exit", address="10.77.0.2", pool="23007"),
        ]
        assert writer.apply(writer.preview(state["revision"], catalog)["id"])["status"] == "succeeded"
        peers = {name: Peer(name, tmp, origin, ca, request) for name in ("edge", "exit")}
        primary = request("state")["nodes"][0]["resources"]["primary"]
        assert primary["ipv4"]["selected"] == PINS["primary_ipv4"]
        assert primary["ipv6"]["selected"] == PINS["primary_ipv6"]

        def snapshot():
            for client, token in ((reader, read), (writer, write)):
                # Validate the original JSON first so the client's filters cannot mask server leaks.
                raw = request("state", bearer=token)
                validator("State").validate(raw)
                assert raw == client.state()
                assert PINS.items() <= raw["catalog"]["nodes"][0].items()
                for node in raw["nodes"]:
                    assert node["drivers"] == [d for d in peers[node["id"]].drivers if d not in ADMIN_DRIVERS]
            return raw

        state = snapshot()
        catalog = state["catalog"]
        template = dict(id="t", name="sdk", driver="fxp-v3", protocol="both", allow=["127.0.0.1"],
                        meter=False, transit_meter=False, paths=[dict(entry="edge", hops=["exit"], mapping="")])
        catalog["templates"] = [template]
        catalog["services"] = [dict(id="line", template_id="t", port=18080, target="127.0.0.1:1234")]

        def deploy(preview, mode):
            validator("Preview").validate(preview)
            listeners = {l["node_id"]: l for l in preview["plan"]["listeners"]}
            assert set(listeners) == set(peers)
            for listener in listeners.values():
                if mode in ("tcp", "mux-tcp"):
                    assert listener["tunnel"]["carrier"] == mode and listener["wireguard"] == "site"
                elif mode in MODES:
                    assert listener["fxp"]["v3_transport"] == mode
                else:
                    assert "v3_transport" not in listener["fxp"]
            job = writer.apply(preview["id"])
            assert (job["nodes"] or []) == ([] if mode == "tls" else ["exit", "edge"])
            for name in job["nodes"] or []:
                peers[name].acknowledge(listeners[name], job["revision"])
            assert reader.job(job["id"])["status"] == "succeeded"
            saved = snapshot()
            assert saved["plan"] == preview["plan"]
            assert reader.endpoints("line")["endpoints"] == [dict(entry="edge", endpoint="127.0.0.1:28080")]
            return saved

        for invalid in (dict(protocol="udp", fxp_v3_transport="tls"), dict(fxp_v3_transport="wss"),
                        dict(driver="gost", carrier="tcp"), dict(driver="gost", carrier="mux-tcp",
                        wireguard="site", paths=[dict(entry="edge", hops=["exit"], hop_candidates=[[]])])):
            bad = dict(catalog, templates=[dict(template, **invalid)])
            assert not validator("Catalog").is_valid(bad)
            rejected(422, lambda: writer.preview(state["revision"], bad))

        for mode in (None, "tls", "http", "ws", "tcp", "mux-tcp"):
            if mode in ("tcp", "mux-tcp"):
                template.pop("fxp_v3_transport", None)
                template.update(driver="gost", wireguard="site", carrier=mode)
            elif mode:
                template["fxp_v3_transport"] = mode
            validator("Catalog").validate(catalog)
            preview = writer.preview(state["revision"], catalog)
            wire = request("plans", dict(revision=state["revision"], catalog=catalog), write)
            assert wire["plan"] == preview["plan"]
            if mode in MODES or mode == "tcp":
                feature = MODES.get(mode, WG)
                for peer in (peers["exit"], peers["edge"]):
                    rejected(409, lambda: writer.apply(preview["id"]), feature)
                    peer.drivers.append(feature)
                    reply = peer.exchange()
                    if feature == WG:
                        assert WG in reply["features"]
                if feature == WG:
                    rejected(409, lambda: writer.apply(preview["id"]), "授权不匹配")
                    for name, role in (("edge", "dial"), ("exit", "accept")):
                        grant = digest("\0".join((role, "site", "10.77.0.1", "10.77.0.2:23007")))
                        peers[name].status["gost_wg_grants"] = {grant: digest("test-peer-pair")}
                        peers[name].exchange()
            state = deploy(preview, mode)
            assert state["catalog"]["templates"] == [template]
            if mode == "ws":
                ws_revision = state["revision"]
        rollback = writer.rollback_preview(ws_revision)
        assert rollback["plan"] == request(f"history/{ws_revision}/preview", {}, write)["plan"]
        restored = deploy(rollback, "ws")
        assert restored["catalog"]["templates"][0]["fxp_v3_transport"] == "ws"
        print("PASS mTLS simulated Nodes: 6 transport revisions + WS rollback, 4 invalid templates, "
              "7 capability/grant refusals, raw Bearer privacy, primary IPs, stable NAT endpoint")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path, help="freshly built local HopAxis executable")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory() as directory:
        exercise(args.binary.resolve(), Path(directory))
