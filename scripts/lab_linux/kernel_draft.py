#!/usr/bin/env python3
"""Exercise inline engine maintenance with three real Linux Nodes in an offline guest.

This fixture deliberately starts with two copies of Realm, one missing and no
route. It is separate from the pristine-OS one-paste acceptance test.
"""
from contextlib import ExitStack
from pathlib import Path
import argparse
import json
import os
import select
import subprocess
import tarfile
import tempfile

import journey as j
import lab
from ssh_journey import login

ROOT = "/home/lab/fixture"
NODES = ("entry-a", "entry-b", "entry-c")
ENTRY = 33640
DEST = "127.0.0.1:33641"


def put(vm, name, body, mode="0600"):
    path = ROOT+"/"+name
    lab.remote(vm, f"umask 077; cat > {path} && chmod {mode} {path} && chown lab:lab {path}",
               timeout=90, input=body, capture_output=True)
    j.require(j.ssh(vm, "sha256sum "+path).split()[0] == j.sha(body), "guest fixture checksum")


def wait_online(panel):
    def ready():
        directory = panel.api("kernels")
        if len(directory["nodes"]) != 3 or any(not n["supported"] for n in directory["nodes"]):
            return None
        return {node["id"]: next(item for item in node["items"] if item["driver"] == "realm")
                for node in directory["nodes"]}
    return j.wait(ready, "no authenticated inventory", timeout=60, interval=.6)


def stage(vm, packages, panel):
    # Files are private to this disposable, network-isolated guest. Running
    # each instance under a separate systemd unit permits restart checks.
    j.ssh(vm, "set -eu; mkdir "+ROOT+"; mount -t tmpfs -o size=384m,mode=700 tmpfs "+ROOT+"; chown lab:lab "+ROOT)
    put(vm, "hopaxis", (packages / "hopaxis-linux-arm64").read_bytes(), "0700")
    with tarfile.open(packages / "hopaxis-drivers-linux-arm64.tar.gz", "r:gz") as tf:
        put(vm, "realm", tf.extractfile("realm").read(), "0700")
    panel.catalog = {"nodes": [{"id": n, "name": "入口 " + n[-1].upper(), "pool": str(ENTRY),
                               "address": "127.0.0."+str(i+2), "bind": "127.0.0."+str(i+2)} for i,n in enumerate(NODES)]}
    panel.apply()
    for id in NODES:
        response = panel.api("nodes/"+id+"/enroll", {})
        put(vm, id+".token", response["token"].encode())
        realm = ROOT + ("/realm" if id!=NODES[-1] else "/missing")
        grant = " --kernel-actions install" if id == NODES[-1] else ""
        j.ssh(vm, "systemd-run -q --uid=lab --unit=fixture-"+id+" -- "+ROOT+
              "/hopaxis node --controller "+panel.manager+" --fingerprint "+panel.pin+
              " --token-file "+ROOT+"/"+id+".token --id "+id+" --data "+ROOT+"/"+id+
              " --realm "+realm+" --kernel-manifest "+panel.digest+grant)
    j.ssh(vm, "systemd-run -q --uid=lab --unit=fixture-echo -- /usr/bin/socat TCP4-LISTEN:33641,bind=127.0.0.1,reuseaddr,fork EXEC:/bin/cat")
    before = wait_online(panel)
    j.require([before[n]["state"] for n in NODES] == ["ready","ready","missing"], "wrong starting condition")
    return before


def live_data(vm):
    for i in range(2, 5):
        # Keep the upload side open until the full response is read. A
        # half-close is not part of the Realm echo contract.
        payload=os.urandom(65536)
        command=[lab.SSH, "-F", vm/"ssh_config", "vm",
                 f"exec timeout 12 socat STDIO TCP4:127.0.0.{i}:{ENTRY},bind=127.0.0.1"]
        with subprocess.Popen(command,stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.PIPE) as proc:
            proc.stdin.write(payload)
            proc.stdin.flush()
            reply=bytearray()
            while len(reply)<len(payload) and select.select([proc.stdout],[],[],9)[0]:
                block=os.read(proc.stdout.fileno(),65536-len(reply))
                if not block:
                    break
                reply.extend(block)
            proc.stdin.close()
            if payload!=reply:
                print("TCP failure at entry",i,"received",len(reply),
                      j.ssh(vm,"systemctl is-active fixture-echo; ss -Htln 'sport = :33640 or sport = :33641'"),flush=True)
                raise AssertionError("wrong TCP echo")
    return 3*65536


def exercise(panel, vm, result):
    page = panel.page
    loc = page.locator
    page.goto(panel.origin+"/admin#routes")
    page.reload(wait_until="networkidle")
    endpoint = panel.origin+"/api/v2"
    post = loc("#sheet [type=submit]")
    def field(key):
        return loc(f'#sheet [name="{key}"]:visible')
    def preview():
        with page.expect_response(endpoint+"/plans") as resp:
            post.click()
        j.require(resp.value.ok, "plan rejected")
        return resp.value.json()
    loc('[data-do="new-services"]:visible').first.click()
    field("template_name").fill("三入口独立转发")
    field("driver").select_option("realm")
    field("protocol").select_option("tcp")
    for i,id in enumerate(NODES):
        if i:
            loc('[data-do="add-path"]').click()
        field("entry").last.select_option(id)
    field("allow").fill(j.HOST)
    field("meter").select_option("entry")
    field("port").fill(str(ENTRY))
    field("target").fill(DEST)
    field("name").fill("合并落地")
    draft = preview()
    missing = draft["kernel_requirements"]
    j.require(len(missing)==1 and missing[0]["node"]==NODES[-1] and missing[0]["driver"]=="realm"
              and missing[0]["can_install"], "incorrect kernel requirements")
    j.require(len(draft["plan"]["routes"])==3, "expected three managed entries")
    j.expect(loc(".draft-kernel")).to_have_count(1)
    panel.shot("kernel-need")
    page.set_viewport_size({"width": 360, "height": 880})
    j.require(page.evaluate("document.querySelector('.sheet-body').scrollWidth<=document.querySelector('.sheet-body').clientWidth+2"),
              "narrow layout overflows")
    panel.shot("kernel-need-mobile")
    loc('[data-do="draft-kernel"][data-id="install"]').click()
    field("approved").check()
    panel.shot("kernel-consent")
    with page.expect_response(endpoint+"/plans",timeout=75000) as repeat:
        with page.expect_response(endpoint+"/kernels/apply") as applied:
            post.click()
        j.require(applied.value.ok, "kernel apply rejected")
        tasks = applied.value.json()["tasks"]
        j.require(len(tasks)==1 and tasks[0]["node"]==NODES[-1] and tasks[0]["action"]=="install",
                  "unexpected deployment scope")
        result["task"] = tasks[0]["id"]
    after = repeat.value.json()
    j.require(repeat.value.ok and after["id"]!=draft["id"] and after["plan"]==draft["plan"] and
              not after.get("kernel_requirements"), "automatic fresh preview changed paths or ports")
    j.expect(loc("#kernel-dependencies")).to_have_count(0)
    j.require(panel.api("state")["revision"]==1,"kernel operation auto-applied the business change")
    # A stale confirmation cannot be sent through a second tab after a new
    # installation. Only the new preview may be applied.
    stale=page.request.post(endpoint+"/plans/"+draft["id"]+"/apply",data={})
    j.require(stale.status==409, "old confirmation survived a kernel change")
    result["stale_approval_rejected"]=True
    panel.shot("kernel-replanned")
    loc('#sheet [data-do="back"]').click()
    j.expect(field("name")).to_have_value("合并落地")
    j.expect(field("target")).to_have_value(DEST)
    j.expect(field("port")).to_have_value(str(ENTRY))
    j.require(field("entry").evaluate_all("els=>els.map(x=>x.value)")==list(NODES),"entries were lost")
    result["draft_preserved"]=True
    final=preview()
    j.require(not final.get("kernel_requirements") and final["plan"]==draft["plan"], "draft changed")
    with page.expect_response(endpoint+"/plans/"+final["id"]+"/apply") as applied:
        post.click()
    j.require(applied.value.ok,"new preview was rejected")
    job=applied.value.json()["job"]["id"]
    def complete():
        current=panel.api("jobs/"+job)
        j.require(current["status"]!="failed","route activation failed")
        return current["status"]=="succeeded"
    try:
        j.wait(complete,"route activation deadline", timeout=90)
    except (AssertionError, TimeoutError):
        status = panel.api("state")
        print("Route diagnostics", [(node.get("id"), node.get("online"), node.get("revision"),
              node.get("last_seen"), node.get("diverged")) for node in status.get("nodes", [])], flush=True)
        try:
            print("Guest status", j.ssh(vm, "uptime; systemctl is-active fixture-entry-{a,b,c}; findmnt -no OPTIONS /",timeout=6), flush=True)
        except Exception as exc:
            print("Guest status unavailable", type(exc).__name__, flush=True)
        raise
    result["fresh_confirmation"]=True
    result["bytes"]=live_data(vm)
    inventory=wait_online(panel)
    j.require(all(inventory[n]["state"]=="ready" for n in NODES),"missing Realm after apply")
    j.require([inventory[n].get("managed",False) for n in NODES]==[False,False,True],"selected extra nodes")
    result["managed"]=[n for n in NODES if inventory[n].get("managed")]
    page.set_viewport_size({"width":1440,"height":950})
    page.reload(wait_until="networkidle")
    panel.shot("kernel-active")
    # Connection-affecting operations must still be separately authorized.
    for id,action in [(NODES[0],"repair"),(NODES[-1],"remove")]:
        denied=page.request.post(endpoint+"/kernels/preview",
                                 data={"action":action,"targets":[{"node":id,"driver":"realm"}]})
        j.require(denied.status in (403,409,422),"unauthorized kernel operation was offered")
    result["restricted_actions_blocked"]=True
    j.ssh(vm,"systemctl restart fixture-"+NODES[-1])
    j.wait(lambda: j.ssh(vm, f"ss -lntH 'sport = :{ENTRY}' | grep 127.0.0.4 || true"),"Realm restart",timeout=30)
    result["after_restart"]=live_data(vm)
    tasks=panel.api("kernels")["tasks"]
    j.require(len(tasks)==1 and tasks[0]["status"]=="succeeded","unexpected duplicate kernel operation")


def main():
    os.umask(0o077)
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--packages",type=Path,required=True)
    p.add_argument("--binary",type=Path,required=True)
    p.add_argument("--sha256",required=True)
    p.add_argument("--port",type=int,default=19535)
    args=p.parse_args()
    binary=args.binary.resolve()
    j.require(j.sha((args.packages/"SHA256SUMS").read_bytes())==args.sha256,"untrusted package")
    evidence=lab.ROOT/"evidence"/"kernel-draft"
    evidence.mkdir(parents=True,exist_ok=True,mode=0o700)
    j.guest_task("prepare")
    result={"passed":False,"manifest":args.sha256}
    try:
        with tempfile.TemporaryDirectory(dir=lab.ROOT) as work, ExitStack() as stack:
            tmp=Path(work)
            releases=tmp/"releases"
            subprocess.run([binary,"mirror","prepare","--from",args.packages.resolve(),"--to",releases,
                            "--version","dev","--sha256",args.sha256],check=True)
            pin=j.certificates(tmp)
            port=args.port
            vm=stack.enter_context(j.machine("kernel",tmp,port,32035))
            j.initial(vm,"kernel")
            password=stack.enter_context(j.controller(binary,tmp,port,releases,pin))
            origin=f"https://{j.HOST}:{port}"
            page=stack.enter_context(j.chrome(tmp,pin,origin))
            panel=j.Panel(page,origin,f"https://{lab.IP}:{port}",pin,args.sha256,evidence)
            login(panel,password)
            stage(vm,releases/"dev",panel)
            print("THREE NODES READY · Realm missing on entry-c",flush=True)
            try:
                exercise(panel,vm,result)
            except Exception:
                if not page.locator("input[type=password]:visible,#join-token").count():
                    panel.shot("failure")
                    print("Preview",page.locator("#sheet").inner_text()[:940],flush=True)
                raise
            result["passed"]=True
    finally:
        (evidence/"result.json").write_text(json.dumps(result,indent=2)+"\n")
        print(result,flush=True)


if __name__=="__main__":
    main()
