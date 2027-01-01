#!/usr/bin/env python3
"""D04. Real controller and browsers. A fixture supplies the only off-site frame."""
import secrets
from playwright.sync_api import expect
from isolated_next import run


def journey(lab):
    tab, loc = lab.page, lab.loc
    # Existing admin cookies and old bookmarks must not turn the root into
    # a console. The independent admin session should remain usable.
    tab.goto(lab.origin + "/#routes", wait_until="networkidle")
    expect(loc("#portal-login")).to_be_visible()
    expect(loc('#login, #shell, a[href^="/admin"]')).to_have_count(0)
    lab.call("state")
    lab.visit("website")
    expect(loc("#site-editor h2").first).to_be_visible()
    visitor = lab.new_page(sandboxed_frame=True)
    lab.call("public/home", code=404, page=visitor)
    lab.call("site", code=401, page=visitor)
    lab.button("site-edit")
    lab.field("enabled").check()
    lab.field("title").fill("连接你的服务")
    lab.field("text").fill("集中管理你的转发线路，查看实时用量和订阅。")
    lab.field("source").fill("""<h2>服务指南</h2><p>首次使用时，请先登录用户中心，查看可用的入口和端口。</p>
<script>window.bad=true</script><a href="https://docs.example.org/" onclick="bad()">查看说明</a>
<img src="https://bad.invalid/s.png"><iframe srcdoc="not allowed"></iframe><form action="/api/v2/logout"></form>""")
    keys = {}
    for role, title, icon in [("public","使用指南","info"), ("admin","管理员手册","globe"),
                             ("customer","我的文档","card"), ("observer","运维说明","pulse"), ("guest","常见问题","link")]:
        lab.button("site-add")
        area = loc(".hx-page-row").last
        keys[role] = area.get_attribute("data-site-page")
        area.locator("[name=name]").fill(title)
        area.locator("[name=icon]").select_option(icon)
        area.locator("[name=url]").fill("https://docs.example.org/"+role)
        area.locator("[name="+("public" if role == "guest" else role)+"]").check()
        if role not in ("guest", "customer"):
            area.locator("[name=mode]").select_option("embed")
    loc(".hx-page-row [data-do=site-up]").last.click()
    assert loc(".hx-page-row").last.get_attribute("data-site-page") == keys["observer"]
    lab.button("site-save")
    expect(loc("#sheet")).not_to_be_visible()
    lab.call("public/home", code=404, page=visitor)
    lab.button("site-view")
    expect(loc("#sheet .plan-copy h4")).to_have_text("服务指南")
    expect(loc("#sheet .plan-copy a,#sheet .plan-copy img,#sheet iframe,#sheet .plan-copy script")).to_have_count(0)
    lab.submit()
    expect(loc("#sheet")).not_to_be_visible()
    expect(loc(".nav-group .hx-custom-link")).to_have_text("管理员手册")
    visitor.route(lab.api+"public/home", lambda route: route.fulfill(status=503, json={}), times=1)
    visitor.goto(lab.origin)
    expect(visitor.locator(".hx-home-failure")).to_be_visible()
    expect(visitor.locator('#login, a[href^="/admin"]')).to_have_count(0)
    visitor.locator(".hx-home-failure button").click()
    expect(visitor.locator(".hx-site-heading h1")).to_have_text("连接你的服务")
    expect(visitor.locator("#login,a[href='/admin']")).to_have_count(0)
    canvas = visitor.locator("canvas")
    visitor.wait_for_function("()=> document.querySelector('canvas')?.width>300")
    prior = canvas.evaluate("el=>el.toDataURL()")
    canvas.press("ArrowLeft")
    visitor.wait_for_function("s=>document.querySelector('canvas').toDataURL()!==s", arg=prior)
    canvas.press("Home")
    canvas.blur()
    published = lab.call("public/home", page=visitor)
    assert [p["name"] for p in published["links"]] == ["使用指南","常见问题"]
    assert not any(x in str(published) for x in ["bad.invalid", "not allowed", "管理员手册", "source", "docs.example", "window.bad"])
    assert visitor.evaluate("!window.bad")
    visitor.locator(".hx-widget-action").first.wait_for(state="hidden")
    if lab.out:
        lab.out.mkdir(parents=True, exist_ok=True)
        visitor.screenshot(path=lab.out/("public-"+lab.engine+".png"), full_page=True)
    visitor.set_viewport_size({"width": 345, "height": 780})
    visitor.evaluate("localStorage.setItem('hopaxis-language','en');localStorage.setItem('hopaxis-theme','dark')")
    visitor.reload()
    expect(visitor.locator("a[href='/portal']")).to_have_text("Open user center")
    expect(visitor.locator(".hx-site-heading h1")).to_have_text("连接你的服务")
    assert visitor.evaluate("document.documentElement.scrollWidth<=innerWidth")
    if lab.out:
        visitor.screenshot(path=lab.out/("mobile-"+lab.engine+".png"), full_page=True)
    def visit(page, audience, ident, code, check=None):
        res = page.request.get(lab.origin+"/pages/"+audience+"/"+keys[ident], max_redirects=0)
        assert res.status == code, (audience, ident, code, res.status)
        if check:
            check(res)
        return res
    for role in ["admin", "customer", "observer"]:
        visit(visitor, role, role, 404)
    assert visit(visitor, "public","guest",303).headers["location"]=="https://docs.example.org/guest"
    assert "allow-same-origin" not in visit(tab,"admin","admin",200).text()
    visit(tab,"observer","observer",404)
    def mock(route):
        assert "referer" not in route.request.headers
        route.fulfill(content_type="text/html",body="""<script>
let isolated=false
try{const secret=parent.document.body.textContent}catch(e){isolated=true}
try{window.top.document.body.innerHTML='replaced'}catch(e){}
document.title=isolated?'separated':'leak'
</script>""")
    visitor.route("https://docs.example.org/public", mock)
    visitor.locator(".hx-custom-link").first.click()
    iframe = visitor.locator("iframe")
    expect(iframe).to_have_attribute("sandbox", "allow-scripts")
    expect(iframe).to_have_attribute("referrerpolicy", "no-referrer")
    expect(visitor.locator("header a:last-child")).to_have_attribute("rel", "noopener noreferrer")
    visitor.frame_locator("iframe").locator("html").wait_for(state="attached")
    assert visitor.frames[-1].title()=="separated"
    for role in ["observer","auditor"]:
        user = lab.new_page()
        creds={"username":"user"+role,"password":secrets.token_urlsafe(23)}
        lab.call("staff",{**creds,"role":role,"mfa":False})
        lab.call("login",creds,page=user)
        lab.call("site",code=403,page=user)
        lab.call("site",{},code=403,page=user)
        user.goto(lab.origin+"/admin#more")
        expect(user.locator(".feature-groups")).to_be_visible()
        expect(user.locator(".feature-groups .hx-custom-link")).to_have_count(int(role=="observer"))
        visit(user,"observer","observer",200 if role=="observer" else 404)
        visit(user,"admin","admin",404)
    user = lab.new_page(390)
    creds={"email":"reader@site.test","password":secrets.token_urlsafe(23)}
    lab.call("commerce/accounts",creds)
    lab.call("portal/login",creds,page=user)
    user.goto(lab.origin+"/portal")
    expect(user.locator("#portal-nav .hx-custom-link")).to_have_count(1)
    visit(user,"customer","customer",303)
    visit(user,"admin","admin",404)
    visit(user,"customer","observer",404)
    lab.call("site",code=401,page=user)
    lab.button("site-edit")
    lab.field("layout").select_option("journal")
    lab.field("enabled").uncheck()
    lab.submit()
    expect(loc(".hx-journal")).to_be_visible()
    lab.submit()
    lab.call("public/home",code=404,page=visitor)
    visit(visitor,"public","public",404)
    visitor.goto(lab.origin)
    expect(visitor.locator("#portal-login")).to_be_visible()
    expect(visitor.locator("form#login,a[href='/admin']")).to_have_count(0)
    for path in ["/portal","/status","/admin"]:
        assert visitor.request.get(lab.origin+path).status==200
    visit(user,"customer","customer",303)
    lab.button("site-view","2")
    lab.submit()
    assert lab.call("public/home",page=visitor)==published
    lab.evidence("d04",{"draft":True,"published":True,"history":[2,3,4],"roles":["public","customer","admin","observer","auditor"],"frame":"mock, origin inaccessible","mobile":"345px dark English","restored":True})


if __name__=="__main__":
    run(journey)
