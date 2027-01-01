#!/usr/bin/env python3
"""Use one real HTTPS controller as the only reachable host for a clean Debian VM.

The controller imports a pinned package via the live console. The upstream
serves only selected public release files and stops before the VM is created.
Guest request evidence is derived from the unmodified installer's progress
lines, with separate anonymous HTTPS byte checks from that same guest.
The fallback case also verifies that a controller's public CA is never
delegated to the preferred mirror, even if both present the same certificate.
"""
import argparse
from contextlib import contextmanager, ExitStack
from datetime import datetime, timezone
import http.server
import json
import os
from pathlib import Path
import re
import secrets
import shlex
import ssl
import subprocess as sp
import sys
import tempfile
import threading

sys.dont_write_bytecode = True
import journey as j
import lab
import private_ca
from relay_journey import verified_release
from ssh_journey import login


def stamp():
    return datetime.now(timezone.utc).isoformat()


def assets(mode):
    names = {"SHA256SUMS", "join-node.sh"}
    if mode in ("compose", "docker"):
        names.update({"load-image.sh", "hopaxis-docker-linux-arm64.tar.gz"})
    else:
        names.update({"install.sh", "hopaxis-linux-arm64", "hopaxis-node.service"})
    if mode == "drivers":
        names.add("hopaxis-drivers-linux-arm64.tar.gz")
    return names


@contextmanager
def upstream(work, port, folder, allowed, events, path):
    class Handler(http.server.BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def do_GET(self):
            prefix = path + "/dev/"
            filename = self.path.removeprefix(prefix)
            if (self.path != prefix + filename or filename not in allowed or
                    self.headers.get("Authorization") or self.headers.get("Cookie")):
                events.append({"rejected": True})
                self.send_error(403)
                return
            source = folder / filename
            if source.is_symlink() or not source.is_file():
                events.append({"missing": filename})
                self.send_error(404)
                return
            data = source.read_bytes()
            self.send_response(200)
            self.send_header("Content-Type", "application/octet-stream")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
            events.append({"path": self.path, "method": "GET", "status": 200,
                           "bytes":len(data), "sha256":j.sha(data)})

    with http.server.ThreadingHTTPServer((j.HOST, port), Handler) as srv:
        tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        tls.load_cert_chain(work / "mirror.crt", work / "mirror.key")
        srv.socket = tls.wrap_socket(srv.socket, server_side=True)
        thread = threading.Thread(target=srv.serve_forever, daemon=True)
        thread.start()
        try:
            yield
        finally:
            srv.shutdown()
            thread.join(timeout=4)


@contextmanager
def controller(binary, work, port, primary_path, builtin):
    mirror = work / "mirror" if builtin else work
    mirror.mkdir(exist_ok=True)
    pin = j.certificates(mirror)
    env = {k:v for k,v in os.environ.items() if not k.startswith("HOPAXIS_")}
    env["HOPAXIS_NODE_PACKAGE_CA_FILE"] = str(mirror / "ca.crt")
    args = [binary, "controller", "--profile", "full",
            "--listen", f"{j.HOST}:{port}", "--advertise", f"https://{lab.IP}:{port}",
            "--data", work/"data", "--node-package-dir", work/"packages",
            "--node-package-sources", f"https://{j.HOST}:{port+1}{primary_path}"]
    if not builtin:
        args.extend(["--tls-cert", work/"controller.crt", "--tls-key", work/"controller.key"])
    log = work/"controller.log"
    with log.open("ab") as out, sp.Popen(args, cwd=work, env=env, stdout=out, stderr=out) as proc:
        try:
            def ready():
                j.require(proc.poll() is None, "temporary controller exited")
                return ("公钥指纹".encode() if builtin else pin.encode()) in log.read_bytes()
            j.wait(ready, "controller fingerprint mismatch")
            public_ca = ""
            if builtin:
                ca = work / "data/controller-ca.pem"
                pin = private_ca.verified_leaf(ca, port, j.HOST)
                j.require(pin.encode() in log.read_bytes() and private_ca.verified_leaf(ca,port,lab.IP)==pin,
                          "fallback endpoints must share a valid leaf")
                public_ca = ca.read_text().strip()
                (work / "ca.crt").write_text(public_ca + "\n")  # Host-side Playwright only.
            yield (work/"data/admin-password").read_text().strip(), pin, public_ca, mirror
        finally:
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=12)
                except sp.TimeoutExpired:
                    proc.kill()
                    proc.wait()


@contextmanager
def machine(work, port, published, mode):
    name = "cache-" + secrets.token_hex(5)
    vm = lab.VMS/name
    args = ["create", name, "--allow", str(port), "--publish", f"{published}:{j.ENTRY}",
            "--ca", work/"ca.crt"]
    if mode in ("compose","docker"):
        args.extend(["--docker", "--memory", "1536"])
    try:
        j.guest_task(*args)
        yield vm
    finally:
        if (vm/"instance.json").is_file():
            j.guest_task("destroy", name, "--force")


def prefetch(panel, mode, second=False, primary="", probe=False):
    page = panel.page
    loc = page.locator
    data = panel.api("node-packages")
    j.require(data["capabilities"]["cache"] and not data["capabilities"]["local"],
              "test requires writable cache only")
    if not second and (not primary or probe):
        j.require(not data["releases"] and not data["cache"], "cache not initially empty")
        page.goto(panel.origin + "/admin#node-packages")
        page.reload(wait_until="networkidle")
        loc('[data-do="pkg-settings"]').click()
        loc("#sheet [name=version]").fill("dev")
        loc("#sheet [name=digest]").fill(panel.digest)
        loc("#sheet [name=public_url]").fill(panel.manager)
        if primary:
            loc("#sheet [name=prefer_mirrors]").check()
        j.expect(loc("#sheet [name=mirror_only]")).to_be_checked()
        loc("#sheet [name=confirm]").check()
        loc("#sheet [type=submit]").click()
        j.expect(loc("#sheet")).not_to_be_visible()
    prior = data.get("job",{}).get("id")
    action = "test" if probe else "prepare"
    loc(f'[data-do="pkg-action"][data-id="{action}"]').click()
    loc("#sheet [name=amd64]").uncheck()
    loc("#sheet [name=arm64]").check()
    if mode == "drivers":
        loc("#sheet [name=drivers]").check()
    if mode in ("docker", "compose"):
        loc("#sheet [name=native]").uncheck()
        loc("#sheet [name=docker]").check()
    loc("#sheet [type=submit]").click()
    j.expect(loc("#sheet-title")).to_have_text("核对分发操作")
    loc("#sheet [name=confirm]").check()
    panel.shot("probe-approval" if probe else "prefetch-reuse" if second else "prefetch-approval")
    loc("#sheet [type=submit]").click()
    j.expect(loc("#sheet")).not_to_be_visible()

    def complete():
        response = panel.api("node-packages")
        job = response.get("job",{})
        if not job or job.get("id") == prior:
            return False
        j.require(job["status"] not in ("cancelled","failed","interrupted"), "package task failed")
        return response if job["status"]=="succeeded" else False
    data = j.wait(complete,"package preparation timeout",60)
    j.expect(loc('#pkg-job')).to_contain_text("已完成")
    if probe:
        j.require(not data["cache"] and data["releases"][0]["kind"]=="remote" and
                  data["releases"][0]["mirrors"]==[primary],"unverified primary")
        return {"action":action,"status":data["job"]["status"],"mirrors":[primary]}
    root = panel.manager+"/node-packages/"+panel.digest
    result = next(r for r in data["releases"] if r["kind"]=="cache")
    expected = [primary,root] if primary else [root]
    chosen = data["releases"][0]
    j.require(chosen["mirrors"]==expected and chosen["kind"]==("remote" if primary else "cache"),
              "wrong release order for this installation")
    j.require(result["mirrors"]==expected and result["version"]=="dev" and
              result["digest"]==panel.digest and not result["allow_official"],
              "unexpected cache source")
    capability = "native" if mode=="fallback" else mode if mode in ("native","drivers") else "docker"
    j.require(result[capability]==["arm64"],"wrong cached architecture or components")
    if second:
        j.require(data["job"]["reused"]==len(result["files"])+1 and
                  not data["job"].get("failures"),"cache attempted a network retry")
    panel.shot("cache-reused" if second else "cache-verified")
    return {"action":data["job"]["action"],"status":data["job"]["status"],
            "reused":data["job"]["reused"],"verified_files":sorted(result["files"]),
            "driver_versions":result.get("driver_versions",{}),"bytes":data["cache"][0]["bytes"]}


def copy(panel, mode, primary="", public_ca=""):
    page = panel.page
    panel.apply()
    page.goto(panel.origin + "/admin#resources")
    page.reload(wait_until="networkidle")
    page.locator(f'[data-do="enroll"][data-id="{j.ID}"]:visible').first.click()
    j.expect(page.locator("[name=manager]")).to_have_value(panel.manager)
    j.expect(page.locator("[name=source]")).to_have_value("auto")
    if primary:
        page.locator("[name=localTunnel]").check()
    if mode == "drivers":
        page.locator("[name=withDrivers]").check()
    if mode in ("docker","compose"):
        page.locator("[name=deploy]").select_option(mode)
    button = page.locator('[data-do="copy"][data-id="join-recipe"]')
    j.expect(button).to_be_enabled()
    button.scroll_into_view_if_needed()
    panel.shot("cache-wizard")
    shown = page.locator("#join-recipe").input_value()
    button.click()
    j.wait(lambda:page.evaluate("navigator.clipboard.readText()")==shown,"clipboard mismatch",5)
    command = page.evaluate("navigator.clipboard.readText()")
    base = panel.manager+"/node-packages/"+panel.digest
    if primary:
        base = primary + "," + base
        j.require(command.count("-----BEGIN CERTIFICATE-----")==1 and
                  ("download_root='" + public_ca + "'") in command and
                  ("HOPAXIS_PANEL_ORIGIN='" + panel.manager + "'") in command,
                  "missing or mis-scoped controller CA")
    j.require(command==shown and panel.pin in command and panel.digest in command and
              f"HOPAXIS_MIRRORS='{base}'" in command and "HOPAXIS_MIRROR_ONLY=1" in command and
              "/approved" not in command and not any(host in command for host in j.BLOCKED) and
              "PRIVATE KEY" not in command, "cached command changed or selected an unapproved source")
    return command


def guest_hash(vm, url, public_ca=""):
    trust = "--cacert /dev/stdin " if public_ca else ""
    pem = " <<'END_OF_PUBLIC_CA'\n"+public_ca+"\nEND_OF_PUBLIC_CA" if public_ca else ""
    request = ("set -eu; tmp=$(mktemp); trap 'rm -f \"$tmp\"' EXIT; "
               "curl -q -fsS --proto '=https' --max-time 60 -o \"$tmp\" " +
               trust + shlex.quote(url) + pem + "\nsha256sum <\"$tmp\"")
    return j.ssh(vm,request,timeout=70).split()[0]


def start_primary(vm, panel, port, primary, public_ca, results):
    # Within this disposable, NIC-less guest only. Both candidate URLs reach
    # the SAME valid certificate, manifest and files. A leaked trust anchor
    # would make the first candidate succeed and suppress the expected retry.
    j.require(port>=1024 and port<65535 and panel.manager==f"https://{lab.IP}:{port}",
              "incorrect isolated controller")
    results["original_trust_store"] = private_ca.store_hash(vm)
    j.ssh(vm,f"systemd-run -q --uid=lab --unit=fixture-cache-loopback -- /usr/bin/socat "
             f"TCP4-LISTEN:{port+1},bind=127.0.0.1,reuseaddr,fork TCP4:{lab.IP}:{port}")
    j.wait(lambda: j.ssh(vm,f"ss -H -lnt 'sport = :{port+1}'"),
           "fixture loopback endpoint did not start",8)
    private_ca.untrusted_by_os(vm,"curl",panel.manager)
    private_ca.untrusted_by_os(vm,"curl",f"https://127.0.0.1:{port+1}")
    j.require(guest_hash(vm,primary+"/dev/SHA256SUMS",public_ca)==panel.digest,
              "cannot verify the primary's leaf, path and bytes independently")
    results["same_leaf_and_manifest"] = True
    results["embedded_controller_ca"] = True
    results["guest_ca_preinstalled"] = False


def verify_guest_downloads(vm, panel, mode, stream, manifest, primary="", public_ca=""):
    # Record only known public paths. Never write the PTY or token to disk.
    expected = assets(mode)
    root = panel.manager+"/node-packages/"+panel.digest
    matches = []
    rejected = []
    text = stream.decode("utf-8","replace").replace("\r","\n")
    for line in text.splitlines():
        first = re.fullmatch(r"下载 (SHA256SUMS|join-node\.sh) · (https://\S+) · 第 [0-9]+ 次",line)
        rest = re.fullmatch(r"下载 (https://\S+) \(尝试 [0-9]+/3\)",line)
        if first:
            source,name = first[2],first[1]
        elif rest:
            source,_,name = rest[1].partition("/dev/")
        else:
            continue
        j.require(name in expected and source in ([primary,root] if primary else [root]),
                  "unexpected download URL")
        if source==primary:
            rejected.append(name)
        else:
            if primary:
                j.require(name in rejected,"preferred mirror was not tried before the controller")
            matches.append(name)
    j.require(matches[:2]==["SHA256SUMS","join-node.sh"] and set(matches)==expected,
              "the installer did not report the complete cached download sequence")
    if primary:
        j.require(set(rejected)==expected and "curl: (60)" in text and "TLS 验证失败" in text,
                  "did not reject the private chain on the primary origin")
    results = []
    for name in dict.fromkeys(matches):
        url = root+"/dev/"+name
        actual = guest_hash(vm,url,public_ca)
        j.require(actual==manifest[name],"anonymous guest download differed from approved bytes")
        results.append({"path":url.removeprefix(panel.manager), "method":"GET",
                        "reported_by_installer":True,"anonymous_recheck_sha256":actual,
                        "untrusted_primary_attempts":rejected.count(name)})
    return results


def run_case(args, binary, releases, mode):
    evidence = lab.ROOT/"evidence"/("cache-"+mode)
    evidence.mkdir(exist_ok=True,parents=True,mode=0o700)
    raw = (releases/"dev/SHA256SUMS").read_bytes()
    j.require(j.sha(raw)==args.sha256,"independent manifest mismatch")
    manifest = {name.lstrip("*").removeprefix("./"):checksum
                for checksum,name in (line.split() for line in raw.decode().splitlines() if line.strip())}
    manifest["SHA256SUMS"] = args.sha256
    allowed = assets(mode)
    if mode=="drivers":
        allowed.add("hopaxis-drivers.json")
    results = {"case":"cache-"+mode,"manifest":args.sha256,"passed":False,
               "controller_port":args.port,"guest_allowed_ports":[args.port],"prefetch_requests":[],"started":stamp()}
    print("Preparing controller cache for",mode,flush=True)
    try:
        with tempfile.TemporaryDirectory(prefix="cache-", dir=lab.ROOT) as folder, ExitStack() as stack:
            work = Path(folder)
            builtin = mode=="fallback"
            source_path = "/node-packages/"+args.sha256 if builtin else "/approved"
            primary = f"https://{j.HOST}:{args.port+1}{source_path}" if builtin else ""
            origin = f"https://{j.HOST}:{args.port}"
            manager = f"https://{lab.IP}:{args.port}"
            password,pin,public_ca,mirror = stack.enter_context(
                controller(binary,work,args.port,source_path,builtin))
            page = stack.enter_context(j.chrome(work,pin,origin))
            panel = j.Panel(page,origin,manager,pin,args.sha256,evidence)
            login(panel,password)
            with upstream(mirror,args.port+1,releases/"dev",allowed,results["prefetch_requests"],source_path):
                if builtin:
                    results["probe"] = prefetch(panel,mode,primary=primary,probe=True)
                results["prepared"] = prefetch(panel,mode,primary=primary)
            results["upstream_stopped"] = stamp()
            events = results["prefetch_requests"]
            rounds = 2 if builtin else 1
            j.require(sorted(item.get("path","").split("/")[-1] for item in events)==sorted(list(allowed)*rounds)
                      and all(item.get("status")==200 and
                      manifest.get(item["path"].split("/")[-1])==item["sha256"] for item in events),
                      "unexpected upstream request or digest")
            results["second_prepare"] = prefetch(panel,mode,True,primary)
            print("Upstream stopped, verified cache reused. Booting a clean isolated guest.",flush=True)
            vm = stack.enter_context(private_ca.machine("fallback",args.port,args.publish) if builtin
                                     else machine(work,args.port,args.publish,mode))
            results["initial"] = j.initial(vm,"curl" if builtin else mode)
            results["guest_created"] = stamp()
            j.ssh(vm,f"if curl -q -fsS --max-time 2 https://{lab.IP}:{args.port+1}/approved/dev/SHA256SUMS >/dev/null 2>&1; then exit 1; fi")
            if builtin:
                start_primary(vm,panel,args.port,primary,public_ca,results)
            command = copy(panel,mode,primary,public_ca)
            results["clipboard_sha256"] = j.sha(command.encode())
            terminal = j.Terminal(vm,command,mode)
            try:
                j.require(terminal.confirm(pin)==terminal.token_prompt,"no hidden prompt after controller pin verification")
                terminal.hidden(panel.issue())
                for _ in range(3):
                    terminal.clean(lab.remote(vm,"cat /proc/[0-9]*/cmdline /proc/[0-9]*/environ 2>/dev/null || :",
                                              capture_output=True,timeout=6).stdout)
                j.require(terminal.read(terminal.prompt,terminal.token_prompt,timeout=150)==terminal.prompt and
                          terminal.finish()==0,"unexpected installation response")
                j.inspect_logs(vm,terminal,mode in ("docker","compose"),work)
                terminal.clean(command.encode())
                (evidence/"command.txt").write_bytes(command.encode())
                results["hidden_inputs"]=len(terminal.secrets)
                _,results["heartbeat"]=panel.online(mode=="drivers")
                _,results["runtime"]=j.local_status(vm,mode in ("docker","compose"),mode=="compose")
                panel.route()
                results["forwarded_bytes"]=j.echo(vm,args.publish)
                results["downloads"]=verify_guest_downloads(vm,panel,mode,terminal.data,manifest,primary,public_ca)
                if builtin:
                    private_ca.temporary_files_clean(vm,public_ca)
                    private_ca.untrusted_by_os(vm,"curl",panel.manager)
                    results["final_trust_store"]=private_ca.store_hash(vm)
                    j.require(results["final_trust_store"]==results["original_trust_store"],
                              "changed OS trust store")
                    results["temporary_files_removed"]=True
                results["secret_checks"]=["clipboard","terminal","guest argv and environment","logs","history"]
            except Exception:
                print("Last redacted installer messages",terminal.safe_tail(),flush=True)
                raise
            finally:
                terminal.close()
        results["passed"]=True
    finally:
        results["finished"]=stamp()
        (evidence/"result.json").write_text(json.dumps(results,ensure_ascii=False,indent=2)+"\n")
    print("PASS",mode,"anonymous cache only, authenticated heartbeat and real TCP forwarding",flush=True)


if __name__=="__main__":
    os.umask(0o077)
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary",type=Path)
    parser.add_argument("--packages",type=Path,required=True)
    parser.add_argument("--sha256",required=True)
    parser.add_argument("--port",type=int,default=19480)
    parser.add_argument("--publish",type=int,default=33232)
    parser.add_argument("--mode",choices=["drivers","native","docker","compose","fallback"],action="append")
    opts=parser.parse_args()
    j.require(1024<=opts.port<=65534 and 1024<=opts.publish<=65535 and opts.publish not in {opts.port,opts.port+1},"invalid lab ports")
    with verified_release(opts) as (controller_binary,verified):
        for chosen in opts.mode or ["drivers"]:
            run_case(opts,controller_binary,verified,chosen)
