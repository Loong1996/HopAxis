#!/usr/bin/env python3
"""Verify session examples against a disposable local controller and Node."""
import argparse
import json
import os
from pathlib import Path
import sys

from cluster import Cluster
from run import DEFAULT
from scenarios import Session
sys.path.insert(0,str(Path(__file__).resolve().parents[2]/"sdk/examples"))
from administrative_observations import Observations
from management_traffic import ManagementTraffic


def test(binary):
    with Cluster(binary) as lab:
        lab.register({"edge":"next"})
        login=Session(lab,"admin")
        views=Observations(login.connection,login.cookie)
        traffic=ManagementTraffic(login.connection,login.cookie)
        assert traffic.node("edge")["online"]
        assert traffic.overview()["nodes"][0]["id"]=="edge"
        assert not views.geography()["enabled"]
        packages={json.loads(p["manifest"])["id"]:p for p in lab.api("plugins/market")}
        for app in ["regional-ingress","crisp-support","live2d-companion"]:
            p=packages[app]
            lab.api("plugins/sources",p)
            lab.api("plugins/manage",dict(operation="install",id=app,source=p["source"],sha256=p["sha256"]))
        state={p["id"]:p for p in views.plugins()}
        assert len(state)==3 and all(not item["granted"] for item in state.values())
        assert not views.ingress(state["regional-ingress"])["nodes"]
        for app,action in [("crisp-support","widget.crisp"),("live2d-companion","widget.live2d")]:
            obj=state[app]
            try:views.widget(obj,action)
            except RuntimeError as e:assert e.args[1]==403
            else:raise AssertionError("read without a grant")
            target={k:obj[k] for k in ["id","source","revision","sha256"]}
            lab.api("plugins/permissions/change",{**target,"action":action,"allow":True,"confirm":True})
            restored=next(p for p in views.plugins() if p["id"]==app)
            assert not views.widget(restored,action)["settings"]["enabled"]
        print("PASS verified admin session, authorized reads and unavailable actions")


if __name__=="__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bin",default=DEFAULT,type=Path)
    os.umask(0o077)
    test(parser.parse_args().bin)
