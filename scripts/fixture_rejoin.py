"""Recovery assertions shared by isolated multi-node smoke runs."""


def recover_nodes(request, wait, previous, current, archive=None, code=None):
    def rejected(path, data):
        try:
            request(path, data)
        except RuntimeError as err:
            assert err.args[1] in (403, 404, 409), err
            return
        raise AssertionError("expected refusal " + path)

    rejected("node/rejoin", {})
    assert not request("recovery/status")["active"]
    request("recovery/open", dict(password=current, confirm=True, minutes=5, allow=["127.0.0.1"]))
    status = lambda: request("recovery/status")
    wait(lambda: status()["pending"] == 3, 85)
    assert status()["nodes"] == []
    rejected("recovery/verify", {"password": "incorrect-prior-password"})
    proof = {"password": previous}
    if archive:
        rejected("recovery/verify", proof)
        proof.update(file=archive, otp=code())
    request("recovery/verify", proof)
    nodes = status()["nodes"]
    assert {v["id"] for v in nodes} == {"a", "b", "ix"}, nodes
    assert any("SSH" in v["channel"] for v in nodes)
    handles = [v["handle"] for v in nodes]
    rejected("recovery/claim", dict(handles=[handles[0], handles[0]]))
    request("recovery/claim", dict(handles=handles))
    rejected("recovery/claim", dict(handles=handles))
    wait(lambda: not status()["active"], 40)
    rejected("node/rejoin", {})
    wait(lambda: len(request("state")["nodes"]) == 3 and all(v["online"] for v in request("state")["nodes"]), 25)
    wait(lambda: all(v["ready"] for v in request("recovery/nodes")["nodes"]), 30)
