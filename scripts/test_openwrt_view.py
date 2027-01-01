"""Run the installed LuCI module in real browsers, on an entirely local mock router."""
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect, sync_playwright
from test_ui import launch


TOKEN = "TestOnlySyntheticABC99999"
DAY = "2026-12-30"
REVISION = "7" * 64
PREPARE = r"""async ({source,mode})=>{
  const model=window.fixture={calls:[],messages:[],polls:new Set(),options:{},blocked:[],requests:[]}
  const E=(tag,values={},text='')=>Object.assign(document.createElement(tag),values,{textContent:text})
  const modal=E('section',{id:'modal'})
  const out=E('output',{id:'messages'})
  const appHost=E('div',{id:'application'})
  document.body.append(modal,out,appHost)
  if(mode==='untrusted') Object.defineProperty(window,'isSecureContext',{value:false})
  const nativeFetch=window.fetch.bind(window)
  window.fetch=async(url,o)=>{
    model.requests.push([o.method,o.mode,o.credentials,o.redirect,o.cache,o.referrerPolicy])
    const response=await nativeFetch(url,o)
    if (o.body.get('action')==='enroll' && (await response.clone().json()).ok) model.enrolled=true
    return response
  }
  const luci={env:{token:'csrf'},url:(...path)=>'/'+path.join('/')}
  const form={NamedSection:'named',Value:'value',Map:class {
    section(){return {option:(_,name)=>model.options[name]={}}}
    async render(){
      this.readonly=mode==='readonly'
      return E('main',{id:'native-form'},'UCI')
    }
  }}
  const rpc={declare:spec=>async(...args)=>{
    model.calls.push([spec.method,args])
    switch(spec.method){
      case 'status':return {first:!model.enrolled,running:!!model.enrolled,enabled:false,phase:model.enrolled?'online':'stopped'}
      case 'days':return {days:['2026-12-30','2026-12-29']}
      case 'read':
        if(args[0]==='2026-12-29')return new Promise(resolve=>model.resume=()=>resolve({
          day:args[0],revision:'8'.repeat(64),bytes:16,text:'08:00:00 stopped\n'}))
        return {day:args[0],revision:'7'.repeat(64),bytes:16,text:'04:05:06 online\nunexpected <b>never show raw input</b>\n'}
      default:return {ok:true}
    }
  }}
  const ui={
    showModal(title,nodes){modal.replaceChildren(...nodes)},
    hideModal(){modal.replaceChildren()},
    addNotification(title,node){model.messages.push(node.textContent);out.textContent=node.textContent}
  }
  const poll={
    add(fn,interval){if(interval!==10)throw new Error('poll interval');model.polls.add(fn)},
    remove(fn){model.polls.delete(fn)}
  }
  const api=new Function('view','form','rpc','poll','ui','uci','E','L',source)(
    {extend:x=>x},form,rpc,poll,ui,{load:async name=>{model.uci=name}},E,luci)
  await api.load()
  appHost.append(await api.render())
  return model.uci==='hopaxis' && model.options.controller.validate('main','https://panel.example.org:9800')===true
    && model.options.controller.validate('main','http://panel.example.org:9800')!==true
    && model.options.controller.validate('main','https://panel.example.org:9800/admin')!==true
    && model.options.id.validate('main','edge-1')===true
    && model.options.fingerprint.validate('main','7'.repeat(64))===true
}"""


def exercise(browser, source):
    """Return the actual form submissions so Node can replay them against ucode."""
    submitted = []
    for mode in ("http", "untrusted", "iframe", "readonly", "guest", "root"):
        page = browser.new_page(viewport={"width": 360, "height": 750}, service_workers="block")
        page.set_default_timeout(5000)
        failures = []
        page.on("pageerror", lambda err: failures.append(str(err)))

        def request(route):
            req = route.request
            url = urlsplit(req.url)
            assert url.hostname == "router.invalid" and not url.query
            if req.method == "GET" and url.path == "/":
                return route.fulfill(body='<!doctype html><html><body></body></html>',
                                     content_type="text/html; charset=utf-8")
            assert url.path == "/admin/hopaxis-actions" and req.method == "POST"
            assert req.headers["content-type"].startswith("application/x-www-form-urlencoded")
            if mode not in ("root","guest") or req.headers.get("origin") != "https://router.invalid:8443":
                failures.append((mode,"unexpected origin",req.headers.get("origin")))
                return route.fulfill(status=403,json={"ok":False})
            assert req.headers.get("referer","") in ("", "https://router.invalid:8443/")
            body = parse_qs(req.post_data, strict_parsing=True)
            assert all(len(v) == 1 for v in body.values())
            data = {k: v[0] for k, v in body.items()}
            assert data["token"] == "csrf"
            assert data["action"] in ("allowed", "enroll", "clear")
            if mode == "guest":
                assert data["action"] == "allowed"
            else:
                submitted.append(data)
            return route.fulfill(json={"ok": mode == "root"})

        def intercept(route):
            try:
                return request(route)
            except (AssertionError, KeyError, ValueError):
                failures.append((mode, "unexpected request"))
                return route.abort()

        page.route("**/*", intercept)
        page.goto(("http" if mode == "http" else "https") + "://router.invalid:8443/")
        root = page
        if mode == "iframe":
            page.evaluate("document.body.append(document.createElement('iframe'))")
            root = page.frames[1]
        assert root.evaluate(PREPARE, {"source": source, "mode": mode})
        loc = root.locator

        def button(text):
            return root.get_by_role("button", name=text, exact=True)

        expect(loc("#native-form")).to_have_text("UCI")
        expect(loc("pre")).to_contain_text("认证心跳正常")
        expect(loc("pre")).not_to_contain_text("never show raw input")
        assert root.evaluate("fixture.polls.size") == 1
        if mode != "root":
            expect(button("首次写入令牌")).to_have_count(0)
            expect(button("清除所选日期")).to_have_count(0)
            expect(loc("[type=password]")).to_have_count(0)
            if mode == "readonly":
                expect(button("启动")).to_have_count(0)
        else:
            first = button("首次写入令牌")
            expect(first).to_be_enabled()
            page.once("dialog", lambda dialog: dialog.dismiss())
            first.click()
            expect(loc("[type=password]")).to_have_count(0)
            page.once("dialog", lambda dialog: dialog.accept())
            first.click()
            credential = loc("input[type=password]")
            assert credential.get_attribute("name") is None and credential.get_attribute("autocomplete") == "off"
            credential.fill("invalid")
            button("确认首次写入").click()
            expect(credential).to_have_value("")
            credential.fill(TOKEN)
            saved = credential.element_handle()
            button("确认首次写入").click()
            expect(first).to_be_disabled()
            expect(loc("[type=password]")).to_have_count(0)
            assert saved.input_value() == ""
            expect(loc("#application")).to_contain_text("管理连接 在线")
            # An earlier response cannot put the wrong date or revision under Clear.
            loc("select").select_option("2026-12-29")
            expect(button("清除所选日期")).to_be_disabled()
            loc("select").select_option(DAY)
            expect(button("清除所选日期")).to_be_enabled()
            root.evaluate("fixture.resume()")
            expect(loc("pre")).to_contain_text("认证心跳正常")
            page.once("dialog", lambda dialog: dialog.accept("清除 2026-01-01"))
            button("清除所选日期").click()
            assert len(submitted) == 2
            page.once("dialog", lambda dialog: dialog.accept("清除 " + DAY))
            button("清除所选日期").click()
            expect(loc("#messages")).to_contain_text("已清除")
            for label in ("启动", "停止", "重启", "开机启动", "取消开机启动"):
                if label in ("停止","重启"):
                    page.once("dialog", lambda dialog: dialog.accept())
                button(label).click()
                expect(button(label)).to_be_enabled()
            called = root.evaluate("fixture.calls.map(entry=>entry[0])")
            assert {"start","stop","restart","enable","disable"} <= set(called)
            assert all(v == ["POST","same-origin","same-origin","error","no-store","strict-origin"]
                       for v in root.evaluate("fixture.requests"))
            assert TOKEN not in root.evaluate("JSON.stringify([fixture.calls,fixture.messages,document.body.textContent])")
        root.evaluate("document.getElementById('application').replaceChildren()")
        root.wait_for_function("fixture.polls.size===0")
        assert not failures, failures
        page.close()
    assert [item["action"] for item in submitted] == ["allowed", "enroll", "clear"]
    assert submitted[1]["credential"] == TOKEN
    assert submitted[2]["revision"] == REVISION
    return submitted


def check_view(source):
    with sync_playwright() as pw:
        packets = []
        for engine in ("chromium", "webkit"):
            browser = launch(pw, engine)
            try:
                packets.append(exercise(browser, source))
                print("PASS", engine, "LuCI permissions, enrollment, service controls, log revision and cleanup")
            finally:
                browser.close()
    assert packets[0] == packets[1]
    return packets[0]
