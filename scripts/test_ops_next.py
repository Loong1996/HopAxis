#!/usr/bin/env python3
"""Controller-backed operator billing and daily preview. No configured provider."""
from playwright.sync_api import expect
from isolated_next import run, LOOP


def exercise(lab):
    lab.commit(dict(nodes=[dict(id="qa", name="Transit A", address=LOOP)]))
    lab.node("qa")
    lab.ready()
    lab.visit("notifications")
    lab.button("notice-panel", "hosts")
    lab.button("bill-edit", "qa")
    lab.field("provider").fill("Operator test")
    lab.field("cost").fill("18.10")
    lab.field("currency").fill("USD")
    lab.field("due").fill("2028-01-31T12:00")
    lab.field("zone").fill("Asia/Shanghai")
    lab.field("renewal").check()
    lab.field("connectivity").uncheck()
    lab.submit()
    expect(lab.loc("#sheet[open]")).to_have_count(0)
    raw = lab.call("notifications/hosts")
    assert raw["book"]["costs"] == {"USD": {"monthly": 1810}}
    lab.button("bill-renew", "qa")
    assert lab.field("due").input_value() == "2028-02-29T12:00"
    lab.field("note").fill("Test payment recorded, no deposit")
    lab.submit()
    expect(lab.loc("#sheet[open]")).to_have_count(0)
    lab.button("bill-extend", "qa")
    assert lab.field("due").input_value() == "2028-03-31T12:00"
    lab.submit()
    expect(lab.loc("#sheet[open]")).to_have_count(0)
    lab.button("bill-history", "qa")
    expect(lab.loc("#sheet")).to_contain_text("USD 0.00")
    expect(lab.loc("#sheet")).to_contain_text("USD 18.10")
    lab.shot("host-history")
    lab.button("back")
    lab.page.set_viewport_size({"width": 360, "height": 820})
    lab.loc('[name="bill-query"]').fill("Operator")
    expect(lab.loc("#bill-rows")).to_contain_text("Transit A")
    lab.shot("host-costs")
    assert lab.page.evaluate("document.documentElement.scrollWidth <= innerWidth+1")
    lab.button("notice-panel", "daily")
    lab.button("ops-preview")
    expect(lab.loc("#notification-center")).to_contain_text("监测覆盖")
    lab.shot("ops-day")
    lab.button("ops-settings")
    assert lab.loc("[data-do=ops-add-recipient]").count() == 0
    lab.field("ops-zone").fill("Asia/Shanghai")
    lab.submit()
    lab.submit()
    expect(lab.loc("#sheet[open]")).to_have_count(0)
    assert lab.call("notifications/daily")["schedule"]["zone"] == "Asia/Shanghai"
    other = lab.new_page(360)
    for url in ["notifications/daily", "notifications/hosts", "managed-wireguard", "streams",
                "updates/compatibility"]:
        lab.call(url, code=401, page=other)
    lab.visit("updates")
    lab.button("updates-compat")
    expect(lab.loc("#sheet")).to_contain_text("v2.2.0")
    lab.evidence("operations", {"monthly_usd": "18.10", "leap_day": True, "extension": True,
                                "anonymous_refusals": 5, "dry_preview": True})


if __name__ == "__main__":
    run(exercise)
