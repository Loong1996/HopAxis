#!/usr/bin/env python3
"""离线索引和管理员地图回归。仅测试停用线路，无业务监听或 DNS 外发。"""
from playwright.sync_api import expect
from isolated_next import LOOP, run
from test_route_earth import check_layout


def exercise(lab):
    rule = dict(id="edge", name="测试入口", address=LOOP, bind=LOOP,
                location=dict(latitude=1.25, longitude=103.75))
    template = dict(id="line", driver="native", protocol="tcp",
                    allow=[LOOP], paths=[dict(entry="edge")])
    services = [dict(id="one", name="手动坐标", template_id="line", disabled=True,
                     destination_id="manual", target="8.8.8.8:53", port=22091),
                dict(id="two", name="双栈目标", template_id="line", disabled=True,
                     target="8.8.8.8:53", port=22092,
                     targets=dict(strategy="failover", addresses=["8.8.8.8:53", "[2400:3200::1]:53"])),
                dict(id="third", name="未解析", template_id="line", disabled=True,
                     target="host.invalid:443", port=22093)]
    original = lab.commit(dict(nodes=[rule], templates=[template], services=services,
                               destinations=[dict(id="manual", name="杭州", target="8.8.8.8:53",
                                                  location=dict(latitude=30.25, longitude=120.18))]))
    loc = lab.loc
    lab.visit("map")
    expect(loc(".map-pin")).to_have_count(2)
    lab.button("geo-locate")
    expect(lab.field("resolve")).not_to_be_checked()
    with lab.page.expect_request("**/api/v2/map/locations") as req:
        lab.submit()
    assert req.value.post_data_json["resolve"] is False
    expect(loc("#geo-result")).to_contain_text("1 / 2")
    expect(loc(".map-pin")).to_have_count(4)
    expect(loc('a[href="https://db-ip.com"]')).to_be_visible()
    loc('.hx-geo-assets [data-do="geo-mark"]').first.click()
    expect(loc(".hx-map-place")).to_contain_text("地区估算")
    expect(loc(".hx-map-place [data-do=edit-services]")).to_have_count(0)
    lab.page.set_viewport_size(dict(width=360, height=790))
    check_layout(lab.page)
    lab.shot("map-regions")
    lab.button("geo-reset")
    expect(loc(".map-pin")).to_have_count(2)
    loc("#geo-query").fill("双栈目标")
    lab.button("geo-locate")
    lab.submit()
    expect(loc("#geo-result")).to_contain_text("1 / 1")
    lab.button("map-mode", "earth")
    lab.page.wait_for_function("()=>document.getElementById('geo-earth')?.width>200")
    check_layout(lab.page)
    assert original["revision"] == lab.call()["revision"]
    lab.evidence("offline-locations", {"manual": 2, "estimated": 2, "queries": 0})


if __name__ == "__main__":
    run(exercise)
