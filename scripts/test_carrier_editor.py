#!/usr/bin/env python3
"""A09/A10 browser-driven integration with live Linux executors, network=none."""
import argparse
from contextlib import contextmanager
import hashlib
import json
from pathlib import Path
import re
import socketserver
import subprocess as sp
import threading

from playwright.sync_api import expect, sync_playwright
from test_selfservice_next import docker, wait
from test_ui import launch


@contextmanager
def connection(ctr, port):
    """One fixed loopback TLS stream. No host networking inside the lab."""
    assert port.isdigit() and 1024 <= int(port) <= 65535

    class Relay(socketserver.BaseRequestHandler):
        def handle(self):
            with sp.Popen(["docker","exec","-i",ctr,"/bin/busybox","nc","127.0.0.1",port],
                          stdin=sp.PIPE,stdout=sp.PIPE,stderr=sp.DEVNULL,bufsize=0) as proc:
                def upload():
                    try:
                        while chunk:=self.request.recv(65536):
                            v=memoryview(chunk)
                            while v:
                                v=v[proc.stdin.write(v):]
                    except (ValueError,OSError):
                        pass
                    finally:
                        proc.stdin.close()
                t=threading.Thread(target=upload,daemon=True)
                t.start()
                try:
                    while data:=proc.stdout.read(65536):
                        self.request.sendall(data)
                except OSError:
                    pass
                finally:
                    if proc.poll() is None:
                        proc.terminate()
                    t.join(timeout=1)
    with socketserver.ThreadingTCPServer(("127.0.0.1",0),Relay) as server:
        server.daemon_threads=True
        task=threading.Thread(target=server.serve_forever,daemon=True)
        task.start()
        try:
            yield "https://127.0.0.1:"+str(server.server_address[1])
        finally:
            server.shutdown()
            task.join(timeout=3)


@contextmanager
def setup(args):
    local=docker("context","inspect","--format","{{.Endpoints.docker.Host}}")
    assert local.startswith("unix:///")
    image=docker("image","inspect",args.image,"--format","{{.Id}}")
    files=["--mount",f"type=bind,source={args.test.resolve()},target=/test,readonly"]
    if args.fxp:
        digest=hashlib.sha256(args.fxp.read_bytes()).hexdigest()
        assert digest in ("65b00a52a62df1689c1cb69e5828fc5c003c668aa33818babff48f4e17efcca9",
                          "ae7e11b102e41d37178bb6be95a4c3dbb8eea097825c970ca96e370789aef961",
                          "03b13cb9cb921a2db3e80a5131571f18b26042365a16f2540b334a6ab9e92116",
                          "1f9a7e658b0d54f3e119b046e32afff90e20cf7fa4879c544c8d157583e3740a")
        files += ["--mount",f"type=bind,source={args.fxp.resolve()},target=/fxp,readonly",
                  "-e","HOPAXIS_TEST_FXP=yes","-e","HOPAXIS_FXP=/fxp","-e","HOPAXIS_FXP_SHA256="+digest,
                  "-e","HOPAXIS_FXP_TRUSTED_PEERS=yes"]
    ctr=docker("run","--pull=never","--network=none","--cap-drop=ALL","--user","65534:65534",
               "--security-opt","no-new-privileges","--read-only","--memory=1g","--pids-limit=200",
               "--tmpfs","/tmp:rw,nosuid,nodev,noexec,size=160m,mode=1777",
               "-e","GOMAXPROCS=2","-e","HOPAXIS_PROFILE=full","-e","HOPAXIS_LAB_EDITOR=1",
               "-e","HOPAXIS_ALLOW_STREAM=1","-e","HOPAXIS_NGINX=/usr/sbin/nginx",
               *files,"-d","--entrypoint","/test",image,"-test.v","-test.run=^TestCarrierEditorLab$",
               "-test.timeout=320s")
    try:
        assert not docker("exec",ctr,"/bin/busybox","ip","route")
        def waitfile(path):
            def read():
                raw=docker("exec",ctr,"/bin/sh","-c",'if test -s "$1"; then cat "$1"; fi',"editor",path)
                return raw or None
            return wait(read,"test control file",65)
        root=waitfile("/tmp/active-test")
        assert re.fullmatch("/tmp/hopaxis-editor-[0-9]+",root)
        def write(cmd):
            docker("exec", "-i",ctr,"/bin/sh","-c",'umask 077; cat > "$1/start" && mv "$1/start" "$1/request"',
                   "editor",root,stdin=cmd.encode())
        def read(key):
            return json.loads(waitfile(root+"/"+key))
        ready=read("ready")
        with connection(ctr,ready["port"]) as origin:
            yield origin,ready["target"],read,write
        write("finish")
        assert docker("wait",ctr)=="0"
        log=docker("logs",ctr)
        assert "--- PASS: TestCarrierEditorLab" in log
        print(log,flush=True)
    except BaseException:
        print(docker("logs",ctr)[-800:],flush=True)
        raise
    finally:
        sp.run(["docker","rm","-f",ctr],capture_output=True,timeout=30,check=True)


def exercise(args,pw,engine):
    out=args.work/engine
    out.mkdir(parents=True,exist_ok=True)
    with setup(args) as (origin,target,read,write):
        browser=launch(pw,engine)
        p=browser.new_page(ignore_https_errors=True,locale="zh-CN",viewport={"width":1360,"height":900},
                           reduced_motion="reduce",service_workers="block")
        p.set_default_timeout(14500)
        errors=[]
        p.route("**/*",lambda r:r.continue_() if r.request.url.startswith(origin+"/") else r.abort())
        p.on("pageerror",lambda exc:errors.append(str(exc)[:100]))
        loc=p.locator
        def field(key):
            return loc("#sheet [name="+key+"]")
        def btn(action,key=None):
            sel="[data-do='"+action+"']"+("[data-id='"+key+"']" if key else "")
            loc(sel+":visible").first.click()
            expect(loc("body.busy")).to_have_count(0)
        def step(bad=False):
            loc("#sheet [type=submit]").click()
            expect(loc("body.busy")).to_have_count(0)
            if bad:
                expect(loc("#sheet-error")).to_contain_text("不匹配")
            elif loc("#sheet-error:visible").count():
                raise AssertionError(loc("#sheet-error").inner_text()[:100])
        def get(api="state"):
            result=p.request.get(origin+"/api/v2/"+api)
            assert result.status==200,(api,result.status)
            assert b"PRIVATE KEY" not in result.body() and b"BEGIN CERTIFICATE" not in result.body()
            return result.json()
        def deploy(preview=True):
            rev=get()["revision"]
            if preview:step()
            expect(loc("#sheet-title")).to_have_text("变更预览")
            step()
            expect(loc("#sheet[open]")).to_have_count(0)
            def done():
                st=get()
                assert st["jobs"][0]["status"] not in ("failed","rolling_back"),st["jobs"][0]["error"]
                return st if st["revision"]>rev and st["jobs"][0]["status"]=="succeeded" else None
            return wait(done,"apply listeners")
        def go(page):
            p.goto("about:blank")
            p.goto(origin+"/admin#"+page)
            expect(loc("#shell")).to_be_visible()
        def picture(name):
            expect(loc("textarea.secret")).to_have_count(0)
            assert p.evaluate("document.documentElement.scrollWidth<=innerWidth+1"),name
            p.screenshot(path=out/(name+".png"))
        results=[]
        def echo(label,n):
            write("echo")
            payload=read("reply"+str(len(results)+1))
            assert payload["routes"]==n and payload["bytes"]==2048*n,payload
            results.append(dict(name=label,**payload))
            print(engine,label,payload,flush=True)

        try:
            p.goto(origin+"/admin#stream-profiles")
            loc("#password").fill("testing-credential-2026")
            loc("#login [type=submit]").click()
            expect(loc("#stream-list")).to_be_visible()
            btn("stream-new")
            field("stream-title").fill("南方接入")
            for f,key in [("entries","a"),("exits","x"),("exits","y")]:
                loc(f"#sheet [name={f}][value={key}]").check()
            field("stream-proto").select_option("udp")
            expect(field("stream-secure")).to_be_disabled()
            field("stream-proto").select_option("both")
            step()
            step()
            current=get("streams")["order"][0]
            btn("stream-template",current)
            expect(field("driver")).to_have_value("nginx")
            expect(field("stream_profile")).to_have_value(current)
            field("allow").fill("127.0.0.1")
            field("policy_strategy").select_option("ip_hash")
            st=deploy()
            template=st["catalog"]["templates"][0]["id"]
            go("stream-profiles")
            btn("stream-add",template)
            field("name").fill("证书轮换验证")
            field("port").fill("20001")
            field("target").fill(target)
            st=deploy()
            assert len(st["plan"]["routes"][0]["exits"])==2
            echo("stream-plain",1)
            credentials=[read("pem0"),read("pem1")]
            for i,crt in enumerate(credentials):
                go("stream-profiles")
                btn("stream-next",current)
                field("stream-secure").check()
                field("stream-sni").fill("relay.test")
                if not i:
                    field("stream-certificate").fill(crt["certificate"])
                    field("stream-key").fill(credentials[1]["key"])
                    step()
                    step(True)
                    assert len(get("streams")["order"])==1
                    p.keyboard.press("Escape")
                    field("stream-key").fill(crt["key"])
                else:
                    for k in ("certificate","key"):
                        loc("[data-credential="+k+"]").set_input_files(
                            dict(name=k+".pem",mimeType="text/plain",buffer=crt[k].encode()))
                        expect(field("stream-"+k)).to_have_value(crt[k])
                    # Multiple keys are rejected locally and leave both previous inputs intact.
                    loc("#stream-combined").set_input_files(dict(name="invalid.pem",mimeType="text/plain",
                        buffer=(crt["key"]+credentials[0]["key"]).encode()))
                    expect(loc("#stream-read")).to_contain_text("只接受 PEM")
                    expect(field("stream-key")).to_have_value(crt["key"])
                    field("stream-key").fill("")
                    field("stream-certificate").fill("")
                    loc("#stream-combined").set_input_files(dict(name="chain.pem",mimeType="text/plain",
                        buffer=(crt["key"]+crt["certificate"]).encode()))
                    for k in ("certificate","key"):
                        expect(field("stream-"+k)).to_have_value(crt[k])
                        field("stream-"+k).fill("")
                    loc("#stream-tls-material").evaluate("""(area, data) => {
                        const files=new DataTransfer()
                        for (const k of ['certificate','key']) files.items.add(new File([data[k]],k+'.pem'))
                        const drop=new Event('drop',{bubbles:true,cancelable:true})
                        Object.defineProperty(drop,'dataTransfer',{value:files})
                        area.dispatchEvent(drop)
                    }""",crt)
                    expect(loc("#stream-read")).to_contain_text("证书和私钥已读入")
                    for k in ("certificate","key"):
                        expect(field("stream-"+k)).to_have_value(crt[k])
                step()
                step()
                prior=current
                current=get("streams")["order"][0]
                assert current!=prior
                btn("stream-edit",template)
                field("stream_profile").select_option(current)
                step()
                picture("tls-preview"+str(i))
                st=deploy(False)
                assert st["catalog"]["templates"][0]["stream_profile"]==current
                echo("tls-"+str(i),1)
                go("stream-profiles")
                btn("stream-drop",prior)
                step()
                expect(loc("#stream-list")).to_contain_text("relay.test")
                assert len(get("streams")["order"])==1
            p.set_viewport_size({"width":320,"height":810})
            picture("stream-mobile")
            p.set_viewport_size({"width":1360,"height":900})
            btn("stream-toggle",st["catalog"]["services"][0]["id"])
            deploy(False)
            if args.fxp:
                go("templates")
                btn("new-templates")
                field("name").fill("双入口 · 两级固定中转")
                field("driver").select_option("fxp-v2udp")
                field("protocol").select_option("both")
                field("entry_group").select_option("fronts")
                field("group_default").select_option("path")
                for i,k in enumerate(("ix","second")):
                    btn("add-hop")
                    loc(".group-default [name=hop]").nth(i).select_option(k)
                field("allow").fill("127.0.0.1")
                field("meter").select_option("transit")
                field("policy_strategy").evaluate("e=>e.closest('details').open=true")
                field("policy_strategy").select_option("random")
                field("exit_group").select_option("ends")
                st=deploy()
                fx=next(t for t in st["catalog"]["templates"] if t["driver"]=="fxp-v2udp")
                go("templates")
                btn("use-template",fx["id"])
                field("name").fill("两级固定中转")
                field("port").fill("20002")
                field("target").fill(target)
                step()
                picture("fxp-preview")
                st=deploy(False)
                assert len(st["plan"]["listeners"])==14
                assert all(len(r["exits"])==2 and len(r["exits"][0]["via"])==3 for r in st["plan"]["routes"])
                echo("fxp-v2udp",2)
            assert not errors,errors
            (out/"checks.json").write_text(json.dumps(results,indent=2)+"\n")
        finally:
            browser.close()


if __name__=="__main__":
    parser=argparse.ArgumentParser()
    parser.add_argument("--image",default="nginx:stable-alpine")
    parser.add_argument("--test",type=Path,default=Path("bin/next-release/carriers-editor.test"))
    parser.add_argument("--fxp",type=Path)
    parser.add_argument("--work",type=Path,default=Path("bin/next-release/carrier-editor"))
    parser.add_argument("--browser",choices=["both","chromium","webkit"],default="both")
    args=parser.parse_args()
    with sync_playwright() as pw:
        for engine in (["chromium","webkit"] if args.browser=="both" else [args.browser]):
            exercise(args,pw,engine)
