#!/usr/bin/env python3
"""U08. Cross-page browser selection, mixed approvals and replay protection."""
from hashlib import sha256
import json
from playwright.sync_api import expect
from test_health_probes import browsers, click, submit, parse_options
import test_selfservice_next as lab
from test_selfservice_upgrade import BASE, completed, snapshot, uid


def run(args):
    proof = {"passed": False, "browser": args.browser, "binary": sha256(args.binary.read_bytes()).hexdigest(), "echoes": []}
    args.capture = "batch-"
    out = args.work/(args.capture+args.browser)
    with lab.isolated(args) as (ctl, block, admin, client, port, password):
        (alice, owner, auth), (bob, other, _) = lab.prepare(ctl, admin, client)
        grant = dict(limit=30, first=20001, last=20070, destination_mode="custom", manual=True, auto=True,
                     templates=[dict(id="private-template", label="授权入口")], protocols=["both"],
                     address_mode="allow", addresses=[block+"3",block+"4"], target_ports="443,8443")
        for account in (owner, other):
            admin("selfservice", snapshot(account, "grant", grant=grant))
        origin = f"https://127.0.0.1:{port}"
        with browsers(args, origin, password) as (_, page, picture):
            p = page()
            p.goto(origin+"/portal", wait_until="networkidle")
            if not p.locator("#portal-login").count():
                p.reload(wait_until="networkidle")
            for field in ("email", "password"):
                p.locator(f"#portal-login [name={field}]").fill(auth[field])
            p.locator("#portal-login [type=submit]").click()
            p.locator("[data-do=tab][data-id=selfservice]").click()
            expect(p.locator("#selfservice-portal")).to_contain_text("授权入口")
            modal = p.locator("#sheet")
            row = p.locator(".self-rule")
            def field(name):
                return modal.locator(f"[name={name}]")
            def apply_rows(count):
                modal.locator("[type=submit]").click()
                expect(modal.locator(".self-result")).to_have_count(count)
                expect(modal.locator(".self-results .between b")).to_have_text(f"{count} / {count}")
                submit(p)
                lab.wait(lambda:completed(owner), "Node applied batch")
                expect(p.locator("[data-do=self-import]")).to_be_visible()
            click(p, "self-import")
            field("import_text").fill("\n".join(f"{i}:{block}3:8443" for i in range(20001,20024)))
            apply_rows(23)
            initial = owner(BASE)
            assert len(initial["rules"]) == 23
            original = {r["port"]:r["id"] for r in initial["rules"]}
            for key in (20001,20023):
                proof["echoes"].append(lab.echo(ctl,key,"tcp","A:8443"))
            protected = snapshot(owner, "create", source="manual", name="管理员代建", template="private-template",
                                 protocol="both", port=20024, destination_mode="custom", target_host=block+"3",
                                 target_port=443, managed=dict(up=3,down=3), key=uid())
            admin("selfservice", protected)
            lab.wait(lambda:completed(owner), "read-only neighbor")
            click(p, "self-refresh")
            for label in ("工作", "个人"):
                click(p, "self-folders")
                field("name").fill(label)
                submit(p)
                expect(p.locator("[name=self_filter_group]")).to_contain_text(label)
            expect(row).to_have_count(20)
            p.locator("[name=self_page]").check()
            expect(p.locator("[data-self-count]")).to_contain_text("已选 20")
            click(p, "self-page")
            expect(row).to_have_count(4)
            expect(p.locator("[data-self-tick]")).to_have_count(3)
            p.locator("[name=self_page]").check()
            expect(p.locator("[data-self-count]")).to_contain_text("已选 23")
            picture(p,"page-two")
            click(p, "self-assign")
            for item in field("groups").all():
                item.check()
            submit(p)
            data = owner(BASE)
            assert len(data["groups"]) == 2 and all(len(g["rules"]) == 23 for g in data["groups"])
            assert not other(BASE)["groups"] and not other(BASE)["rules"]
            for item in data["rules"]:
                assert sorted(item.get("groups") or []) == ([] if item["readonly"] else ["个人", "工作"])
            proof["groups"] = [len(g["rules"]) for g in data["groups"]]
            print("PASS two pages, 23 selections retained, 24th managed row excluded, no other customer groups",flush=True)
            click(p, "self-bulk")
            field("bulk_action").select_option("target")
            field("bulk_host").fill(block+"4")
            field("bulk_port").fill("443")
            apply_rows(23)
            data = owner(BASE)
            assert len(data["rules"]) == 24
            for item in data["rules"]:
                if item["readonly"]:
                    assert item["target_host"] == block+"3"
                else:
                    assert item["target_host"] == block+"4" and item["id"] == original[item["port"]]
            for key in (20001,20023,20024):
                proof["echoes"].append(lab.echo(ctl,key,"udp","A:443" if key == 20024 else "B:443"))
            click(p, "self-export")
            modal.locator("[type=submit]").click()
            piece = modal.locator("[data-piece]").first
            with p.expect_download() as event:
                piece.click()
            exported = json.loads(event.value.path().read_text())
            assert len(exported["rows"]) == 23
            assert all(r["port"] != 20024 for r in exported["rows"])
            click(p, "close")
            print("PASS every selected destination changed, entry and rule IDs preserved, no read-only export",flush=True)
            click(p, "self-folders")
            field("op").select_option("delete")
            submit(p)
            assert len(owner(BASE)["groups"]) == 1 and len(owner(BASE)["rules"]) == 24
            click(p, "self-clear")
            p.set_viewport_size({"width":375,"height":844})
            p.locator("[name=self_filter_group]").select_option(label="未分组")
            expect(row).to_have_count(1)
            expect(row).to_contain_text("管理员代建")
            expect(p.locator("[data-do=self-bulk]")).to_be_disabled()
            picture(p,"mobile-protected")
            p.locator("[name=self_filter_group]").select_option("all")
            p.locator("[name=self_search]").fill("20023")
            expect(row).to_have_count(1)
            click(p, "self-select-all")
            click(p, "self-bulk")
            field("bulk_action").select_option("copy")
            field("batch_ports").fill("20036")
            modal.locator("[type=submit]").click()
            expect(modal.locator(".self-result")).to_have_count(1)
            expect(modal.locator(".self-result")).to_contain_text("20036")
            admin("selfservice", snapshot(owner, "revoke"))
            lab.wait(lambda:completed(owner), "grant withdrawal")
            modal.locator("[type=submit]").click()
            expect(p.locator("#sheet-error")).to_be_visible()
            picture(p,"revoked-preview")
            final = owner(BASE)
            assert len(final["rules"]) == 24 and all(r["disabled"] for r in final["rules"])
            assert all(r["port"] != 20036 for r in final["rules"])
            assert not admin("state")["plan"].get("listeners")
            assert not admin("commerce/state")["ledger"]
            proof.update(passed=True, initial=23, read_only=1, exported=23, stale_copy_blocked=True, remaining_listeners=0)
            print("PASS mobile group filter, retained rules after removing one group, stale copy preview blocked after withdrawal")
        (out/"results.json").write_text(json.dumps(proof, indent=2)+"\n")


if __name__ == "__main__":
    run(parse_options())
