#!/usr/bin/env python3
"""E09/E10, v2.4.0. Disposable TLS, simulated provider, no external traffic."""
from hashlib import sha256
import json
from pathlib import Path
import secrets
import struct
import tempfile
import zlib

from playwright.sync_api import expect
from isolated_next import run
from package_live2d import pack, preset


CRISP = "crisp-support"
LIVE = "live2d-companion"
WEBSITE = "00000000-2222-4444-8888-121212121212"
MOCK = """(()=>{
 const assert=v=>{if(!v)throw Error('Invalid test workspace or sandbox')}
 const blocked=fn=>{try{fn();return false}catch{return true}}
 assert(window.CRISP_WEBSITE_ID==='"""+WEBSITE+"""')
 assert(!document.referrer&&blocked(()=>parent.document.body)&&blocked(()=>document.cookie)&&blocked(()=>localStorage.length))
 const actions=window.$crisp
 assert(actions.every(a=>['config','on','do'].includes(a[0])))
 assert(actions.find(a=>a[1]==='color:theme')[2][0]==='teal')
 assert(actions.find(a=>a[1]==='position:reverse')[2][0]===true)
 const event=n=>actions.find(a=>a[1]===n)[2]
 const input=document.createElement('input')
 const send=document.createElement('button')
 send.textContent='Send test'
 send.onclick=()=>{document.body.textContent='Local echo: '+input.value;event('website:availability:changed')(true)}
 document.body.append(input,send)
 event('session:loaded')()
 event('website:availability:changed')(false)
})()"""


def png(color):
    def chunk(k, data):
        return (struct.pack(">I", len(data)) + k + data +
                struct.pack(">I", zlib.crc32(k+data)))
    rows = (b"\0" + color*10)*12
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", 10, 12, 8, 6, 0, 0, 0)) +
            chunk(b"IDAT", zlib.compress(rows)) + chunk(b"IEND", b""))


def fixture(root):
    # No SDK or third-party content. This stand-in checks the actual File[]
    # adapter, lifecycle and canvas composition in the renderer.
    core, pixi, display = [root/n for n in ["core.js", "pixi.js", "display.js"]]
    core.write_text("window.Live2DCubismCore={fixture:true}")
    pixi.write_text("""window.PIXI={VERSION:'6.test',Application:class {
      constructor(options){this.ctx=options.view.getContext('2d');this.ticker={};this.stage={addChild:m=>this.avatar=m}}
      render(){if(!this.avatar)throw Error();this.ctx.fillStyle='#047768';this.ctx.fillRect(40,40,200,180)
       document.body.dataset.sample='adapter-ok'}
      destroy(){document.body.dataset.disposed='yes'}
    }}""")
    display.write_text("""window.PIXI.live2d={Live2DModel:{async from(files,options){
      if(files.length!==3||!files.every(f=>f instanceof File)||options.autoUpdate||options.autoInteract)throw Error()
      if(files[0].webkitRelativePath!=='sample.model3.json')throw Error()
      if(!files.some(f=>f.webkitRelativePath==='textures/test.png'&&f.type==='image/png'))throw Error()
      const slot={set(...xy){if(!xy.every(n=>n>0))throw Error()}}
      return {width:159,height:212,anchor:slot,position:slot,scale:slot,
       update(){},tap(){document.body.dataset.tap='yes'},focus(){}}
    }}}""")
    (root/"textures").mkdir()
    (root/"textures/test.png").write_bytes(png(b"\x13\xa5\xaa\xff"))
    (root/"blue.png").write_bytes(png(b"\x31\x44\xff\xff"))
    (root/"red.png").write_bytes(png(b"\xf1\x32\x22\xff"))
    (root/"sample.moc3").write_bytes(b"MOC3 mock fixture only")
    spec = {"Version": 3, "FileReferences": {"Moc": "sample.moc3", "Textures": ["textures/test.png"]}}
    for name in ["sample", "unsupported"]:
        (root/(name+".model3.json")).write_text(json.dumps(spec))
    source = root/"library.json"
    source.write_text(json.dumps({"looks": [
        {"character": "Local", "costume": "SDK", "file": "sample.model3.json"},
        {"character": "Color", "costume": "Red", "file": "red.png"},
        {"character": "Color", "costume": "Blue", "file": "blue.png"},
        {"character": "Unsupported", "costume": "Fallback", "file": "unsupported.model3.json"},
    ]}))
    data = pack(source, "HopAxis original test only", library=True)
    runtime = preset(core, pixi, display)
    return data, runtime


def exercise(lab):
    def configure(pid):
        lab.button("plugin-permissions", pid)
        lab.button("plugin-widget-config")

    def install(pid):
        lab.button("plugin-market")
        lab.button("plugin-acquire", pid)
        lab.button("plugin-manage", pid+"/install")
        lab.submit()
        lab.button("plugin-permissions", pid)
        assert not lab.loc("[data-do=plugin-widget-config]").count()
        lab.button("plugin-trust")
        lab.submit()
        lab.button("plugin-widget-config")
        expect(lab.field("widgetEnabled")).not_to_be_checked()
        lab.field("widgetEnabled").check()
        lab.field("widgetPortal").check()
        lab.field("widgetPublic").check()
        if pid == CRISP:
            lab.field("widgetWebsite").fill("bad")
            lab.field("widgetPosition").select_option("left")
            lab.field("widgetTheme").select_option("teal")
            lab.field("widgetConsent").check()
            lab.submit()
            expect(lab.loc("#sheet-error")).to_contain_text("Website ID")
            lab.field("widgetWebsite").fill(WEBSITE.upper())
            expect(lab.loc("[data-widget-preview]")).to_have_attribute("aria-label", "在线客服 · 左下 · 青")
            expect(lab.loc("[data-widget-summary]")).to_contain_text("公开首页")
            assert not lab.loc("#sheet iframe").count()
        else:
            expect(lab.field("widgetSource")).to_have_value("local")
            lab.field("widgetLook").select_option("1")
            lab.field("widgetMobile").select_option("manual")
        lab.submit()
        expect(lab.loc("#sheet-error")).to_contain_text("授权")
        lab.field("widgetConsent").check()
        lab.submit()
        expect(lab.loc("#sheet")).not_to_be_visible()

    lab.visit("apps")
    lab.button("market-home")
    install(CRISP)
    install(LIVE)
    assert not lab.call("public/widgets?surface=public")
    account = dict(email="local@widget.example", password=secrets.token_urlsafe(24))
    lab.call("commerce/accounts", account)
    p = lab.new_page(390, sandboxed_frame=True)
    p.emulate_media(reduced_motion="no-preference")
    lab.call("portal/login", account, page=p)
    requests, content, frames = [], [], []
    mode = "ready"

    def intercept(route):
        req = route.request
        # WebKit routes even in-memory blob resources through Playwright.
        if req.url.startswith("blob:null/") or req.url.startswith("blob:"+lab.origin+"/"):
            route.continue_()
            return
        if req.url.startswith(lab.origin+"/"):
            if "/components/frame?" in req.url:
                frames.append(1)
            if "/public/widgets/content?" in req.url:
                content.append(1)
                if mode == "tamper":
                    route.fulfill(status=200, content_type="application/octet-stream", body="{}")
                    return
            route.fallback()
            return
        if req.url != "https://client.crisp.chat/l.js":
            lab.errors.append("unexpected provider URL")
            route.abort()
            return
        requests.append(req.url)
        if any(req.all_headers().get(k) for k in ("referer", "cookie", "authorization")):
            lab.errors.append("credential or referrer leak")
        if mode == "block":
            route.abort()
        else:
            route.fulfill(status=200, content_type="application/javascript", body=MOCK if mode != "stall" else "void 0")

    p.route("**/*", intercept)
    p.goto(lab.origin+"/portal")
    loc = p.locator
    expect(loc("[data-widget]")).to_have_count(2)
    modal = loc(".hx-widget-dialog")
    status = loc(".hx-widget-status")
    frame = p.frame_locator(".hx-widget-dialog iframe")
    selectors = frame.locator("select")
    shot = loc(".hx-widget-bar .hx-widget-action")
    close = loc(".hx-widget-close")
    revoke = loc(".hx-widget-close-session")
    lab.evidence("widget-start", dict(published=False, before_consent=[len(requests), len(frames), len(content)]))

    def open_widget(kind):
        loc("[data-widget="+kind+"]").click()
        loc("[data-widget-load="+kind+"]").click()

    def photo(color=None):
        with p.expect_download() as download:
            shot.click()
        body = download.value.path().read_bytes()
        assert body[:8] == b"\x89PNG\r\n\x1a\n"
        assert struct.unpack(">II", body[16:24]) == (640, 800)
        assert body[25] == 6
        if color:
            rgba = frame.locator("canvas").evaluate("e=>Array.from(e.getContext('2d').getImageData(320,400,1,1).data)")
            assert rgba == list(color), rgba
        assert frame.locator("canvas").evaluate("e=>e.getContext('2d').getImageData(0,0,1,1).data[3]===0")
        if lab.out:
            (lab.out/("widget-photo-"+lab.engine+".png")).write_bytes(body)
        return sha256(body).hexdigest()

    loc("[data-widget=crisp]").click()
    loc("[data-widget-load=crisp]").evaluate("e=>e.click()")
    close.click()
    assert not requests and not frames and not content
    open_widget("crisp")
    expect(status).to_contain_text("离线")
    frame.locator("input").fill("test-only")
    frame.locator("button").click()
    expect(frame.locator("body")).to_have_text("Local echo: test-only")
    expect(status).to_contain_text("在线")
    revoke.click()
    expect(loc("iframe")).to_have_count(0)
    for mode in ("block", "tamper", "stall"):
        before = len(requests)
        open_widget("crisp")
        expect(status).to_contain_text("连接失败", timeout=18000)
        assert len(requests) == before + int(mode != "tamper")
        assert not loc("iframe").count()
        modal.locator(".hx-widget-action").click()
        expect(loc("[data-widget-load=crisp]")).to_be_visible()
        close.click()
        assert len(requests) == before + int(mode != "tamper")
    mode = "ready"
    open_widget("crisp")
    expect(status).to_contain_text("离线")
    p.context.set_offline(True)
    expect(status).to_contain_text("网络已离线")
    p.context.set_offline(False)
    close.click()
    before = len(requests)
    open_widget("live2d")
    try:
        expect(shot).to_be_enabled()
    except AssertionError:
        print("Widget state", modal.inner_text(), frame.locator("body").inner_text(), lab.errors, flush=True)
        raise
    expect(selectors.first).to_have_value("Color")
    a = photo(b"\xf1\x32\x22\xff")
    selectors.last.select_option("Blue")
    b = photo(b"\x31\x44\xff\xff")
    assert a != b
    selectors.first.select_option("Local")
    expect(frame.locator("body")).to_have_attribute("data-sample", "adapter-ok")
    frame.locator("canvas").click()
    expect(frame.locator("body")).to_have_attribute("data-tap", "yes")
    selectors.first.select_option("Unsupported")
    expect(frame.locator("body")).to_have_attribute("data-disposed", "yes")
    expect(frame.locator("output")).to_contain_text("无法绘制")
    expect(shot).to_be_disabled()
    frame.get_by_text("试用原创示例").click()
    expect(shot).to_be_enabled()
    expect(frame.locator("small")).to_contain_text("原创示例")
    frame.get_by_text("暂停").click()
    frame.get_by_text("镜像").click()
    frame.locator("input[type=range]").press("ArrowLeft")
    selectors.last.select_option(index=1)
    demo = photo()
    selectors.first.select_option(index=1)
    assert demo != photo()
    assert not modal.evaluate("e=>e.scrollWidth>e.clientWidth+1")
    if lab.out:
        modal.screenshot(path=lab.out/("widget-demo-"+lab.engine+".png"), caret="initial")
    revoke.click()
    assert len(requests) == before
    p.emulate_media(reduced_motion="reduce")
    expect(loc("[data-widget=live2d]")).to_have_count(0)
    expect(loc("[data-widget=crisp]")).to_be_visible()
    p.emulate_media(reduced_motion="no-preference")
    lab.page.evaluate("localStorage.setItem('hopaxis-language','en')")
    lab.page.reload()
    lab.loc("#plugin-query").fill(LIVE)
    configure(LIVE)
    expect(lab.loc("#sheet")).to_contain_text("Licensed local library")
    lab.field("widgetSource").select_option("demo")
    lab.field("widgetConsent").check()
    lab.submit()
    expect(lab.loc("#sheet")).not_to_be_visible()
    site = lab.call("site")
    site["draft"]["enabled"] = True
    cmd = dict(action="preview", version=site["version"], site=site["draft"])
    proof = lab.call("site", cmd)["proof"]
    lab.call("site", {**cmd, "action": "publish", "proof": proof})
    p.evaluate("localStorage.setItem('hopaxis-language','en')")
    p.goto(lab.origin+"/")
    expect(loc("[data-widget=live2d]")).to_have_text("Live2D companion")
    open_widget("live2d")
    expect(frame.locator("small")).to_contain_text("Original demo")
    expect(shot).to_have_text("Save transparent PNG")
    revoke.click()
    open_widget("crisp")
    expect(status).to_contain_text("offline")
    lab.loc("#plugin-query").fill(CRISP)
    lab.button("plugin-permissions", CRISP)
    lab.button("plugin-trust")
    lab.submit()
    expect(status).to_contain_text("revoked", timeout=16000)
    assert not loc("iframe").count()
    assert len(requests) == before+1
    lab.button("plugin-trust")
    lab.submit()
    lab.button("plugin-widget-config")
    expect(lab.field("widgetWebsite")).to_have_value("")
    expect(lab.field("widgetEnabled")).not_to_be_checked()
    expect(lab.loc("#sheet")).to_contain_text("Local preview")
    assert not lab.errors, lab.errors
    lab.evidence("widget-checks", dict(provider="local mock only", attempts=len(requests), tamper_blocked=True,
                  consent=True, revocation=True, offline=True, switched=True, demo=True, adapter="test doubles",
                  transparent_png=True, locales=["zh-CN", "en"], errors=lab.errors))


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as folder:
        root = Path(folder)
        data, runtime = fixture(root)
        path, sidecar = root/"data.json", root/"preset.js"
        path.write_bytes(data)
        sidecar.write_bytes(runtime)
        path.chmod(0o600)
        sidecar.chmod(0o600)
        run(exercise, dict(HOPAXIS_LIVE2D_BUNDLE=str(path), HOPAXIS_LIVE2D_SHA256=sha256(data).hexdigest(),
                           HOPAXIS_LIVE2D_RUNTIME=str(sidecar), HOPAXIS_LIVE2D_RUNTIME_SHA256=sha256(runtime).hexdigest()))
