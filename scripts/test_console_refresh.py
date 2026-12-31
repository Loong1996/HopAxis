#!/usr/bin/env python3
"""Poll through the production refresh function without contacting the network."""
from playwright.sync_api import sync_playwright, expect
from test_ui import launch
from test_delivery_ui import ORIGIN, fixtures, DASHBOARD, CSP
from test_modules import check_layout


def exercise(browser, engine):
    errors, seen = [], []
    data = fixtures()
    catalog = data['state']['catalog']
    catalog['services'] = [dict(id='r', name='回环记录', template_id='path', target='localhost:1234', port=20220)]
    route = dict(service_id='r', entry='legacy', endpoint='entry.example.test:20220', port=20220,
                 via=['relay.example.test:20321'], listener_ids=['entry-id', 'ix-id'], target='localhost:1234')
    ports = [dict(id='entry-id', node='legacy', port=20220, role='entry', protocol='both', state='applied',
                  allow=['192.0.2.0/24'], reasons={'192.0.2.0/24':['entry']}),
             dict(id='ix-id', node='modern', port=20321, role='transit', protocol='both', state='applied',
                  allow=['2001:db8::abcd/128', '192.0.2.14/32'], reasons={'2001:db8::abcd/128':['dns'],
                  '192.0.2.14/32':['tcp','udp']}, upstream=['legacy'], services=['r'])]
    data['state']['plan'] = dict(routes=[route], listeners=[dict(id=p['id'], port=p['port'], role=p['role'],
        protocol='both', node_id=p['node'], driver='native') for p in ports])
    data['inbound-access?service=r&revision=4'] = dict(ports=ports, revision=4)
    data['inbound-access?node=modern&revision=4'] = dict(ports=ports[1:], revision=4)
    page = browser.new_page(viewport={'width': 1250, 'height': 775}, locale='zh-CN', service_workers='block')
    page.set_default_timeout(6000)
    page.on("pageerror", lambda e: errors.append(str(e)))

    def serve(r):
        url=r.request.url
        if url==ORIGIN+'/api/v2/management-traffic/live' and r.request.method=='POST':
            assert r.request.post_data_json=={'nodes':['modern']}
            return r.fulfill(json=dict(nodes=[]))
        if url.startswith(ORIGIN+'/') and r.request.method=='GET':
            key=url[len(ORIGIN)+1:]
            if not key:
                return r.fulfill(path=DASHBOARD/'index.html',headers={'Content-Security-Policy':CSP})
            if key.startswith('assets/') and key.count('/')==1 and (DASHBOARD/key).is_file():
                return r.fulfill(path=DASHBOARD/key)
            if key.startswith('api/v2/') and key[7:] in data:
                seen.append(key[7:])
                return r.fulfill(json=data[key[7:]])
        errors.append(url)
        r.abort()
    page.route('**/*',serve)
    loc=page.locator
    def poll():
        page.evaluate("async()=>{await (await import('/assets/state.js')).ui.refresh(true)}")
    page.goto(ORIGIN+'/#routes',wait_until='networkidle')
    toggle=loc('[data-do=map-access]')
    expect(toggle).to_be_visible()
    assert not any('inbound-access' in p for p in seen)
    toggle.click()
    ix=loc('[data-ports][data-node=modern]')
    expect(ix).to_contain_text('TCP 实测')
    expect(ix).to_contain_text('2001:db8::abcd/128')
    page.evaluate("""() => {
        window.kept=['.console','main','.topology','.traces path','#search','.acl-slot','.service-item'].map(s=>document.querySelector(s))
        const search=document.querySelector('#search')
        search.focus()
        search.value='回环'
        search.setSelectionRange(1,1)
        document.querySelector('.service details.fold').open=true
        window.scrollTo(0,120)
    }""")
    for i in range(4):
        data['state']['nodes'][1]['online']=bool(i%2)
        ports[1]['state']='applied' if i%2 else 'offline'
        await_count=seen.count('inbound-access?service=r&revision=4')+1
        poll()
        expect(ix).to_contain_text('已生效' if i%2 else '离线')
        assert seen.count('inbound-access?service=r&revision=4')>=await_count
        assert page.evaluate("""()=>kept.every(e=>e?.isConnected)&&document.activeElement===kept[4]&&
            kept[4].selectionStart===1&&kept[4].value==='回环'&&document.querySelector('.service details.fold').open""")
    loc('.station[data-id=modern]').click()
    loc('#sheet [data-inbound] summary').first.click()
    expect(loc('#sheet [data-port-list]')).to_contain_text('20321')
    loc('#sheet [data-inbound] input').fill('no-match')
    expect(loc('#sheet .acl-port')).to_have_count(0)
    loc('#sheet [data-inbound] input').fill('回环')
    expect(loc('#sheet .acl-port')).to_have_count(1)
    page.keyboard.press('Escape')
    if loc('dialog[open]').count():page.keyboard.press('Escape')
    for w in [390,320,1250]:
        page.set_viewport_size({'width':w,'height':760})
        if not toggle.is_visible():loc('.service-item').first.click()
        expect(ix).to_be_visible()
        check_layout(page)
    toggle.click()
    expect(loc('.acl-port')).to_have_count(0)
    page.goto(ORIGIN+'/#maintenance')
    expect(loc('#maintenance-jobs progress').first).to_be_visible()
    page.evaluate("""() => {
        window.kept=['main','#maintenance-jobs','#maintenance-jobs progress'].map(s=>document.querySelector(s))
        window.blanks=0
        new MutationObserver(()=>{if(!kept[1].isConnected || !kept[1].children.length)blanks++}).observe(document.body,{childList:true,subtree:true})
    }""")
    for i in range(3):
        value=(i+1)*1000000
        data['maintenance'][0]['download']['bytes']=value
        poll()
        expect(loc('#maintenance-jobs progress').first).to_have_attribute('value',str(value))
        assert page.evaluate('()=>!blanks&&kept.every(e=>e.isConnected)')
    assert not errors, errors
    page.close()
    print("PASS",engine,"stable shell, map, focus, details, live ACL, node filter and maintenance progress")


if __name__=='__main__':
    with sync_playwright() as p:
        for engine in ['chromium','webkit']:
            b=launch(p,engine)
            try:exercise(b,engine)
            finally:b.close()

