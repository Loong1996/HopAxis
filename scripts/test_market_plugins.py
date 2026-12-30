#!/usr/bin/env python3
"""Install one authenticated bundled plugin from both supported GUI entry points."""
from hashlib import sha256
from pathlib import Path

from isolated_next import run
from playwright.sync_api import expect


def exercise(lab):
    pid = "regional-ingress"
    source = "hopaxis-store"
    raw = (Path(__file__).resolve().parents[1] / "internal/plugins/catalog/ingress.json").read_bytes()
    digest = sha256(raw).hexdigest()
    ref = {"id": pid, "source": source, "sha256": digest}
    anon = lab.new_page()
    lab.call("plugins/market", code=401, page=anon)
    lab.call("plugins/sources", dict(source=source, sha256=digest, manifest=raw.decode()), code=401, page=anon)
    lab.page.set_viewport_size({"width": 360 if lab.engine == "webkit" else 1360, "height": 860})
    lab.visit("apps")
    lab.button("market-home")
    lab.button("plugin-market")
    expect(lab.loc("#sheet")).to_contain_text("区域入站白名单")
    expect(lab.loc("#sheet")).to_contain_text(digest)
    assert lab.loc("#sheet").evaluate("e=>e.scrollWidth<=e.clientWidth+1")
    lab.shot("bundled")
    lab.button("plugin-acquire", pid)
    expect(lab.loc("#plugin-query")).to_have_value(pid)
    expect(lab.loc("#plugin-list .plugin-package")).to_have_count(1)
    lab.button("plugin-manage", pid+"/install")
    expect(lab.loc("#sheet")).to_contain_text("没有默认信任")
    lab.submit()
    expect(lab.loc(f'[data-do=plugin-permissions][data-id="{pid}"]')).to_be_visible()
    assert not lab.call("plugins/permissions", ref)["granted"]
    lab.shot("untrusted")
    lab.visit("apps")
    if lab.loc("#module-market").count()==0:
        lab.button("market-home")
    lab.button("plugin-market")
    lab.button("plugin-focus", pid)
    expect(lab.loc("#plugin-query")).to_have_value(pid)
    lab.button("plugin-manage",pid+"/uninstall")
    lab.submit()
    lab.button("plugin-manage",pid+"/remove")
    lab.submit()
    lab.button("plugin-import")
    lab.field("source").fill(source)
    lab.field("file").set_input_files({"name":"ingress.json","mimeType":"application/json","buffer":raw})
    lab.field("sha256").fill(digest)
    lab.submit()
    lab.button("plugin-manage",pid+"/install")
    lab.submit()
    assert not lab.call("plugins/permissions",ref)["granted"]
    assert not lab.errors
    lab.evidence("market",dict(sha256=digest,market=True,offline=True,default_grants=0,
                               anonymous_denied=True, scoped_node_actions=False))


if __name__ == "__main__":
    run(exercise)
