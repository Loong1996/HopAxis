#!/usr/bin/env python3
"""Exercise the customer SDK example on the real isolated mTLS and echo fixture."""
import argparse
import os
from pathlib import Path
import sys

from test_selfservice_next import isolated, echo, wait, prepare, ROOT

sys.path.insert(0, str(ROOT / "sdk/examples"))
from selfservice import CustomerRules, PortalError  # noqa: E402


def test(args):
    with isolated(args) as (ctl, block, admin, factory, _, _):
        (uid, alice, _), (bid, bob, _) = prepare(ctl, admin, factory)
        def rules(call, user):
            return CustomerRules(call.__self__.conn, call.__self__.session, user)
        user = rules(alice, uid)
        other = rules(bob, bid)
        state = user.state()
        assert not state.get("rules")
        try:
            rules(bob, uid).state()
            raise AssertionError("stale cookie accepted")
        except PortalError as exc:
            assert exc.status == 401
        offer = dict(first=20000, last=20099, limit=2, auto=True, manual=True, random=True,
                     destination_mode="custom", protocols=["tcp", "both"],
                     address_mode="allow", addresses=[block + "3", block + "4"],
                     target_ports="443,8443", templates=[{"id": "private-template", "label": "Entry A"}])
        admin("selfservice", dict(action="grant", account=uid, version=state["version"],
                                  revision=state["revision"], grant=offer))
        state = user.state()
        assert not state["grant"].get("destinations")
        template = state["grant"]["templates"][0]["id"]
        assert template != "private-template"
        rule = None
        for suffix, target, mark in (("3",8443,"A:8443"),("3",443,"A:443"),("4",443,"B:443")):
            review = user.preview(state, name="sdk-demo", source="manual", template=template,
                                  host=block+suffix, target_port=target, protocol="both", rule_id=rule)
            assert review.entry_port == 20001
            for actor, port in ((other, 20001), (user, 20002)):
                try:
                    actor.commit(review, confirmed_port=port)
                    raise AssertionError("wrong port or session accepted")
                except ValueError:
                    pass
            data = user.commit(review, confirmed_port=20001)
            if rule is not None:
                assert rule == data["id"]
            rule = data["id"]
            assert user.commit(review, confirmed_port=20001)["id"] == rule
            state = wait(lambda: v if (v:=user.state())["status"] == "succeeded" else None, "committed rule")
            row, = state["rules"]
            assert row["id"] == rule and row["port"] == 20001 and row["target_port"] == target
            assert row["phase"] == "confirmed" and len(row["endpoints"]) == 1
            for proto in ("tcp","udp"):
                echo(ctl, 20001, proto, mark)
            print("PASS customer example", mark, "TCP + UDP, same ID, one assigned port, idempotent commit")
        choice = user.preview(state, name="sdk-choice", source="manual", template=template, host=block+"3",
                              target_port=8443, protocol="both", random_port=True,
                              listen_family="ipv4", target_family="ipv4")
        assert choice.expires and choice.target_family == choice.listen_family == "ipv4"
        assert 20002 <= choice.entry_port <= 20099 and "ticket" not in repr(choice)
        fresh = user.reroll(choice)
        assert fresh.entry_port != choice.entry_port and 20002 <= fresh.entry_port <= 20099
        try:
            user.commit(choice, confirmed_port=choice.entry_port)
            raise AssertionError("superseded offer accepted")
        except PortalError as exc:
            assert exc.status == 409
        saved = user.commit(fresh, confirmed_port=fresh.entry_port)
        assert user.commit(fresh, confirmed_port=fresh.entry_port)["id"] == saved["id"]
        wait(lambda: user.state()["status"] == "succeeded", "random listener")
        for proto in ("tcp", "udp"):
            echo(ctl, fresh.entry_port, proto, "A:8443")
        print("PASS preview ticket, stale offer rejection, family locks and random TCP + UDP")
        assert not other.state().get("rules")
        print("PASS mismatched account, confirmation and cross-session isolation")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--work", type=Path, default=ROOT / "bin/next-release/portal-sdk")
    args = parser.parse_args()
    os.umask(0o077)
    args.work.mkdir(mode=0o700, exist_ok=True, parents=True)
    args.work = args.work.resolve()
    args.binary = args.binary.resolve()
    if not __debug__:
        parser.error("assertions must be enabled")
    test(args)
