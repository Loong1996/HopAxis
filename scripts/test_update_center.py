#!/usr/bin/env python3
"""Exercise actual releases compiled from this checkout, with isolated Linux
containers, a private CA and ephemeral local Compose projects. No registry,
GitHub, production service, systemd instance or external target is needed.
Two distinct versions of *the same test source* are used, never published.
"""
import argparse
import gzip
import hashlib
import http.cookiejar
import json
import os
from pathlib import Path
import secrets
import shutil
import socket
import ssl
import subprocess
import tempfile
import time
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
ENV = {k: v for k, v in os.environ.items() if k != "TEST_PIN" and not k.startswith(("HOPAXIS_", "COMPOSE_"))}
ENV.update(GOPROXY="off", PYTHONDONTWRITEBYTECODE="1", CGO_ENABLED="0")
PREFIX = "hopaxis-accept-" + secrets.token_hex(6)
REGISTRY = "ghcr.io/loong1996/hopaxis:"
BROKEN = "v2.9999.9997"


def run(*args, cwd=ROOT, stdin=None, ok=True, env=ENV, timeout=180):
    r = subprocess.run(args, input=stdin, cwd=cwd, env=env, text=True, capture_output=True, timeout=timeout)
    if ok and r.returncode:
        raise RuntimeError(f"{args[:4]} returned {r.returncode} {r.stderr[-1100:]}")
    return r.stdout.strip()


def wait(test, timeout=45, label="wait"):
    end = time.monotonic()+timeout
    last = ""
    while time.monotonic()<end:
        try:
            value = test()
            if value:
                return value
        except (OSError, urllib.error.URLError, ConnectionError) as exc:
            last = str(exc)[:200]
        time.sleep(.4)
    raise RuntimeError(f"Timed out: {label} {last}")


def hostarch():
    return {"aarch64":"arm64","arm64":"arm64","x86_64":"amd64","amd64":"amd64","armv7l":"armv7"}[
        run("docker","info","--format","{{.Architecture}}")]


def build(work, arch, first, second, supplied):
    directory=work/"image"
    directory.mkdir()
    (directory/"empty").mkdir()
    # Keep one real stream open while the controller is recreated. Its echo
    # server is internal to this Compose network and has no published ports.
    source=work/"echo.go"
    source.write_text("""package main
import ("io";"net")
func main(){
    udp,e:=net.ListenPacket("udp4",":8080"); if e!=nil {panic(e)}
    go func(){ b:=make([]byte,8192);for{n,p,e:=udp.ReadFrom(b);if e!=nil{return};udp.WriteTo(b[:n],p)} }()
    tcp,e:=net.Listen("tcp4",":8080");if e!=nil{panic(e)}
    for { c,e:=tcp.Accept();if e!=nil{return};go func(){defer c.Close();io.Copy(c,c)}() }
}
""")
    env=dict(ENV,GOOS="linux",GOARCH="arm" if arch=="armv7" else arch,GOARM="7")
    run("go","build","-trimpath","-buildvcs=false","-o",directory/"echo",source,env=env,timeout=240)
    (directory/"Dockerfile").write_text("""FROM scratch
ARG VERSION
ARG TEST_OWNER
LABEL io.hopaxis.acceptance=$TEST_OWNER
LABEL org.opencontainers.image.version=$VERSION org.opencontainers.image.source="https://github.com/Loong1996/HopAxis"
COPY --chown=65532:65532 empty/ /data/
COPY --chmod=0755 binary /usr/local/bin/hopaxis
COPY --chmod=0755 echo /echo
ENV HOPAXIS_DATA=/data TMPDIR=/data PATH=/usr/local/bin
USER 65532:65532
VOLUME ["/data"]
ENTRYPOINT ["/usr/local/bin/hopaxis"]
""")
    paths={}
    if supplied:
        paths={k:supplied/k for k in ("host","start","end")}
    else:
        for key,v in (("host",first),("start",first),("end",second)):
            paths[key]=work/key
            env=ENV.copy()
            if key!="host":
                env.update(GOOS="linux",GOARCH="arm" if arch=="armv7" else arch,GOARM="7")
            run("go","build","-p","2","-trimpath","-buildvcs=false","-ldflags",
                f"-s -w -X main.version={v}","-o",paths[key],"./cmd/hopaxis",env=env,timeout=420)
    assert run(paths["host"],"version")==first
    base=PREFIX+":start"
    pkgs=work/"packages"
    release=pkgs/second
    release.mkdir(parents=True)
    binary=release/("hopaxis-linux-"+arch)
    shutil.copy2(paths["end"],binary)
    package=release/("hopaxis-docker-linux-"+arch+".tar.gz")
    for v,img,exe in [(first,base,"start"),(second,REGISTRY+second[1:],"end")]:
        shutil.copy2(paths[exe],directory/"binary")
        run("docker","buildx","build","--network","none","--provenance=false","--build-arg","VERSION="+v,"--build-arg","TEST_OWNER="+PREFIX,
            "--tag",img,*(["--load"] if v==first else ["--output","type=docker,dest="+str(work/"image.tar")]),".",cwd=directory)
    with (work/"image.tar").open("rb") as f,gzip.open(package,"wb",compresslevel=1) as g:
        shutil.copyfileobj(f,g)
    (release/"SHA256SUMS").write_text("".join(hashlib.sha256(p.read_bytes()).hexdigest()+"  "+p.name+"\n" for p in [binary,package]))
    (release/"notes.md").write_text("HopAxis local fixture <b>literal</b>")
    return paths["host"],base,pkgs


def broken_release(work, arch):
    """A local fixture identifies itself correctly but exits during startup."""
    program = work/"broken.go"
    program.write_text('package main\nimport ("os";"fmt")\nfunc main(){ if len(os.Args)==2 && os.Args[1]=="version" {fmt.Println("'+BROKEN+'");return}; os.Exit(61) }\n')
    folder=work/"packages"/BROKEN
    folder.mkdir()
    binary=folder/("hopaxis-linux-"+arch)
    env=dict(ENV,GOOS="linux",GOARCH="arm" if arch=="armv7" else arch,GOARM="7")
    run("go","build","-trimpath","-buildvcs=false","-o",binary,program,env=env)
    shutil.copy2(binary,work/"image/binary")
    dump=work/"failure-image.tar"
    run("docker","buildx","build","--network","none","--provenance=false","--build-arg","VERSION="+BROKEN,"--build-arg","TEST_OWNER="+PREFIX,
        "--tag",REGISTRY+BROKEN[1:],"--output","type=docker,dest="+str(dump),".",cwd=work/"image")
    archive=folder/("hopaxis-docker-linux-"+arch+".tar.gz")
    with dump.open("rb") as src,gzip.open(archive,"wb") as dst:
        shutil.copyfileobj(src,dst)
    (folder/"SHA256SUMS").write_text("".join(hashlib.sha256(p.read_bytes()).hexdigest()+"  "+p.name+"\n" for p in [binary,archive]))


def fixture(root, prefix, image, pkgs, mode, panel=None):
    models={"name":prefix,"services":{},"volumes":{"controller":{},"node":{}}}
    for role in ("controller","node"):
        env={"HOPAXIS_PACKAGE_DIR":"/versions"}
        extra={}
        cmd=[role]
        if role=="controller":
            cmd+=["--listen",":9800"]
            extra["ports"]=["127.0.0.1::9800"]
        else:
            extra["ports"]=["127.0.0.1::21001/tcp","127.0.0.1::21001/udp"]
            env.update(HOPAXIS_NODE_ID="edge",HOPAXIS_CONTROLLER="https://controller:9800",
                HOPAXIS_TOKEN_FILE="/data/enrollment-token",HOPAXIS_FINGERPRINT="${TEST_PIN:-}")
        volumes=[role+":/data",str(pkgs)+":/versions:ro"]
        if panel and role=="controller":
            env.update(HOPAXIS_RELEASE_DIR="/release",HOPAXIS_SUMS_VERSION=panel,
                       HOPAXIS_ALLOW_OFFICIAL_PACKAGES="0",
                       HOPAXIS_SUMS_SHA256=hashlib.sha256((pkgs/panel/"SHA256SUMS").read_bytes()).hexdigest())
            volumes.append(str(pkgs)+":/release:ro")
        if panel and role=="node":
            # No offline release tree, no registry proxy or GitHub path.
            env.pop("HOPAXIS_PACKAGE_DIR")
            env.update(HTTPS_PROXY="http://127.0.0.1:1", NO_PROXY="controller")
            volumes=[role+":/data"]
        if mode=="docker":
            # The parent directory is private and temporary. UID 65532 on the
            # Docker VM must be able to write a receipt into the child dir.
            shared=root/("mailbox-"+role)
            shared.mkdir()
            shared.chmod(0o777)
            env["HOPAXIS_UPDATE_BRIDGE"]="/run/hopaxis-update"
            volumes.append(str(shared)+":/run/hopaxis-update")
        else:
            env["HOPAXIS_ALLOW_UPDATES"]="1"
        models["services"][role]={"image":image,"volumes":volumes,"pull_policy":"never",
            "command":cmd,"environment":env,"cap_drop":["ALL"],"read_only":True,
            "security_opt":["no-new-privileges:true"],**extra}
    models["services"]["echo"]={"image":image,"entrypoint":["/echo"],"pull_policy":"never",
        "cap_drop":["ALL"],"read_only":True,"security_opt":["no-new-privileges:true"]}
    file=root/"compose.yaml"
    file.write_text(json.dumps(models))
    file.chmod(0o600)
    return file


class Trial:
    def __init__(self, root, mode, exe, image, pkgs, panel=None):
        self.panel=panel
        self.project=PREFIX+"-"+mode
        self.root=root
        self.mode=mode
        self.exe=exe
        self.pkgs=pkgs
        self.file=fixture(root,self.project,image,pkgs,mode,panel)
        self.services=[]
        self.client=None

    def compose(self,*args,**kw):
        return run("docker","compose","-p",self.project,"-f",self.file,*args,cwd=self.root,**kw)

    def base(self):
        return "https://"+self.compose("port","controller","9800")

    def request(self, path, obj=None):
        req=urllib.request.Request(self.url+"/api/v2/"+path,
            None if obj is None else json.dumps(obj).encode(),{"Content-Type":"application/json"})
        with self.client.open(req,timeout=5) as res:
            return json.load(res)

    def login(self):
        self.url=self.base()
        tls=ssl.create_default_context(cafile=str(self.root/"controller-ca.pem"))
        self.client=urllib.request.build_opener(urllib.request.ProxyHandler({}),
            urllib.request.HTTPSHandler(context=tls),urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
        return self.request("login",{"password":self.pwd})

    def start_helper(self,role):
        if self.mode!="docker":return
        stream=(self.root/(role+".log")).open("wb")
        command=[self.exe,"update-host","--project",self.project,
            "--service",role,"--file",self.file,"--state",self.root/("private-"+role),
            "--bridge",self.root/("mailbox-"+role),"--package-dir",self.pkgs]
        if self.panel and role=="node":command=command[:-2]
        run(*command,"--check-setup",cwd=self.root)
        assert not (self.root/("private-"+role)/"journal.json").exists()
        p=subprocess.Popen(command,
            cwd=self.root,env=(dict(ENV,HTTPS_PROXY="http://127.0.0.1:1") if self.panel and role=="node" else ENV),stdout=stream,stderr=stream)
        self.services.append((p,stream))
        def listening():
            if p.poll()!=None:raise RuntimeError("host worker failed: "+(self.root/(role+".log")).read_text()[-420:])
            return (self.root/("mailbox-"+role)/"status.json").exists()
        wait(listening,20,role+" helper")

    def setup(self):
        self.compose("up","-d","--pull","never","controller","echo")
        wait(lambda:"Controller https://" in self.compose("logs","controller"),label="controller startup")
        for name in ("controller-ca.pem","admin-password"):
            self.compose("cp","controller:/data/"+name,str(self.root/name))
        self.pwd=(self.root/"admin-password").read_text().strip()
        wait(self.login)
        from fixture_setup import finish_installation
        self.pwd = finish_installation(self.request, self.pwd)
        self.start_helper("controller")
        wait(lambda:self.request("updates")["connected"],label="update service")
        self.pin=self.request("state")["fingerprint"]
        self.apply({"nodes":[{"id":"edge","address":"node","pool":"21001-21010"}]})
        token=self.request("nodes/edge/enroll",{})["token"]
        (self.root/".env").write_text("TEST_PIN="+self.pin+"\n")
        self.compose("run","--no-deps","-T","--rm","node","token",stdin=token+"\n")
        self.compose("up","-d","--pull","never","--no-deps","node")
        self.start_helper("node")
        def node_online():
            n=self.request("state")["nodes"][0]
            return n["online"] and "updates-v1" in n["drivers"] and "update" in n
        wait(node_online,label="authorized node")
        c=self.request("state")["catalog"]
        c["templates"]=[dict(id="both",driver="native",protocol="both",meter=True,
            allow=["0.0.0.0/0"],paths=[{"entry":"edge"}])]
        c["services"]=[dict(id="echo",template_id="both",port=21001,target="echo:8080")]
        self.apply(c)
        self.check_traffic()
        assert not self.request("state")["nodes"][0]["update"].get("previous")
        print("PASS",self.mode,"controller and Node registered with TCP/UDP",flush=True)

    def address(self,protocol):
        addr=self.compose("port","--protocol",protocol,"node","21001")
        host,port=addr.rsplit(":",1)
        assert host=="127.0.0.1"
        return host,int(port)

    @staticmethod
    def ping(client):
        msg=secrets.token_bytes(128)
        client.sendall(msg)
        got=bytearray()
        while len(got)<len(msg):
            part=client.recv(256)
            assert part,"forwarding connection closed"
            got.extend(part)
        assert got==msg

    def check_traffic(self):
        with socket.create_connection(self.address("tcp"),timeout=4) as tcp:
            self.ping(tcp)
        with socket.socket(socket.AF_INET,socket.SOCK_DGRAM) as udp:
            udp.settimeout(4)
            udp.connect(self.address("udp"))
            self.ping(udp)

    def apply(self,catalog):
        rev=self.request("state")["revision"]
        response=self.request("plans",{"catalog":catalog,"revision":rev})
        job=self.request("plans/"+response["id"]+"/apply",{})["job"]
        wait(lambda:self.request("jobs/"+job["id"])["status"]=="succeeded")

    def click_change(self, action, password, version, node=False):
        # A separate browser for every pass also checks that no earlier
        # session or pasted password is required to display the history.
        from playwright.sync_api import expect, sync_playwright
        from test_ui import launch
        from test_modules import check_layout
        with sync_playwright() as pw:
            mobile=self.mode=="docker"
            browser=launch(pw,"webkit" if mobile else "chromium")
            try:
                page=browser.new_page(locale="zh-CN",ignore_https_errors=True,service_workers="block",
                    viewport={"width":360 if mobile else 1360,"height":838},reduced_motion="reduce")
                page.set_default_timeout(9000)
                errors=[]
                page.on("pageerror",lambda e:errors.append(str(e)))
                page.route("**/*",lambda r:r.continue_() if r.request.url.startswith(self.url+"/") else r.abort())
                loc=page.locator
                page.goto(self.url+"/admin#updates")
                loc("#password").fill(password)
                loc("#login [type=submit]").click()
                expect(loc("#updates")).to_contain_text("更新服务在线")
                expect(loc("#updates")).to_contain_text("关闭自动检查")
                expect(loc("#updates .up-notes").first).to_contain_text("<b>literal</b>")
                expect(loc("#updates pre b")).to_have_count(0)
                check_layout(page)
                if node:
                    loc('[data-do="updates-nodes"][data-id="'+action+'"]').click()
                    expect(loc("#sheet")).to_be_visible()
                    if action=="upgrade":
                        expect(loc('#sheet [name="version"]')).to_have_value(version)
                    else:
                        expect(loc("#sheet")).to_contain_text("→ "+version)
                    loc('#sheet [name="ids"][value="edge"]').check()
                    loc('#sheet [name="confirm"]').check()
                    check_layout(page)
                    if self.shots:
                        page.screenshot(path=self.shots/f"updates-{self.mode}-node-{action}.png")
                    with page.expect_response(lambda r:r.url.endswith("/api/v2/maintenance") and r.request.method=="POST") as submitted:
                        loc('#sheet [type="submit"]').click()
                    assert submitted.value.ok,submitted.value.status
                    expect(loc("#sheet")).not_to_be_visible()
                    expect(loc("#maintenance-jobs")).to_be_visible()
                    assert not errors,errors
                    print("PASS",self.mode,"real browser node",action,"bound version and receipt list")
                    return
                if self.shots:page.screenshot(path=self.shots/f"updates-{self.mode}-{action}.png",full_page=True)
                selector="updates-preview" if action=="upgrade" else "updates-rollback"
                loc('[data-do="'+selector+'"]').click()
                expect(loc("#sheet")).to_contain_text(version)
                check_layout(page)
                loc('#sheet [type="submit"]').click()
                expect(loc("#sheet")).to_be_visible()
                assert loc('#sheet [name="password"]').count() == 0
                loc('#sheet [name="confirm"]').check()
                with page.expect_response(lambda r:r.url.endswith("/api/v2/updates/apply")) as submitted:
                    loc('#sheet [type="submit"]').click()
                resp=submitted.value
                assert resp.ok,resp.status
                data=resp.json()
                expect(loc("#sheet")).not_to_be_visible()
                assert not errors, errors
                print("PASS",self.mode,"real browser",action,"confirmation + task",flush=True)
                return data
            finally:
                browser.close()

    def change(self,action,version,expected="succeeded",limit=140):
        with socket.create_connection(self.address("tcp"),timeout=5) as tcp:
            self.ping(tcp)
            self._change(action,version,expected,limit)
            self.ping(tcp)
        self.check_traffic()

    def _change(self,action,version,expected,limit):
        before=self.request("state")
        if self.browser and expected=="succeeded":
            task=self.click_change(action,self.pwd,version)
        else:
            ticket=self.request("updates/preview",{"action":action,"current":before["version"],
                "version":version,"revision":before["revision"]})
            task=self.request("updates/apply",{"confirm":True,"ticket":ticket["ticket"],"password":self.pwd})
        def finished():
            try:
                report=self.request("updates")
            except (urllib.error.URLError,ConnectionError,TimeoutError):
                try:self.login()
                except (OSError,RuntimeError,urllib.error.URLError):pass
                return False
            return next((p for p in report["host"].get("history",[]) if p["id"]==task["id"]),None)
        result=wait(finished,limit,action+" to "+version)
        assert result["status"]==expected,result
        if expected=="succeeded":
            assert result["backup"].endswith(".db")
            self.compose("cp","controller:/data/update-backups/"+result["backup"],self.root/"backup.db")
            assert (self.root/"backup.db").read_bytes().startswith(b"SQLite format 3")
        after=self.request("state")
        assert after["version"]==(version if expected=="succeeded" else before["version"])
        assert before["catalog"]==after["catalog"] and self.pin==after["fingerprint"]
        print("PASS",self.mode,"controller",action,version,expected,"catalog + pin",flush=True)

    def node(self,action,target,recovered=None):
        payload={"action":action,"nodes":["edge"]}
        if action=="upgrade":payload["version"]=target
        seen={x["id"] for x in self.request("maintenance")}
        if self.browser and recovered is None:
            self.click_change(action,self.pwd,target,node=True)
        else:
            self.request("maintenance",payload)
        def complete():
            return next((p for p in self.request("maintenance") if p["id"] not in seen and p["status"]!="pending"),None)
        job=wait(complete,145,"Node version receipt")
        assert job["status"]==("failed" if recovered else "succeeded"),job
        if self.panel and action=="upgrade" and not recovered:
            progress=job.get("download",{})
            assert progress.get("source") in ("cache","panel","panel-fill"),progress
            print("PASS verified Node delivery",self.mode,progress["source"],flush=True)
        node=self.request("state")["nodes"][0]
        assert node["online"] and node["version"]==(recovered or target),(node["version"],node["online"])
        self.compose("cp","node:/data/update-backups/node-"+job["id"]+".db",self.root/"node-backup.db")
        assert (self.root/"node-backup.db").read_bytes().startswith(b"SQLite format 3")
        self.check_traffic()
        print("PASS",self.mode,"Node",action,target,"recovered" if recovered else "ready","backup + TCP/UDP",flush=True)

    def missing_pin(self, before, after):
        # A missing .env renders a different launch even though the image,
        # role and volume still match. Refuse it before draining the Node.
        original = self.compose("ps", "-q", "node")
        assert original
        seen = {item["id"] for item in self.request("maintenance")}
        env = self.root / ".env"
        saved = env.with_suffix(".saved")
        env.rename(saved)
        try:
            with socket.create_connection(self.address("tcp"),timeout=6) as conn:
                self.ping(conn)
                self.request("maintenance", {"action":"upgrade","nodes":["edge"],"version":after})
                def done():
                    return next((j for j in self.request("maintenance")
                                 if j["id"] not in seen and j["status"] != "pending"), None)
                job = wait(done, 120, "Compose environment mismatch")
                assert job["status"] == "failed", job["status"]
                if self.panel:
                    status=json.loads((self.root / "mailbox-node/package-progress.json").read_text())
                    assert status["source"] == "panel" and status["phase"] == "ready", status
                    print("PASS cold Compose host received and verified the image from panel", flush=True)
                report = json.loads((self.root / "mailbox-node/status.json").read_text())
                item = next((r for r in report.get("history", []) if r["id"] == job["id"]), None)
                assert item, ("missing host receipt", job["result"], report["phase"])
                assert ".env" in item["detail"] and not item.get("backup"), item["detail"]
                assert self.compose("ps", "-q", "node") == original
                assert self.request("state")["nodes"][0]["version"] == before
                self.ping(conn)
                self.check_traffic()
        finally:
            saved.rename(env)
        print("PASS docker missing .env refused before backup, unchanged Node and live TCP/UDP", flush=True)

    def exercise(self,before,after):
        self.setup()
        info=self.request("updates/check",{})
        assert info["available"] and info["settings"]["release"]["tag_name"]==after
        auto=self.request("updates/settings",{"automatic":True,"revision":info["settings"]["revision"]})
        assert auto["settings"]["automatic"]
        self.change("upgrade","v2.9999.9998","failed")
        self.change("upgrade",after)
        if self.mode == "docker":
            self.missing_pin(before, after)
        self.node("upgrade",after)
        # Confirm a subsequent catalog change survives a binary rollback.
        c=self.request("state")["catalog"]
        c["destinations"]=[{"id":"saved","name":"Keep","target":"127.0.0.1:9999"}]
        self.apply(c)
        self.node("rollback",before)
        self.change("rollback",before)
        assert self.request("updates")["settings"]["automatic"]
        assert self.request("state")["catalog"]["destinations"][0]["id"]=="saved"

    def close(self,failed):
        for p,log in self.services:
            if p.poll() is None:p.terminate()
            try:p.wait(timeout=15)
            except subprocess.TimeoutExpired:
                p.kill()
                p.wait(timeout=5)
            log.close()
        if failed:
            print(self.compose("logs","--no-color","--tail","8",ok=False)[-1800:])
            for p in self.root.glob("*.log"):
                print(p.name,p.read_text()[-1000:])
            for p in self.root.glob("mailbox-*/status.json"):
                print(p.parent.name,p.read_text()[:1200])
        self.compose("down","--volumes",ok=False)


def cleanup_images(tags):
    """Never remove a tag created by another project or another test run."""
    def owned(name):
        parts = run("docker", "image", "inspect", "--format",
                    '{{.Id}} {{index .Config.Labels "io.hopaxis.acceptance"}}',
                    name, ok=False).split()
        if len(parts)==2 and parts[1]==PREFIX and parts[0].startswith("sha256:"):
            return parts[0]
        return None

    for tag in [PREFIX+":start", *tags]:
        image_id = owned(tag)
        if not image_id:
            continue
        alias = "hopaxis-local-update:"+image_id.split(":")[1]
        if owned(alias)==image_id:
            run("docker", "image", "rm", alias, ok=False)
        if owned(tag)==image_id:
            run("docker", "image", "rm", tag, ok=False)


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browser", action="store_true",help="exercise the real control UI using Chromium and WebKit")
    parser.add_argument("--shots",type=Path,help="optional screenshot directory")
    parser.add_argument("--panel-cache",action="store_true",help="verify Node and Compose delivery through the panel with GitHub denied")
    parser.add_argument("--with-failure", action="store_true",help="also exercise automatic recovery from failed startup")
    parser.add_argument("--mode",choices=["native","docker","both"],default="both")
    parser.add_argument("--binaries",type=Path,help="pre-built local host, start, end binaries")
    parser.add_argument("--before",default="v2.8901.1")
    parser.add_argument("--after",default="v2.8901.2")
    args=parser.parse_args()
    if args.panel_cache and args.with_failure:parser.error("use a separate offline fixture for --with-failure")
    arch=hostarch()
    assert all(v.startswith("v2.") and len(v.split("."))==3 and all(x.isdigit() for x in v.split(".")[1:]) for v in (args.before,args.after))
    next_tag=REGISTRY+args.after[1:]
    tags=[next_tag]
    if args.with_failure:tags.append(REGISTRY+BROKEN[1:])
    if any(run("docker","image","ls","--filter","reference="+tag,"-q") for tag in tags):
        raise SystemExit("Refusing to replace an existing image. Choose another test release.")
    with tempfile.TemporaryDirectory(prefix=PREFIX) as temp:
        parent=Path(temp).resolve()
        try:
            exe,image,pkgs=build(parent,arch,args.before,args.after,args.binaries.resolve() if args.binaries else None)
            for mode in (("native","docker") if args.mode=="both" else [args.mode]):
                home=parent/mode
                home.mkdir()
                trial=Trial(home,mode,exe,image,pkgs,args.after if args.panel_cache else None)
                trial.browser=args.browser
                trial.shots=args.shots
                if trial.shots:trial.shots.mkdir(parents=True,exist_ok=True)
                failed=True
                try:
                    trial.exercise(args.before,args.after)
                    if args.with_failure:
                        broken_release(parent,arch)
                        trial.node("upgrade",BROKEN,recovered=args.before)
                        trial.change("upgrade",BROKEN,"reverted",limit=210)
                        assert trial.request("updates")["host"]["previous"]==args.after
                        shutil.rmtree(pkgs/BROKEN)
                    failed=False
                finally:
                    trial.close(failed)
        finally:
            cleanup_images(tags)


if __name__=="__main__":main()
