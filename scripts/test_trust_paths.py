"""Check HopAxis node transports and optional connection audit with temporary local identities."""
import argparse
import base64
import hashlib
import io
import zipfile
import contextlib
import json
import os
from pathlib import Path
import secrets
import socket
import socketserver
import subprocess
import tempfile
import threading
import time
from playwright.sync_api import sync_playwright, expect
from test_ui import launch, spare_port, Echo

IP = "127.0.0.1"

def wait(test, label, deadline=20):
    end = time.monotonic()+deadline
    while time.monotonic() < end:
        data = test()
        if data:
            return data
        time.sleep(.18)
    raise AssertionError(label)

def exercise(binary, engine, audit):
    with contextlib.ExitStack() as stack:
        tmp=Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaudit-")))
        password=secrets.token_hex(18)
        ports=[]
        while len(ports)<3:
            p=spare_port(socket.AF_INET)
            if p not in ports:
                ports.append(p)
        tls, tcp, http = [f"{IP}:{v}" for v in ports]
        origin="https://"+tls
        api=origin+"/api/v2/"
        def spawn(name, *cmd):
            log=stack.enter_context((tmp/name).open("w"))
            env={k:v for k,v in os.environ.items() if not k.startswith("HOPAXIS_")}
            env.update(HOPAXIS_PROFILE="full")
            if name=="control.log":
                env["HOPAXIS_UNATTENDED_SETUP"]="1"
            proc=subprocess.Popen([binary,*cmd],stdout=log,stderr=log,env=env)
            def end():
                if proc.poll() is None:
                    proc.terminate()
                    try: proc.wait(timeout=6)
                    except subprocess.TimeoutExpired:
                        proc.kill()
                        proc.wait()
            stack.callback(end)
            return proc
        (tmp/"control.password").write_text(password)
        (tmp/"control.password").chmod(0o600)
        ctl=spawn("control.log","controller","--password-file",tmp/"control.password","--data",tmp/"control","--listen",tls,"--node-tcp-listen",tcp,"--node-http-listen",http)
        def ready():
            assert ctl.poll() is None
            try:
                with socket.create_connection((IP,ports[0]),.25):
                    return True
            except OSError: return False
        wait(ready,"controller unavailable")
        pw=stack.enter_context(sync_playwright())
        browser=stack.enter_context(launch(pw,engine))
        page=browser.new_page(ignore_https_errors=True,service_workers="block",locale="zh-CN")
        page.set_default_timeout(9000)
        errors=[]
        page.on("pageerror",lambda exc:errors.append(str(exc)[:180]))
        page.route("**/*",lambda r:r.continue_() if r.request.url.startswith(origin+"/") else r.abort())
        def request(path="state", payload=None, status=200):
            r=page.request.fetch(api+path,method="GET" if payload is None else "POST",data=payload,max_redirects=0)
            assert r.status==status, (path,r.status,r.text()[:150])
            return r.json()
        request("login",{"password":password})
        assert page.request.get("http://"+http+"/api/v2/state").status==404
        config={"nodes":[]}
        names={"front":"tcp://"+tcp,"ix":"http://"+http,"secure":origin,"mtls":""}
        for i,name in enumerate(names):
            config["nodes"].append(dict(id=name,name=name,address=IP,bind=IP,egress_ip=IP,pool=str(spare_port(socket.AF_INET))))
        def apply():
            p=request("plans",dict(revision=request()["revision"],catalog=config))
            j=request("plans/"+p["id"]+"/apply",{})["job"]
            wait(lambda:request()["revision"]==j["revision"],"deployment failed")
        apply()
        for name,endpoint in names.items():
            auth=request("nodes/"+name+"/enroll",{})
            file=tmp/(name+".token")
            file.write_text(auth["token"])
            file.chmod(0o600)
            params=["node","--controller",origin,"--id",name,"--fingerprint",auth["fingerprint"],"--token-file",file,"--data",tmp/name]
            if endpoint: params+=["--management-address",endpoint]
            spawn(name+".log",*params)
        try:
            wait(lambda:all(n["online"] for n in request()["nodes"]),"node enrollment")
            print("PASS TCP, HTTP Upgrade, HTTPS Upgrade, mTLS enrollment and heartbeat",flush=True)
            wait(lambda:len([r for r in request("management-traffic")["nodes"] if r["stream"]])==4,"SSE streams on all four transports",25)
            print("PASS SSE over all four transports",flush=True)
            channels="security/channels"
            wait(lambda:len(request(channels)["live"])==4,"transport binding")
            for node,mode in request(channels)["live"].items():
                assert mode["mode"] == {"front":"tcp","ix":"http","secure":"https","mtls":"mtls"}[node]
            if not audit:
                wait(lambda:"secure-link-v1" in next(n for n in request()["nodes"] if n["id"]=="mtls")["drivers"],"selection support")
                request(channels,dict(node="mtls",address="tcp://"+IP+":"+str(spare_port(socket.AF_INET)),version=0,password=password,confirm=True))
                wait(lambda:request(channels)["live"]["mtls"].get("failure")=="refused","missing refused-port diagnosis",30)
                proof=request(channels)["live"]["mtls"]
                assert proof["version"]==0 and proof["attempt"]==1
                for version,address,protocol in [(1,"tcp://"+tcp,"tcp"),(2,"http://"+http,"http"),(3,"","mtls")]:
                    request(channels,dict(node="mtls",address=address,version=version,password=password,confirm=True))
                    def switched():
                        row=request(channels)["live"]["mtls"]
                        return row["mode"]==protocol and row["version"]==version+1
                    wait(switched,"authenticated link change "+protocol,30)
                print("PASS per-node secure endpoint switch and restore",flush=True)
            if audit:
                check_audit(stack,page,tmp,request,apply,config,origin,password)
            inspect_dashboard(page,origin,engine,audit)
            assert not errors,errors
        except BaseException:
            for f in tmp.glob("*.log"):
                print(f.name,f.read_text()[-580:])
            raise

def inspect_dashboard(page,origin,engine,audit):
    page.goto(origin+"/admin#"+("security-records" if audit else "secure-channels"),wait_until="networkidle")
    loc=page.locator
    expect(loc(".sec-records")).to_be_visible()
    if audit:
        loc(".sec-query [name=reason]").fill("local verification")
        loc(".sec-query [name=kind]").select_option("connection")
        loc(".sec-query [name=service]").fill("original")
        loc(".sec-query button[type=submit]").click()
        expect(loc(".sec-row").first).to_be_visible()
        loc("[data-record-action=inspect]").first.click()
        expect(loc("#sheet")).to_contain_text("实际来源")
        link=loc("[data-record-action=downstream],[data-record-action=upstream]").first
        if link.is_visible():
            link.click()
            expect(loc(".sec-results")).to_contain_text("相邻连接候选")
            loc(".sec-query button[type=submit]").click()
            expect(loc(".sec-row").first).to_be_visible()
        else:
            loc("#sheet [data-do=back]").click()
        loc("[data-record-action=settings]").click()
        expect(loc("#sheet")).to_contain_text("留存月数")
        loc("#sheet [data-do=back]").click()
    else:
        loc("[data-record-action=link-mtls]").click()
        expect(loc("#sheet [name=address]")).to_be_visible()
        loc("#sheet [data-do=back]").click()
    for width in (1380,360):
        page.set_viewport_size({"width":width,"height":900})
        page.wait_for_timeout(300)
        overflow=page.evaluate("""() => [...document.querySelectorAll(
            'html,.sec-records,.sec-query,.sec-row,.sec-strip,.sec-channel,.sec-detail')].filter(
            e=>e.clientWidth && e.scrollWidth>e.clientWidth+1).map(e=>[e.className,e.scrollWidth,e.clientWidth])""")
        assert not overflow,(engine,width,overflow[:6])
        page.screenshot(path=Path('bin/trust')/(engine+('-audit-' if audit else '-secure-')+str(width)+'.png'))
    print('PASS',engine,'desktop and mobile',flush=True)

def check_audit(stack,page,tmp,request,apply,config,origin,password):
    path="security/records"
    initial=request(path)
    assert not initial["policy"]["enabled"]
    approval=dict(password=password,confirm=True,otp="")
    assert not initial["policy"]["installed"]
    request(path,dict(action="install",reason="isolated test",**approval))
    settings=dict(action="policy",policy=dict(enabled=True,months=6,version=0,nodes=[]),reason="local test",**approval)
    settings["password"]="not-correct"
    request(path,settings,403)
    settings["password"]=password
    request(path,settings)
    wait(lambda:len(request(path)["sources"])==4,"audit lease",35)
    servers=[stack.enter_context(kind((IP,0),handler)) for kind,handler in [(socketserver.ThreadingTCPServer,Echo)]]
    class Datagram(socketserver.BaseRequestHandler):
        def handle(self):
            data,conn=self.request
            conn.sendto(data,self.client_address)
    target=servers[0].server_address
    servers.append(stack.enter_context(socketserver.ThreadingUDPServer(target, Datagram)))
    for srv in servers:
        threading.Thread(target=srv.serve_forever,daemon=True).start()
        stack.callback(srv.shutdown)
    config["templates"]=[dict(id="tpl",name="Audit",protocol="both",driver="native",
        paths=[dict(entry="front")],allow=[IP],meter=True,policy=dict(strategy="failover",exits=["ix","secure"]))]
    config["services"]=[dict(id="original",template_id="tpl",name="fixture",target="%s:%s"%target)]
    apply()
    entry=IP,int(config["nodes"][0]["pool"])
    body=secrets.token_hex(20).encode()
    for proto in (socket.SOCK_STREAM,socket.SOCK_DGRAM):
        with socket.socket(socket.AF_INET,proto) as sock:
            sock.settimeout(4)
            sock.connect(entry)
            sock.sendall(body)
            assert sock.recv(64)==body
    def search(**kw):
        now=int(time.time()*1000)
        return request(path,dict(action="search",reason="local trace",filter=dict(**{"from":now-180000,"until":now+3000},**kw)))["rows"]
    wait(lambda:len(search(kind="connection",service="original"))>=6,"audit records")
    logs=search(kind="connection",service="original")
    assert body.decode() not in json.dumps(logs)
    assert any(r["node"]=="ix" and r["connection"]["remote"]=="%s:%s"%target for r in logs)
    start=next(r for r in logs if r["node"]=="front" and r["connection"]["phase"]=="closed" and r["connection"]["protocol"]=="tcp")
    assert start["paths"][0]["ix"]=="ix" and start["connection"]["up"]==len(body)==start["connection"]["down"]
    assert any(r["connection"]["peer"]==start["connection"]["outbound"] for r in logs if r["node"]=="ix")
    assert len(search(kind="connection",session=start["connection"]["session"]))==2
    assert search(ip=IP,port=entry[1],ix="ix",protocol="udp")
    leg=dict(protocol="tcp",leg_side="incoming",leg_from=start["connection"]["outbound"],leg_to=start["connection"]["remote"])
    peers=search(**leg)
    assert peers and all(r["node"]=="ix" for r in peers)
    assert not search(**dict(leg,leg_from=leg["leg_to"]))
    print("PASS entry/IX tuples, actual branch, upstream and destination TCP/UDP, no payload",flush=True)
    config["services"][0].update(id="later",name="reused")
    apply()
    leases=search(kind="lease",port=entry[1])
    assert any(r.get("until_ms") and r["paths"][0]["service"]=="original" for r in leases)
    assert any(not r.get("until_ms") and r["paths"][0]["service"]=="later" for r in leases)
    cmd=dict(reason="test preservation",ref="demo-001",ids=[start["seq"]],**approval)
    request(path,dict(action="hold",**cmd))
    assert search(case="demo-001")[0]["seq"]==start["seq"]
    now=int(time.time()*1000)
    export=request(path,dict(action="export",filter=dict(**{"from":now-180000,"until":now+3000},case="demo-001"),**approval,reason="verify",ref="demo-001"))
    data=base64.b64decode(export["file"])
    assert hashlib.sha256(data).hexdigest()==export["sha256"]
    with zipfile.ZipFile(io.BytesIO(data)) as z:
        assert json.loads(z.read("records.jsonl"))["seq"]==start["seq"]
        for line in z.read("SHA256SUMS").decode().splitlines():
            digest,file=line.split()
            assert hashlib.sha256(z.read(file)).hexdigest()==digest
        for file in ["signer.pem","manifest.sig","manifest.signed"]:
            (tmp/file).write_bytes(z.read(file))
        subprocess.run(["openssl","dgst","-sha256","-verify",str(tmp/"signer.pem"),"-signature",str(tmp/"manifest.sig"),str(tmp/"manifest.signed")],check=True)
    request(path,dict(action="release",**cmd))
    assert not search(case="demo-001")
    print("PASS historical port reassignment, preservation, filtered export and signature",flush=True)

if __name__=="__main__":
    parser=argparse.ArgumentParser()
    parser.add_argument("--binary",type=Path,required=True)
    parser.add_argument("--browser",default="chromium")
    parser.add_argument("--audit",action="store_true")
    args=parser.parse_args()
    exercise(args.binary.resolve(),args.browser,args.audit)
