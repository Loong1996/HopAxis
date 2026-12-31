"""Managed WireGuard with two live Nodes and isolated, genuine TCP + UDP traffic."""
import socket
from playwright.sync_api import expect
from isolated_next import run, eventually, LOOP, port, roundtrip


def exercise(lab):
    # Use the default grant and restrict the two peers to the lab address.
    env = {"HOPAXIS_MANAGED_WG_PEERS": LOOP}
    endpoint = lab.echo()
    front, outer, relay = port(), port(), port()
    cat = {"nodes": [dict(id=id, address=LOOP, bind=LOOP, pool=str(p))
                     for id, p in [("first", front), ("last", relay)]]}
    lab.commit(cat)
    for name in ("first", "last"):
        lab.node(name, **env)
    lab.ready("wg-managed-v1")
    lab.visit("managed-wg")
    lab.button("wg-new")
    lab.field("wg-name").fill("mesh-1")
    lab.field("wg-node").nth(0).select_option("first")
    lab.field("wg-node").nth(1).select_option("last")
    lab.field("wg-address").nth(0).fill("10.198.2.2")
    lab.field("wg-address").nth(1).fill("10.198.2.3")
    lab.field("wg-listen").nth(1).fill(str(outer))
    lab.field("wg-from").select_option("first")
    lab.field("wg-to").select_option("last")
    lab.field("wg-ports").fill(str(relay))
    for transport in ("forwardxwg", "mimic"):
        lab.field("wg-transport").select_option(transport)
        expect(lab.loc("#wg-preflight")).to_contain_text("需要处理")
        if transport == "mimic":
            expect(lab.field("wg-mtu")).to_have_value("1280")
        lab.submit()
        expect(lab.loc("#sheet-error")).to_contain_text("first")
        assert not lab.call("managed-wireguard")["config"]["networks"]
        lab.shot("wg-preflight-"+transport)
    lab.field("wg-transport").select_option("wireguard")
    lab.field("wg-mtu").fill("1380")
    expect(lab.loc("#wg-preflight")).to_contain_text("依赖可用")
    lab.submit()
    lab.shot("wg-confirm")
    lab.submit()
    expect(lab.loc("#sheet[open]")).to_have_count(0)
    def ready():
        net = lab.call("managed-wireguard")["config"]["networks"]["mesh-1"]
        for item in net["peers"].values():
            assert item["state"] != "failed", item
        if all(x["state"] == "active" for x in net["peers"].values()):
            return {k: x["public"] for k, x in net["peers"].items()}
    prev = eventually(ready, "public key exchange")
    assert len(set(prev.values())) == 2 and all(len(x) == 12 for x in prev.values())
    lab.button("wg-refresh")
    lab.shot("wg-active")
    lab.page.set_viewport_size({"width": 390, "height": 850})
    lab.shot("wg-mobile")
    assert lab.page.evaluate("document.documentElement.scrollWidth <= innerWidth+1")
    lab.page.set_viewport_size({"width": 1340, "height": 900})
    cat["templates"] = [dict(id="via", driver="gost", protocol="both", meter=True, wireguard="mesh-1",
                             paths=[dict(entry="first", hops=["last"])], allow=[LOOP])]
    cat["services"] = [dict(id="test", template_id="via", target=endpoint, port=front)]
    flows = []
    def use(a):
        st = lab.commit(cat)
        path = st["plan"]["routes"][0]["via"]
        assert path == [f"10.198.2.3:{relay}"], path
        assert all(x["wireguard_revision"] == a for x in st["plan"]["listeners"])
        for typ in (socket.SOCK_STREAM, socket.SOCK_DGRAM):
            assert roundtrip((LOOP, front), typ)
        flows.append(path)
        assert lab.call("managed-wireguard", dict(action="rotate", network={"name": "mesh-1"},
                        revision=a, catalog=st["revision"], confirm=True), 409)
    use(1)
    lab.node("last", **env)
    def ping():
        try:
            return roundtrip((LOOP, front), socket.SOCK_STREAM)
        except (OSError, AssertionError):
            return False
    eventually(ping, "restart")
    assert ready() == prev
    lab.commit({**cat, "services": []})
    lab.button("wg-refresh")
    lab.button("wg-rotate")
    lab.submit()
    rotated = eventually(ready, "rotation")
    assert all(rotated[k] != v for k, v in prev.items())
    use(2)
    lab.commit({**cat, "services": []})
    lab.button("wg-refresh")
    lab.button("wg-remove")
    lab.submit()
    eventually(lambda: not lab.call("managed-wireguard")["config"]["networks"], "removal")
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as udp:
        udp.bind((LOOP, outer))
    lab.evidence("wg", {"mTLS_nodes": 2, "private_paths": flows, "TCP_UDP": True,
                        "preflight_denied": ["forwardxwg", "mimic"], "restart": True, "rotation": True, "revocation": True})


if __name__ == "__main__":
    run(exercise)
