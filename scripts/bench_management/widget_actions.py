#!/usr/bin/env python3
"""Exercise the real opt-in host and isolated sandbox without any outbound traffic.

The JS bridge, fixture data and loader response are local test doubles. No
third-party SDK, proprietary models, customer records or messages are used.
"""
import argparse
import base64
from contextlib import ExitStack
import hashlib
import json
import os
from pathlib import Path
import secrets
import sys
import tempfile
from playwright.sync_api import expect
from cluster import Cluster
from scenarios import Session
from portal import denied
from plugin_actions import open_browser,button,confirm
from run import docker,write,DEFAULT

LIVE="live2d-companion"
CRISP="crisp-support"
RUNTIME=b"""window.HopAxisLive2D={async mount({canvas,model,read}){
 const valid=read(model).length>0 && read("sample.moc3").length>0
 if(!valid)throw Error("missing fixture")
 const g=canvas.getContext('2d');g.fillStyle='#12485a';g.fillRect(0,0,canvas.width,canvas.height)
 g.fillStyle='#c4fff4';g.beginPath();g.arc(canvas.width/2,canvas.height/2,canvas.width*.28,0,Math.PI*2);g.fill()
 document.body.dataset.sample='adapter-ok'
}}"""
WEBSITE="00000000-2222-4444-8888-121212121212"
MOCK="""(() => {
 if(window.CRISP_WEBSITE_ID!=='"""+WEBSITE+"""')throw Error('website')
 const actions=window.$crisp
 if(!actions.find(a=>a[1]==='color:theme'&&a[2][0]==='teal'))throw Error('theme')
 if(!actions.find(a=>a[1]==='position:reverse'&&a[2][0]===true))throw Error('position')
 const denied=fn=>{try{fn();return false}catch{return true}}
 if(!denied(()=>parent.document.body)||!denied(()=>document.cookie)||document.referrer)throw Error('isolation')
 document.body.innerText='Isolated test support'
 actions.find(a=>a[1]==='session:loaded')[2]()
})()"""


def bridge_fixture(path):
    """Test the optional packaged adapter with strict, local API stand-ins."""
    sys.path.insert(0,str(Path(__file__).resolve().parents[1]))
    from package_live2d import pack
    with tempfile.TemporaryDirectory(dir=path.parent) as folder:
        root=Path(folder)
        core,pixi,display=[root/name for name in ["core.js","pixi.js","display.js"]]
        core.write_text("window.Live2DCubismCore={fixture:true}")
        pixi.write_text("""window.PIXI={VERSION:'6.test',Application:class {
         constructor(options){this.ctx=options.view.getContext('2d');this.ticker={};this.stage={addChild:m=>{this.attached=!!m}}}
         start(){if(!this.attached||!this.drawn)throw Error('invalid adapter order');document.body.dataset.sample='adapter-ok'}
         render(){this.ctx.fillStyle='#047768';this.ctx.fillRect(4,4,300,240);this.drawn=true}
         destroy(){this.disposed=true}
        }}""")
        display.write_text("""window.PIXI.live2d={Live2DModel:{async from(files,options){
         if(files.length!==3||files[0].webkitRelativePath!=='sample.model3.json')throw Error('invalid model entry')
         if(!files.some(f=>f.webkitRelativePath==='textures/test.png'&&f.type==='image/png'))throw Error('missing path')
         if(!files.every(f=>f instanceof File)||!options.autoUpdate)throw Error('invalid API')
         const slot={set(...xy){if(!xy.every(n=>n>0))throw Error('invalid fit')}}
         return {width:159,height:212,anchor:slot,position:slot,scale:slot}
        }}}""")
        model=root/"sample.model3.json"
        model.write_text(json.dumps({"Version":3,"FileReferences":{"Moc":"sample.moc3","Textures":["textures/test.png"]}}))
        (root/"sample.moc3").write_bytes(b"mock bytes only")
        (root/"textures").mkdir()
        (root/"textures/test.png").write_bytes(b"mock bytes only")
        data=pack(model,core,"Own local stand-in for testing, no SDK",pixi=pixi,display=display)
        path.write_bytes(data)
        return hashlib.sha256(data).hexdigest()


def sample(path):
    def encoded(data):return base64.b64encode(data).decode()
    assets={"sample.model3.json":encoded(json.dumps({"Version":3,"FileReferences":{"Moc":"sample.moc3","Textures":["sample.png"]}}).encode()),
            "sample.moc3":encoded(b"local adapter test only"),"sample.png":encoded(b"placeholder only")}
    data={"format":"hopaxis.live2d.v1","license":"HopAxis original sandbox adapter fixture only","runtime":encoded(RUNTIME),
          "model":"sample.model3.json","assets":[{"name":k,"data":v} for k,v in assets.items()]}
    path.write_text(json.dumps(data))
    return hashlib.sha256(path.read_bytes()).hexdigest()


class WidgetLab(Cluster):
    def __init__(self,directory,bridge):
        super().__init__(directory)
        self.bridge=bridge
    def run(self,name,version,*args):
        assert name==self.ctrl
        file=self.directory/("widget-fixture-"+self.key+".json")
        self.stack.callback(file.unlink,missing_ok=True)
        digest=bridge_fixture(file) if self.bridge else sample(file)
        docker("run","-d","--pull","never","--name",name,"--network",self.key,"--cap-drop","ALL",
               "--security-opt=no-new-privileges","-e","GOMAXPROCS=2","-e","HOPAXIS_LIVE2D_BUNDLE=/fixture.json",
               "-e","HOPAXIS_LIVE2D_SHA256="+digest,"--label",f"hopaxis.management.lab={self.key}",
               "--mount",f"type=bind,src={self.directory}/next,dst=/hopaxis,readonly",
               "--mount",f"type=bind,src={self.directory}/agent,dst=/probe,readonly",
               "--mount",f"type=bind,src={file},dst=/fixture.json,readonly",self.image,*args)
        self.stack.callback(docker,"rm","-f",name,check=False)


def run(args):
    out=args.out
    out.mkdir(parents=True,exist_ok=False)
    with ExitStack() as stack:
        lab=stack.enter_context(WidgetLab(args.bin,args.bridge))
        account={"email":"widget@traffic.example","password":secrets.token_urlsafe(24)}
        lab.api("commerce/accounts",account)
        denied(lambda:lab.api("public/widgets?surface=portal"),401)
        visitor=Session(lab)
        denied(lambda:visitor.call("public/widgets?surface=portal"),401)
        own=Session(lab,"customer",account)
        assert own.call("public/widgets?surface=portal")==[]
        assert "widgets_revision" not in own.call("portal/state")
        admin=open_browser(stack,lab)
        browser=admin.context.browser
        external=[]
        frames=[]
        wire_frames=[]
        launches=[]
        content=[]
        loader={"mode":"ready"}
        errors=[]
        passes=[]

        def snap(page,title):
            page.screenshot(path=str(out/(title+".png")))
        def passed(title):
            print("PASS",title,flush=True)
            passes.append(title)
            write(out/"result.json",dict(checks=passes,loader_requests=len(external),frames=len(frames),wire_frames=len(wire_frames),sensitive_frame_headers=sum(map(len,wire_frames)),errors=errors))
        def intercept(route):
            req=route.request
            if req.url.startswith(lab.origin+"/"):
                if "/components/frame?" in req.url:
                    frames.append(1)
                if "/public/widgets?" in req.url:launches.append(1)
                if "/public/widgets/content?" in req.url:
                    content.append(1)
                    if loader["mode"]=="tamper":
                        route.fulfill(status=200,content_type="application/octet-stream",
                                      body=json.dumps(dict(kind="crisp",website=WEBSITE,theme="teal",position="right")))
                        return
                route.continue_()
                return
            headers=req.all_headers()
            external.append([req.url,any(headers.get(k) for k in ["referer","cookie","authorization"])])
            if req.url!="https://client.crisp.chat/l.js":
                route.abort()
                return
            if loader["mode"]=="fail":
                route.abort()
                return
            route.fulfill(status=200,content_type="application/javascript",body=MOCK if loader["mode"]=="ready" else "void 0")

        def customer(width=1280,reduce=False,home=False):
            p=browser.new_page(viewport={"width":width,"height":880},locale="zh-CN",
                               reduced_motion="reduce" if reduce else "no-preference")
            # Playwright's service_workers=block injects an unconditional
            # navigator.serviceWorker read into every opaque sandbox. Such an
            # origin denies that access. Use a clean context, route pinning,
            # browser DNS isolation and assert zero registered workers.
            p.context.on("serviceworker",lambda worker:errors.append("unexpected service worker"))
            # Playwright may add hypothetical first-party cookies to the
            # intercepted request before the browser strips credentials.
            # Use the network-service event carrying the actual sent headers.
            network=p.context.new_cdp_session(p)
            network.send("Network.enable")
            requested={}
            sent={}
            def check_wire(key):
                if key in requested and key in sent:
                    is_frame=requested.pop(key)
                    selected=sent.pop(key)
                    if is_frame:wire_frames.append(selected)
            def before(evt):
                key=evt["requestId"]
                requested[key]=evt["request"]["url"].startswith(lab.origin+"/components/frame?")
                check_wire(key)
            def actual(evt):
                key=evt["requestId"]
                sent[key]=[v.lower() for v in evt["headers"] if v.lower() in ("referer","authorization","cookie")]
                check_wire(key)
            network.on("Network.requestWillBeSent",before)
            network.on("Network.requestWillBeSentExtraInfo",actual)
            p.set_default_timeout(15000)
            p.on("pageerror",lambda e:errors.append(str(e)[:90]))
            p.route("**/*",intercept)
            p.goto(lab.origin+("/" if home else "/portal"),wait_until="networkidle")
            if not home:
                assert not p.locator("[data-widget]").count()
                p.locator("#portal-login [name=email]").fill(account["email"])
                p.locator("#portal-login [name=password]").fill(account["password"])
                p.locator("#portal-login [type=submit]").click()
                p.locator("#portal-content").wait_for()
            return p

        def offline(manifest,modify=False):
            data=(Path(__file__).resolve().parents[2]/"internal/plugins/catalog"/(manifest+".json")).read_bytes()
            if modify:data=data.replace(b"1.0.0",b"1.0.1",1)
            button(admin,"plugin-import").click()
            sheet=admin.locator("#sheet")
            sheet.locator("[name=source]").fill("hopaxis-store")
            sheet.locator("[name=sha256]").fill(hashlib.sha256(data).hexdigest())
            sheet.locator("[name=file]").set_input_files({"name":manifest+".json","mimeType":"application/json","buffer":data})
            confirm(admin)
            if modify:
                expect(sheet.locator("#sheet-error")).to_contain_text("随附应用来源")
                button(admin,"back").click()
            sheet.wait_for(state="hidden")

        def install(pid):
            if args.offline:
                offline("crisp" if pid==CRISP else "live2d")
            else:
                button(admin,"plugin-market").click()
                button(admin,"plugin-acquire",pid).click()
            button(admin,"plugin-manage",pid+"/install").click()
            confirm(admin)
            button(admin,"plugin-permissions",pid).click()
            assert not button(admin,"plugin-widget-config").count()
            existing=own.call("public/widgets?surface=portal")
            assert not any(x["kind"]==("crisp" if pid==CRISP else "live2d") for x in existing)
            button(admin,"plugin-trust").click()
            confirm(admin)
            button(admin,"plugin-widget-config").click()
            visible=admin.locator("[name=widgetEnabled]")
            expect(visible).not_to_be_checked()
            visible.check()
            admin.locator("[name=widgetPortal]").check()
            admin.locator("[name=widgetPublic]").check()
            if pid==CRISP:
                admin.locator("[name=widgetWebsite]").fill(WEBSITE)
                admin.locator("[name=widgetPosition]").select_option("left")
                admin.locator("[name=widgetTheme]").select_option("teal")
            else:admin.locator("[name=widgetPosition]").select_option("right")
            confirm(admin)
            expect(admin.locator("#sheet-error")).to_contain_text("授权")
            admin.locator("[name=widgetConsent]").check()
            snap(admin,pid+"-admin")
            confirm(admin)
            admin.locator("#sheet").wait_for(state="hidden")
            assert len(own.call("public/widgets?surface=portal"))==len(existing)+1

        def open_widget(p,kind):
            p.locator(f"[data-widget={kind}]").click()
            control=p.locator(f"[data-widget-load={kind}]")
            control.wait_for()
            snap(p,"consent-"+kind)
            control.click()

        def disable(pid):
            button(admin,"plugin-manage",pid+"/disable").click()
            confirm(admin)
            button(admin,"plugin-manage",pid+"/enable").wait_for()
            button(admin,"plugin-manage",pid+"/uninstall").click()
            confirm(admin)
            button(admin,"plugin-manage",pid+"/install").wait_for()

        try:
            first=customer()
            first.wait_for_timeout(350)
            assert not first.locator("[data-widget]").count() and not external and not frames and not launches and not content
            first.close()
            if args.offline:
                offline("operations",modify=True)
                offline("ingress")
                button(admin,"plugin-manage","regional-ingress/install").click()
                confirm(admin)
                button(admin,"plugin-permissions","regional-ingress").wait_for()
                disable("regional-ingress")
                passed("modified local origin rejected, pinned offline ingress package installed and removed")
            install(CRISP)
            install(LIVE)
            assert own.call("portal/state")["widgets_revision"]
            assert not lab.api("public/widgets?surface=public")
            for widget in own.call("public/widgets?surface=portal"):
                denied(lambda:visitor.call("public/widgets/content?surface=portal&kind="+widget["kind"]+"&v="+widget["revision"]),401)
            passed("guest denied on portal, no idle requests, no hint on unpublished homepage")
            passed("installed without implicit grants; disclosure required on both")
            assert not admin.locator("[data-widget]").count()
            user=customer()
            expect(user.locator("[data-widget]")).to_have_count(2)
            assert not external and not frames and not content
            user.locator("[data-widget=crisp]").click()
            user.wait_for_timeout(300)
            assert not external and not frames and not content
            user.locator(".hx-widget-close").click()
            passed("no provider or frame before explicit visitor consent")
            open_widget(user,"crisp")
            frame=user.frame_locator(".hx-widget-dialog iframe")
            expect(frame.locator("body")).to_have_text("Isolated test support")
            snap(user,"sandbox")
            assert user.locator(".hx-widget-dialog iframe").evaluate("f => f.credentialless")
            assert wire_frames and not any(wire_frames),"sandbox navigation carried identity metadata"
            assert external==[["https://client.crisp.chat/l.js",False]]
            user.locator(".hx-widget-close").click()
            passed("sandbox, source pin, no cookies, authorization or referrer in mock request")
            open_widget(user,"live2d")
            expect(frame.locator("body")).to_have_attribute("data-sample","adapter-ok")
            snap(user,"licensed-adapter-test")
            user.locator(".hx-widget-close").click()
            assert len(external)==1
            for screen,reduce in [(390,False),(1440,True)]:
                phone=customer(screen,reduce)
                expect(phone.locator("[data-widget=crisp]")).to_be_visible()
                expect(phone.locator("[data-widget=live2d]")).to_have_count(0)
                if screen==390:snap(phone,"mobile")
                phone.close()
            passed("isolated local adapter, mobile and reduced-motion suppression")
            loader["mode"]="tamper"
            before=len(external)
            open_widget(user,"crisp")
            expect(user.locator(".hx-widget-status")).to_contain_text("连接失败")
            expect(user.locator(".hx-widget-dialog iframe")).to_have_count(0)
            assert len(external)==before
            user.locator(".hx-widget-close").click()
            expired=customer()
            expired.locator("[data-widget=crisp]").wait_for()
            button(expired,"logout").click()
            expired.locator("#portal-login").wait_for()
            expect(expired.locator("[data-widget]")).to_have_count(0)
            assert expired.evaluate("async ()=>(await fetch('/api/v2/public/widgets?surface=portal',{cache:'no-store'})).status")==401
            expired.close()
            passed("content digest rejects replacements before loading, logout clears launchers and revokes API")
            for state in ["fail","stall"]:
                loader["mode"]=state
                open_widget(user,"crisp")
                expect(user.locator(".hx-widget-status")).to_contain_text("连接失败",timeout=18000)
                assert not user.locator(".hx-widget-dialog iframe").count()
                snap(user,state)
                user.locator(".hx-widget-close").click()
            passed("blocked provider and silent loader both fail visibly and remove iframe")
            if args.home:
                current=lab.api("site")
                draft=current["draft"]
                draft["enabled"]=True
                command=dict(action="preview",version=current["version"],site=draft)
                proof=lab.api("site",command)["proof"]
                lab.api("site",{**command,"action":"publish","proof":proof})
                home=customer(home=True)
                expect(home.locator("[data-widget]")).to_have_count(2)
                open_widget(home,"live2d")
                expect(home.frame_locator(".hx-widget-dialog iframe").locator("body")).to_have_attribute("data-sample","adapter-ok")
                snap(home,"public")
                home.close()
                passed("published public homepage only")
            loader["mode"]="ready"
            open_widget(user,"crisp")
            expect(frame.locator("body")).to_have_text("Isolated test support")
            disable(CRISP)
            expect(user.locator(".hx-widget-dialog iframe")).to_have_count(0,timeout=15000)
            expect(user.locator("[data-widget=crisp]")).to_have_count(0)
            user.locator(".hx-widget-close").click()
            disable(LIVE)
            assert not own.call("public/widgets?surface=portal")
            sent=len(external)
            open_widget(user,"live2d")
            expect(user.locator(".hx-widget-status")).to_contain_text("连接失败")
            assert not user.locator(".hx-widget-dialog iframe").count()
            assert all(url=="https://client.crisp.chat/l.js" and not leaked for url,leaked in external)
            assert len(external)==sent
            assert len(wire_frames)==len(frames) and not any(wire_frames),"credentials or referrer reached a sandbox"
            assert not errors,errors
            passed("independent disable and uninstall, stale launcher denied without third-party requests")
        except BaseException:
            print("page errors",errors,"frame count",len(frames),"provider calls",len(external))
            if admin.locator("#sheet-error:visible").count():
                print("admin error",admin.locator("#sheet-error").inner_text()[:130])
            if "user" in locals():snap(user,"failed-user")
            snap(admin,"failed-admin")
            raise


if __name__=="__main__":
    os.umask(0o077)
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--bin",type=Path,default=DEFAULT/"widgets")
    p.add_argument("--out",type=Path,required=True)
    p.add_argument("--home",action="store_true")
    p.add_argument("--bridge",action="store_true")
    p.add_argument("--offline",action="store_true",help="Import complete, digest-pinned offline files in the browser")
    run(p.parse_args())
