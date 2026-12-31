"""Read an actual support archive and verify all members, including file names."""
import io
import json
import zipfile
from isolated_next import run, LOOP, eventually

def exercise(lab):
    keys = ["machine-top-secret", "private-node", "awaiting-install"]
    lab.commit(dict(nodes=[dict(id=k, address=LOOP, name="Cookie-cookie-mark-"+k) for k in keys]))
    lab.node(keys[0])  # Default permission, still no collection until requested.
    lab.node(keys[1], HOPAXIS_ALLOW_SUPPORT="0")
    lab.ready()
    lab.visit("support-pack")
    for k in keys:
        lab.loc(f'[name="support-node"][value="{k}"]').check()
    lab.button("support-preview")
    before = lab.call("support-packs")
    assert [n["state"] for n in before["rows"]] == ["ready","unsupported","unregistered"]
    lab.button("support-start")
    lab.submit()
    result = eventually(lambda: (lambda data: data if data["rows"][0]["state"]=="done" else None)(lab.call("support-packs")), "live receipt")
    lab.button("support-refresh")
    lab.shot("partial")
    other = lab.new_page()
    lab.call("login", {"password": lab.secret}, page=other)
    req={"action":"download","id":result["id"]}
    lab.call("support-packs",req,code=404,page=other)
    with lab.page.expect_download() as event:
        lab.button("support-zip")
    download=event.value
    assert download.suggested_filename=="HopAxis-support.zip"
    with zipfile.ZipFile(io.BytesIO(download.path().read_bytes())) as z:
        assert set(z.namelist())=={"controller.json","node-01.json"}
        text="\n".join(z.namelist()+[z.read(n).decode() for n in z.namelist()])
        for part in keys+["cookie-mark",LOOP,lab.secret,"Authorization","certificate","-----BEGIN",result["id"]]:
            assert part not in text, "private data in support pack"
        node=json.loads(z.read("node-01.json"))
        head=json.loads(z.read("controller.json"))
        assert node["runtime"]["heap"]>0 and len(head["states"])==3
    lab.button("support-clear")
    lab.call("support-packs",req,code=404)
    lab.evidence("support",{"partial":head["states"],"fields":list(node.keys()),"redaction":True})

if __name__=="__main__":
    run(exercise)
