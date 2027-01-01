#!/usr/bin/env python3
"""Isolated UI checks for a deliberately stalled SSH probe. No network or SSH."""
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

ASSETS = Path(__file__).resolve().parents[1] / "internal/dashboard/assets"
ORIGIN = "https://console.invalid"
PAGE = """<!doctype html><html><head><meta charset=utf-8>
<link rel=stylesheet href="/assets/style.css"><link rel=stylesheet href="/assets/ssh-installs.css"><link rel=stylesheet href="/assets/install-wizard.css">
<link rel=stylesheet href="/assets/i18n.css"></head>
<body><dialog id="sheet"></dialog><div id="toast"></div>
<script type=module>
import '/assets/renderer.js'
import {ui} from '/assets/state.js'
import {openSSH} from '/assets/ssh-installs.js'
import {installI18n} from '/assets/i18n.js'
import {guarded,back,close} from '/assets/sheet.js'
const nodes=[{id:'a',name:'入口 A'},{id:'b',name:'入口 B'}]
ui.state={version:'dev',controller:'https://controller.invalid',catalog:{nodes},nodes:[]}
installI18n({ui})
document.addEventListener('click',e=>{
 const a=e.target.closest('[data-do]')?.dataset.do
 if(a==='back'||a==='close')guarded(a==='back'?back:close)
})
window.started=window.stopped=window.applied=0
const fetchOriginal=window.fetch
window.fetch=(url,init)=>{
 if(url==='/api/v2/ssh-installs/preview'){
    window.started++
    return new Promise((resolve,reject)=>init.signal.addEventListener('abort',()=>{
      window.stopped++
      reject(new DOMException('cancelled','AbortError'))
    }))
 }
 if(url==='/api/v2/ssh-installs/apply')window.applied++
 return fetchOriginal(url,init)
}
await openSSH()
window.ready=true
</script></body></html>"""


def check(browser, width, language):
    page = browser.new_page(viewport={"width": width, "height": 800})
    page.set_default_timeout(7000)
    errors = []
    page.on("pageerror", lambda error: errors.append(str(error)))
    page.add_init_script(f"localStorage.setItem('hopaxis-language','{language}')")

    def route(req):
        url = urlsplit(req.request.url)
        path = url.path
        if url.netloc == "console.invalid":
            if path == "/":
                return req.fulfill(body=PAGE, content_type="text/html")
            if path.startswith("/assets/") and Path(path).parent == Path("/assets"):
                f = ASSETS / Path(path).name
                if f.is_file() and f.suffix in (".css", ".js"):
                    return req.fulfill(path=f, content_type="text/css" if f.suffix == ".css" else "text/javascript")
            if path == "/api/v2/ssh-installs":
                return req.fulfill(json={"enabled":True, "parallel":2, "tasks":[],
                    "join_address":{"origin":"https://[2001:db8::1]:9800","revision":2},
                    "targets":[{"id":"host-"+v, "node":v, "user":"root", "host":"192.0.2."+str(n),
                                "port":22, "fingerprint":"SHA256:"+v*43} for n,v in enumerate("ab",1)]})
            if path == "/api/v2/node-packages":
                return req.fulfill(json={"settings":{"version":"dev"},"releases":[
                    {"kind":"local","version":"dev","digest":"a"*64,"files":{"join-node.sh":"b"*64}}]})
            if path == "/api/v2/management-relays":
                return req.fulfill(json={"paths":[]})
            if path == "/api/v2/public/theme":
                return req.fulfill(json={})
        errors.append("unexpected request "+path)
        return req.abort()

    page.route("**/*", route)
    page.goto(ORIGIN)
    page.wait_for_function("window.ready")
    loc = page.locator
    origins = page.evaluate("""async()=>{
        const {joinTarget}=await import('/assets/join-address.js')
        return [joinTarget({}).value, joinTarget({advertised:'https://private.test:9800'}).value,
                joinTarget({advertised:'https://127.0.0.1:9800'}).value]
    }""")
    assert origins == [ORIGIN, "https://private.test:9800", ORIGIN], origins
    csv = loc('[name=sshCSV]')
    expect(loc('[name=sshManager]')).to_have_value("https://[2001:db8::1]:9800")
    expect(loc('[name=sshManager]')).to_be_hidden()
    loc(".join-address summary").click()
    loc('[name=sshManager]').fill("https://temporary.invalid")
    loc("[data-address-reset]").click()
    expect(loc('[name=sshManager]')).to_have_value("https://[2001:db8::1]:9800")
    def load(text):
        csv.set_input_files({"name":"test.csv","mimeType":"text/csv","buffer":text.encode()})
    load("node,target,mode,drivers,password\na,host-a,native,0,forbidden\n")
    expect(loc('#sheet-error')).to_be_visible()
    load("node,target,mode,drivers\na,host-a,native,1\nb,host-b,compose,0\n")
    expect(loc(".ssh-row")).to_have_count(2)
    for auth in loc("[name=sshAuth]").all():
        auth.select_option("password")
    for i,box in enumerate(loc("[name=sshPassword]").all()):
        box.fill("synthetic-only-"+str(i))
    loc('[name=sshAuthorize]').check()
    for n,action in enumerate(("back","escape","close"),1):
        loc('#sheet [type=submit]').click()
        page.wait_for_function("n=>window.started===n",arg=n)
        expect(loc('#sheet [data-do=back]')).to_have_text("Stop preflight" if language=="en" else "停止预检")
        assert loc('.ssh-form').evaluate("e=>e.inert")
        assert page.evaluate("document.querySelector('.sheet-body').scrollWidth <= document.querySelector('.sheet-body').clientWidth+1")
        if action=="escape":
            page.keyboard.press("Escape")
        else:
            loc(f'#sheet [data-do={action}]').click()
        page.wait_for_function("n=>window.stopped===n&&!document.body.classList.contains('busy')",arg=n)
        expect(loc("#ssh-checking")).to_be_hidden()
        expect(loc("[name=sshPassword]").first).to_have_value("synthetic-only-0")
        assert not loc('.ssh-form').evaluate("e=>e.inert")
    loc('#sheet [data-do=back]').click()
    expect(loc('#sheet input')).to_have_count(0)
    assert page.evaluate("window.applied===0 && !JSON.stringify(localStorage).includes('synthetic-only-')")
    assert not errors, errors
    page.close()
    print("PASS", browser.browser_type.name, width, language, "CSV, cancellation, preserved inputs, close, no submit")


if __name__ == "__main__":
    with sync_playwright() as pw:
        for engine in (pw.chromium, pw.webkit):
            args = {"channel":"chrome"} if engine.name=="chromium" and not Path(engine.executable_path).is_file() else {}
            browser=engine.launch(**args)
            for size,language in ((320,"en"),(1440,"zh-CN")):
                check(browser, size, language)
            browser.close()
