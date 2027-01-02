#!/usr/bin/env python3
"""Test real plugin lifecycle, local IX lookups and optional archive service on disposable loopback fixtures."""

import argparse
import base64
import contextlib
import hashlib
import io
import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import time
import zipfile

from playwright.sync_api import expect, sync_playwright

from isolated_next import LOOP, Lab, eventually, port, roundtrip
from test_ui import launch, running

RECORDS = "security/records"
NODES = ["front", "ix", "spare"]


def daemon(stack, program, root):
    storage, certs = root / "archive", root / "client"
    address = f"{LOOP}:{port()}"
    clean = {k: v for k, v in os.environ.items() if not k.startswith("HOPAXIS_")}
    subprocess.run(
        [program, "--init", "--host", LOOP, "--data", storage, "--client-out", certs],
        stdin=subprocess.DEVNULL,
        timeout=15,
        check=True,
        env=clean,
    )
    service = stack.enter_context(running(program, ["--data", storage, "--listen", address]))

    def ready():
        assert service.poll() is None
        try:
            with socket.create_connection((LOOP, int(address.split(":")[1])), 0.3):
                return True
        except OSError:
            return False

    eventually(ready, "private archive startup")
    return {"HOPAXIS_AUDIT_SERVER": "https://" + address, "HOPAXIS_AUDIT_CLIENT_DIR": str(certs)}


def exercise(lab, archive_path, tcp):
    call, loc = lab.call, lab.loc
    approval = {"confirm": True, "password": lab.secret}

    def overview():
        return call(RECORDS)

    def policy():
        return overview()["policy"]

    def action(kind, code=200, **params):
        return call(RECORDS, dict(approval, action=kind, reason="isolated test", **params), code)

    def fresh_session():
        call("logout", {})
        call("login", {"password": lab.secret})

    def search(local="", **terms):
        now = int(time.time() * 1000)
        return call(
            RECORDS,
            {
                "action": "search",
                "local": local,
                "reason": "test lookup",
                "filter": {"from": now - 180000, "until": now + 3000, "kind": "connection", **terms},
            },
        )["rows"]

    def approve():
        assert lab.field("password").count() == 0
        lab.field("confirm").check()
        lab.submit()
        expect(loc("#sheet-error:visible")).to_have_count(0)
        expect(loc("#sheet")).not_to_be_visible()

    def view(name):
        lab.page.goto(lab.origin + "/admin#" + name, wait_until="networkidle")

    def fit(name):
        for width in [1340, 360]:
            lab.page.set_viewport_size({"width": width, "height": 870})
            lab.page.evaluate(
                "() => new Promise(done=>requestAnimationFrame(()=>requestAnimationFrame(done)))"
            )
            assert lab.page.evaluate("() => document.documentElement.scrollWidth<=innerWidth"), (
                width,
                name,
            )
            lab.shot(f"audit-plugin-{name}-{width}")
        lab.page.set_viewport_size({"width": 1340, "height": 900})

    remote = archive_path is not None
    local_file = lab.root / "ix/connection-history/audit.db"
    fallback_file = lab.root / "controller/security/audit.db"
    central_file = archive_path if remote else fallback_file
    catalog = {"nodes": []}
    addresses = set()
    while len(addresses) < len(NODES):
        addresses.add(port())
    for name, number in zip(NODES, sorted(addresses)):
        catalog["nodes"].append(
            {"id": name, "name": name, "address": LOOP, "bind": LOOP, "pool": str(number)}
        )
    lab.commit(catalog)
    for name in NODES:
        lab.node(name, **({"HOPAXIS_MANAGEMENT_ADDRESS": "tcp://" + tcp} if name == "ix" else {}))
    lab.ready("connection-audit-v1")

    before = policy()
    assert not before["installed"] and not before["enabled"]
    assert not call("plugins")["audit"]["installed"]
    assert "security-records" in call()["disabled_pages"]
    assert not local_file.exists() and not fallback_file.exists()
    assert not any((lab.root / name / "audit-outbox.db").exists() for name in NODES)
    call(RECORDS, {"action": "policy", "reason": "not installed"}, 409)
    call(RECORDS, {"action": "install", "reason": "no approval", "policy": before}, 403)

    view("plugins")
    card = loc("[data-audit-plugin]")
    expect(card).to_be_visible()
    expect(card.locator("[data-id=security-records]")).to_have_count(0)
    card.locator("[data-record-action=plugin]").click()
    approve()
    expect(card.locator("[data-id=security-records]")).to_be_visible()
    assert policy()["installed"] and not policy()["enabled"]
    assert not fallback_file.exists()
    action("uninstall", 409, policy=before)
    card.locator("[data-id=security-records]").click()
    loc("[data-record-action=settings]").click()
    lab.field("enabled").check()
    lab.field("mode-front").select_option("central")
    lab.field("mode-ix").select_option("local")
    expect(lab.field("mode-spare")).to_have_value("off")
    lab.field("months").fill("2")
    loc("#sheet details.fold summary").click()
    lab.field("limit").fill("2048")
    lab.field("warn").fill("2")
    lab.field("reason").fill("isolated scope")
    approve()
    current = policy()
    assert current["nodes"] == ["front", "ix"] and current["local"] == ["ix"]
    assert current["enabled"] and current["limit_kbps"] == 2048 and current["warn_gib"] == 2
    action("uninstall", 409, policy=current)
    action("policy", 422, policy=dict(current, local=["spare"]))

    def leases():
        sources = overview()["sources"]
        return (
            "front" in sources and sources.get("ix", {}).get("local") and sources["ix"]["mode"] == "tcp"
        )

    eventually(leases, "central mTLS and local TCP audit leases", 35)
    assert overview()["remote"] == remote
    assert central_file.exists() and local_file.exists()
    assert not (lab.root / "ix/audit-outbox.db").exists()
    assert not (lab.root / "spare/audit-outbox.db").exists()
    if remote:
        assert not fallback_file.exists(), "remote store unexpectedly duplicated in controller"

    target = lab.echo()
    catalog.update(
        templates=[
            dict(
                id="fixture",
                name="Audit",
                protocol="tcp",
                driver="native",
                meter=True,
                paths=[dict(entry="front")],
                allow=[LOOP],
                policy=dict(strategy="failover", exits=["ix", "spare"]),
            )
        ],
        services=[dict(id="sample", template_id="fixture", target=target)],
    )
    lab.commit(catalog)
    assert roundtrip((LOOP, int(catalog["nodes"][0]["pool"])), socket.SOCK_STREAM, 1433)
    eventually(lambda: len(search()) == 2, "central pair")

    def verify_pairs():
        central, local = search(), search("ix")
        assert len(central) == len(local) == 2, (len(central), len(local))
        for site, rows in (("front", central), ("ix", local)):
            assert {row["node"] for row in rows} == {site}
            assert {row["connection"]["phase"] for row in rows} == {"open", "closed"}
            assert len({row["connection"]["session"] for row in rows}) == 1
            assert all(row["paths"][0]["service"] == "sample" for row in rows)
            closed = next(row["connection"] for row in rows if row["connection"]["phase"] == "closed")
            assert closed["up"] == closed["down"] == 1433
        assert central[0]["connection"]["outbound"] == local[0]["connection"]["peer"]
        assert local[0]["connection"]["remote"] == target
        return central, local

    central, local = verify_pairs()
    assert not search(node="ix")
    action("search", 422, local="spare")
    print(
        f"PASS {lab.engine}: plugin install, guarded scope, {'remote' if remote else 'controller'} archive, local IX pair, traffic and attribution",
        flush=True,
    )

    view("security-records")
    local_select = loc(".sec-records select:not([name])").first
    local_select.select_option("ix")
    expect(loc(".sec-query [name=service]")).to_have_count(0)
    loc(".sec-query [name=reason]").fill("test view")
    loc(".sec-query [name=kind]").select_option("connection")
    loc(".sec-query [type=submit]").click()
    expect(loc(".sec-row")).to_have_count(2, timeout=22000)
    fit("local")
    fresh_session()
    ref = "test-local-001"
    ids = [local[0]["seq"]]
    action("hold", local="ix", ids=ids, ref=ref)
    assert [v["seq"] for v in search("ix", case=ref)] == ids
    now = int(time.time() * 1000)
    exp = action(
        "export", local="ix", filter={"from": now - 180000, "until": now + 3000, "case": ref}, ref=ref
    )
    raw = base64.b64decode(exp["file"])
    assert hashlib.sha256(raw).hexdigest() == exp["sha256"]
    with zipfile.ZipFile(io.BytesIO(raw)) as z:
        record = json.loads(z.read("records.jsonl"))
        assert record["node"] == "ix" and record["seq"] == ids[0]

    action("policy", policy=dict(current, enabled=False))
    assert not policy()["enabled"]
    view("plugins")
    card.locator("[data-record-action=plugin]").click()
    approve()
    expect(card.locator("[data-id=security-records]")).to_have_count(0)
    assert not policy()["installed"] and local_file.exists() and central_file.exists()
    assert "security-records" in call()["disabled_pages"]
    action("search", 409, local="ix")
    lab.controller.terminate()
    lab.controller.wait(12)
    lab.restart_controller()
    lab.ready("connection-audit-v1")
    assert not policy()["installed"]
    action("install", policy=policy())
    assert policy()["installed"] and not policy()["enabled"]
    restored = verify_pairs()
    assert [v["seq"] for v in restored[0]] == [v["seq"] for v in central]
    assert [v["seq"] for v in restored[1]] == [v["seq"] for v in local]

    # Destructive tests are confined to this script's temporary archives.
    action("purge", 422, local="ix", ref="missing", policy=policy())
    action("purge", 409, local="ix", ref="DELETE", policy=policy())
    assert [v["seq"] for v in search("ix", case=ref)] == ids
    action("release", local="ix", ids=ids, ref=ref)
    action("purge", local="ix", ref="DELETE", policy=policy())
    assert not search("ix") and len(search()) == 2
    action("purge", ref="DELETE", policy=policy())
    assert not search()
    assert not lab.errors, lab.errors
    print(
        f"PASS {lab.engine}: local UI, hold and export, retained on uninstall/restart, reinstall, scoped deletion and hold guard",
        flush=True,
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, default=Path("bin/hopaxis"))
    parser.add_argument("--archive", type=Path, help="Also test the dedicated archive executable")
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="chromium")
    parser.add_argument("--out", type=Path)
    args = parser.parse_args()
    with sync_playwright() as pw:
        for engine in ["chromium", "webkit"] if args.browser == "both" else [args.browser]:
            with launch(pw, engine) as browser:
                for remote in [False, True] if args.archive else [False]:
                    with contextlib.ExitStack() as stack:
                        root = Path(
                            stack.enter_context(tempfile.TemporaryDirectory(prefix="audit-test-"))
                        )
                        tcp = f"{LOOP}:{port()}"
                        env = {"HOPAXIS_NODE_TCP_LISTEN": tcp, "HOPAXIS_MIRROR_ONLY": "1"}
                        if remote:
                            env.update(daemon(stack, args.archive.resolve(), root))
                        out = args.out / ("remote" if remote else "central") if args.out else None
                        with Lab(browser, args.binary.resolve(), engine, out, env) as lab:
                            exercise(lab, root / "archive/audit.db" if remote else None, tcp)


if __name__ == "__main__":
    main()
