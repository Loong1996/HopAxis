#!/usr/bin/env python3
"""Package a locally licensed Cubism Web adapter and a model3 set, offline.

The adapter must implement window.HopAxisLive2D.mount in an isolated frame.
The bundle does not import a runtime, sign agreements or fetch external files.
"""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import re

MAX=8<<20


def read(path):
    if path.is_symlink() or not path.is_file() or path.stat().st_size not in range(1,MAX+1):
        raise ValueError("Expected a regular local file of 1 byte to 8 MiB")
    return path.read_bytes()


def pack(model,runtime,license_label,*,pixi=None,display=None):
    def encode(data):return base64.b64encode(data).decode("ascii")
    if not model.name.endswith(".model3.json"):raise ValueError("A model3.json entry point is required")
    if not license_label.strip() or len(license_label.encode())>192 or not license_label.isprintable():
        raise ValueError("A short public asset license/attribution label is required")
    adapter=read(runtime)
    if (pixi is None)!=(display is None):raise ValueError("Provide both PixiJS and the display adapter")
    if pixi is not None:
        adapter=b"\n;\n".join([adapter,read(pixi),read(display),read(Path(__file__).with_name("live2d_bridge.js"))])
    if len(adapter)>MAX:raise ValueError("The runtime must fit within 8 MiB")
    adapter.decode("utf-8")
    source=json.loads(read(model))
    refs=source["FileReferences"]
    if source["Version"]!=3 or not refs["Textures"] or len(refs["Textures"])>16:
        raise ValueError("Unsupported Cubism model version or texture count")
    names=[model.name,refs["Moc"],*refs["Textures"]]
    for key in ["Physics","Pose","DisplayInfo","UserData"]:
        if refs.get(key):names.append(refs[key])
    for x in refs.get("Expressions",[]):names.append(x["File"])
    for group in refs.get("Motions",{}).values():
        for x in group:
            if x.get("Sound"):raise ValueError("This package accepts silent models only")
            names.append(x["File"])
    assets=[]
    base=model.parent.resolve()
    size=len(adapter)
    for name in sorted(set(names)):
        if not re.fullmatch(r"[a-zA-Z0-9_./-]{1,192}",name) or not name.endswith((".json",".moc3",".png")):
            raise ValueError("Unsupported local asset name or format")
        path=PurePosixPath(name)
        if path.is_absolute() or str(path)!=name or any(v.startswith(".") for v in path.parts):
            raise ValueError("Model references must stay in the model directory")
        file=base/path
        if file.resolve()!=file:raise ValueError("Model assets cannot follow symbolic links")
        raw=read(file)
        if name.endswith(".json"):json.loads(raw)
        size+=len(raw)
        if size>16<<20 or len(assets)>=96:raise ValueError("Bundle exceeds 16 MiB decoded or 96 files")
        assets.append({"name":name,"data":encode(raw)})
    package=dict(format="hopaxis.live2d.v1",license=license_label,runtime=encode(adapter),model=model.name,assets=assets)
    return json.dumps(package,ensure_ascii=False,sort_keys=True,separators=(",",":")).encode()


if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    mode=p.add_mutually_exclusive_group(required=True)
    mode.add_argument("--runtime",type=Path,help="Already assembled custom bridge")
    mode.add_argument("--cubism-core",type=Path,help="Locally licensed Cubism 4 Core for Web")
    p.add_argument("--pixi",type=Path,help="Local browser bundle of PixiJS 6")
    p.add_argument("--display",type=Path,help="Local pixi-live2d-display 0.4 cubism4.js")
    p.add_argument("--model",type=Path,required=True)
    p.add_argument("--attribution",required=True)
    p.add_argument("--out",type=Path,required=True)
    args=p.parse_args()
    os.umask(0o077)
    if bool(args.cubism_core)!=bool(args.pixi) or bool(args.pixi)!=bool(args.display):
        p.error("Use --runtime alone or provide --cubism-core, --pixi and --display together")
    body=pack(args.model,args.runtime or args.cubism_core,args.attribution,pixi=args.pixi,display=args.display)
    with args.out.open("xb") as file:file.write(body)
    print("SHA-256",hashlib.sha256(body).hexdigest())
