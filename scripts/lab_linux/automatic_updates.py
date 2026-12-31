#!/usr/bin/env python3
"""Default updates, offline. Only isolated Debian guests and locally labelled binaries."""
import argparse
import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile

import bbr
import journey
import lab

BASE = "v2.5.0"
NEXT = "v2.5.1"


def run_mode(panel, pin, binary, candidate, mode, args):
    with bbr.guest(panel, pin, binary, mode, args.drivers, version=BASE) as (run, _, vm, _):
        def check_install():
            cid=run("docker inspect -f '{{.Id}}' hopaxis-node")
            found=run("python3 -I -B /root/fixture/hopaxis-manage-linux.py docker node identify /etc/hopaxis/compose-node hopaxis-node")
            journey.require(cid==found,"installed image and update receipt differ")
            result=run("sh /root/fixture/setup-updates.sh docker node --project hopaxis-node --file /etc/hopaxis/compose-node/compose.yaml --apply")
            journey.require("无需再次授权" in result and run("docker inspect -f '{{.Id}}' hopaxis-node")==cid,
                            "repeat update enrollment must not recreate the node")
        def ready():
            state = panel.api("onboarding/" + mode)
            flags = state.get("drivers", [])
            return (state if state.get("online") and "updates-v1" in flags and
                    ("docker-updates-v1" in flags) == (mode == "compose") else None)
        first = journey.wait(ready, "no automatic update permission", timeout=35)
        online_key = first["node_key"]
        print("PASS",mode,"automatically connected",flush=True)
        run("mkdir -p /opt/updates/" + NEXT)
        run("cat > /opt/updates/" + NEXT + "/hopaxis-linux-arm64",input=candidate.read_bytes())
        if mode=="compose":
            check_install()
            run(f"""cd /opt/updates/{NEXT}
chmod 755 hopaxis-linux-arm64
cp /root/fixture/gost /root/fixture/realm .
{bbr.IMAGE.replace('version="dev"', 'version="'+NEXT+'"').replace("hopaxis:dev","ghcr.io/loong1996/hopaxis:"+NEXT[1:])}
sha256sum hopaxis-docker-linux-arm64.tar.gz > SHA256SUMS
echo HOPAXIS_PACKAGE_DIR=/opt/updates >/var/lib/hopaxis-updates/hopaxis-node/node/source.env
systemctl restart hopaxis-update-hopaxis-node-node
""")
        elif mode=="native":
            run(f"""cd /opt/updates/{NEXT}
sha256sum hopaxis-linux-arm64 >SHA256SUMS
mkdir -p /etc/systemd/system/hopaxis-node.service.d
printf '[Service]\\nEnvironment=HOPAXIS_PACKAGE_DIR=/opt/updates\\n' >/etc/systemd/system/hopaxis-node.service.d/60-lab.conf
systemctl daemon-reload
systemctl restart hopaxis-node
""")
        else:
            # Only add the local package source. The image already has the
            # supervisor. No update flag or host service is supplied here.
            run(f"""cd /opt/updates/{NEXT}
sha256sum hopaxis-linux-arm64 >SHA256SUMS
docker stop -t 8 hopaxis-node
docker run --name offline --network host --read-only --cap-drop ALL --security-opt no-new-privileges \
    -v hopaxis-node-data:/data -v /opt/updates:/opt/updates:ro \
    -e HOPAXIS_PACKAGE_DIR=/opt/updates -d ghcr.io/loong1996/hopaxis:{BASE[1:]} node --id docker \
    --controller https://{lab.IP}:{panel.port} --fingerprint {pin}
""")
        def fresh():
            state=ready()
            if not state or state["last_seen"]<=first["last_seen"]:
                return False
            if mode=="compose":
                status=json.loads(run("cat /var/lib/hopaxis-updates/hopaxis-node/node/mailbox/status.json"))
                return status["phase"]=="idle"
            return True
        journey.wait(fresh,"reconnect",timeout=50)
        for action, version in (("upgrade", NEXT),("rollback",BASE)):
            seen={v["id"] for v in panel.api("maintenance")}
            payload={"nodes":[mode],"action":action}
            if action=="upgrade":
                payload["version"]=version
            panel.api("maintenance",payload)
            def receipt():
                return next((v for v in panel.api("maintenance") if v["id"] not in seen and v["status"]!="pending"), None)
            item=journey.wait(receipt,"no maintenance receipt",timeout=105)
            if item["status"]!="succeeded" and mode=="compose":
                print(run("journalctl -u hopaxis-update-hopaxis-node-node -n 12 --no-pager"))
                print(run("cat /var/lib/hopaxis-updates/hopaxis-node/node/mailbox/status.json"))
            journey.require(item["status"]=="succeeded",item.get("result"))
            after=journey.wait(ready,"capability disappeared",timeout=30)
            journey.require(after["node_key"]==online_key and after["version"]==version,"version or identity changed")
            if mode=="compose":
                data=json.loads(run("docker inspect hopaxis-node"))[0]
                check_install()
                journey.require(data["Config"]["Labels"]["org.opencontainers.image.version"]==version,"wrong image")
                journey.require(data["HostConfig"]["ReadonlyRootfs"] and data["HostConfig"]["CapDrop"]==["ALL"],"container changed")
            print("PASS",mode,action,version,"enrollment retained",flush=True)
        if mode=="compose":
            # Exercise the real local maintenance helper in the guest. Run
            # only on the disposable volume created here, without host mounts.
            journey.require(vm.parent==lab.VMS and vm.name.startswith("bbr-"),"not an isolated guest")
            run("""docker stop -t 10 hopaxis-node
cd /root/fixture
args='/etc/hopaxis/compose-node hopaxis-node'
cli='python3 -I -B hopaxis-manage-linux.py docker node'
printf 'uninstall hopaxis-node node\\n' | script -qec "$cli uninstall $args" /dev/null
test -f /etc/hopaxis/.node-install/removed
printf 'reinstall hopaxis-node node\\n' | script -qec "$cli reinstall $args" /dev/null
test ! -e /etc/hopaxis/.node-install/removed
docker start hopaxis-node
$cli resume-updates $args
""")
            check_install()
            final=journey.wait(fresh,"reinstalled node did not reconnect",timeout=50)
            journey.require(ready()["node_key"]==online_key and final,"reinstall changed identity")
            print("PASS",mode,"reinstall kept image, identity, permissions and update channel",flush=True)


def main():
    cli=argparse.ArgumentParser(description=__doc__)
    cli.add_argument("--mode", choices=("native","docker","compose","all"), default="all")
    cli.add_argument("--drivers",type=Path)
    args=cli.parse_args()
    modes=["native","docker","compose"] if args.mode=="all" else [args.mode]
    if args.mode!="native" and not args.drivers:
        cli.error("Docker requires --drivers")
    lab.ROOT.mkdir(parents=True,exist_ok=True)
    with tempfile.TemporaryDirectory(dir=lab.ROOT) as tmp:
        work=Path(tmp)
        (work/"public").mkdir()
        binary=work/"hopaxis-linux-arm64"
        candidate=work/"candidate"
        linux=dict(GOOS="linux",GOARCH="arm64")
        for dest,version,target in [(binary,BASE,linux),(candidate,NEXT,linux),(work/"ctl",NEXT,{})]:
            subprocess.run(["go","build","-p","2","-trimpath","-mod=readonly","-ldflags=-s -w -X main.version="+version,
                            "-o",dest,"./cmd/hopaxis"],env=dict(os.environ,GOPROXY="off",CGO_ENABLED="0",**target),
                            cwd=journey.REPO,check=True)
        pin=journey.certificates(work)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1",0))
            port=sock.getsockname()[1]
        with journey.controller(work/"ctl",work,port,work/"public",pin) as password:
            panel=bbr.Panel(port,work/"ca.crt",password,modes)
            for mode in modes:
                run_mode(panel,pin,binary,candidate,mode,args)


if __name__=="__main__":
    main()
