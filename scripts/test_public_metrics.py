"""Private unless published. Confirm the visitor page with a real Node."""
from isolated_next import run, LOOP
from playwright.sync_api import expect

def exercise(lab):
    public = lab.new_page(360)
    lab.commit({"nodes": [{"id": "private-id", "name": "Do not disclose", "address": LOOP}]})
    lab.node("private-id")
    lab.ready()
    lab.visit("statusboard")
    def get(path, status):
        res = public.request.get(lab.api+"public/monitor/"+path)
        assert res.status == status and "no-store" in res.headers["cache-control"]
        for s in ("private-id", "Do not disclose", LOOP, "node_id", "interface"):
            assert s not in res.text()
        if status == 200:
            return res.json()
    get("example-test", 404)
    lab.button("metrics-config")
    lab.field("slug").fill("example-test")
    lab.button("metrics-add")
    lab.field("alias").fill("North Lab")
    lab.field("memory").check()
    lab.field("disk").check()
    lab.submit()
    lab.submit()
    expect(lab.loc("#sheet-title")).to_have_text("监控页已发布")
    lab.button("back")
    d = get("example-test", 200)
    h = d["hosts"][0]
    assert h["alias"] == "North Lab" and set(h["fields"]) == {"memory", "disk"}
    assert set(h["points"][0]["values"]) <= {"memory", "disk"}
    public.goto(lab.origin+"/monitor/example-test")
    expect(public.locator("#metrics-output")).to_contain_text("North Lab")
    assert public.evaluate("document.documentElement.scrollWidth <= innerWidth + 1")
    if lab.engine == "chromium" and lab.out:
        lab.out.mkdir(parents=True, exist_ok=True)
        public.screenshot(path=lab.out/"public.png", full_page=True, caret="initial")
    lab.button("metrics-config")
    lab.field("slug").fill("second-test")
    lab.field("memory").uncheck()
    lab.submit()
    lab.submit()
    expect(lab.loc("#sheet-title")).to_have_text("监控页已发布")
    lab.button("back")
    get("example-test", 404)
    assert get("second-test", 200)["hosts"][0]["fields"] == ["disk"]
    public.locator("#metrics-refresh").click()
    expect(public.locator("#metrics-output")).to_be_empty()
    lab.button("metrics-config")
    lab.button("metrics-off")
    lab.submit()
    expect(lab.loc("#sheet[open]")).to_have_count(0)
    get("second-test", 404)
    assert public.request.get(lab.origin+"/monitor/second-test").status == 404
    lab.evidence("monitor", {"anonymous": True, "fields": h["fields"], "measurements": len(h["points"][0]["values"]),
                             "previousPathsInvalidated": 2, "width": 360})

if __name__ == "__main__":
    run(exercise)
