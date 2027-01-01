#!/usr/bin/env python3
"""Run only in a private loopback lab. Five Nodes use their real mTLS sessions."""
import argparse
import contextlib
from pathlib import Path
import secrets
import socket
import socketserver
import tempfile
import threading

from playwright.sync_api import expect, sync_playwright
from test_target_pools import Echo, HOST, ports, sample, wait
from test_ui import launch, running

def lab(binary, engine, mobile, shots):
    with contextlib.ExitStack() as stack:
        root=Path(stack.enter_context(tempfile.TemporaryDirectory(prefix='hopaxis-group-')))
        ctl, public, middle, reverse, end, spare, sink, *tests=ports(12)
        for typ in (socketserver.ThreadingTCPServer,socketserver.UDPServer):
            srv=stack.enter_context(typ((HOST,sink),Echo))
            srv.tag=b'A'
            threading.Thread(target=srv.serve_forever,daemon=True).start()
            stack.callback(srv.shutdown)
        secret=secrets.token_urlsafe(25)
        origin=f'https://{HOST}:{ctl}'
        stack.enter_context(running(binary,['controller','--listen',f'{HOST}:{ctl}','--data',root/'controller'],HOPAXIS_ADMIN_PASSWORD=secret))
        def ready():
            try:
                socket.create_connection((HOST,ctl),.2).close()
                return True
            except OSError:
                return False
        wait('controller',ready)
        width=390 if mobile else 1360
        p=engine.new_page(ignore_https_errors=True,locale='zh-CN',viewport={'width':width,'height':880},reduced_motion='reduce',service_workers='block')
        stack.callback(p.close)
        p.set_default_timeout(8500)
        errors=[]
        p.on('pageerror',lambda e: errors.append(str(e)))
        p.route('**/*',lambda route:route.continue_() if route.request.url.startswith(origin+'/') else route.abort())
        q=p.locator
        def api(path,data=None):
            url=f'{origin}/api/v2/{path}'
            result=p.request.post(url,data=data) if data is not None else p.request.get(url)
            assert result.ok,(result.status,result.text()[:150])
            return result.json()
        def press(selector):
            q(selector+':visible').first.click()
            expect(q('body.busy')).to_have_count(0)
        def btn(action):
            press('[data-do='+action+']')
        def submit():
            press('#sheet button[type=submit]')
            if q('#sheet-error:visible').count():
                raise AssertionError(q('#sheet-error').inner_text())
        def field(key):
            return q('#sheet [name='+key+']:visible')
        def check():
            assert p.evaluate('document.documentElement.scrollWidth<=innerWidth+1')
            assert not errors,errors
        def screenshot(label):
            if shots:
                shots.mkdir(parents=True,exist_ok=True)
                p.screenshot(path=str(shots/f'{width}-{label}.png'))
        p.goto(origin + "/admin",wait_until='networkidle')
        q('#password').fill(secret)
        press('#login button[type=submit]')
        expect(q('.welcome')).to_be_visible()
        pool={'front':public,'mid':middle,'ix':reverse,'end':end,'spare':spare}
        cat=dict(nodes=[dict(id=k,name=k,bind=HOST,address=HOST,egress_ip=HOST,pool=str(v)) for k,v in pool.items()],
                 templates=[dict(id='entry',name='公共入口',driver='native',protocol='both',allow=[HOST],paths=[dict(entry='front')],meter=True),
                            dict(id='tunnel',name='专用隧道',driver='gost',protocol='both',allow=[HOST],paths=[dict(entry='mid',hops=['ix'])])])
        initial=api('plans',dict(revision=0,catalog=cat))
        assert api('plans/'+initial['id']+'/apply',{})['job']['status']=='succeeded'
        fingerprint=api('state')['fingerprint']
        children={}
        for j,k in enumerate(pool):
            token=root/(k+'.token')
            token.write_text(api('nodes/'+k+'/enroll',{})['token'])
            token.chmod(0o600)
            children[k]=stack.enter_context(running(binary,['node','--data',root/k,'--id',k,'--controller',origin,'--fingerprint',fingerprint,'--token-file',token],HOPAXIS_OBSERVE_PORT=str(tests[j])))
        wait('enrollment',lambda:all(n['online'] for n in api('state')['nodes']))
        p.goto(origin+'/admin#forward-groups')
        p.reload(wait_until='networkidle')
        expect(q('#forward-groups')).to_contain_text('先选择')
        btn('fg-create')
        field('group_title').fill('混合路径')
        field('front').select_option('entry')
        field('member_name').fill('主成员')
        field('step_type').select_option('tunnel')
        expect(field('step_node')).to_have_value('mid')
        press('[data-change=step-add]')
        field('step_node').nth(1).select_option('end')
        press('[data-change=member-add]')
        field('member_name').nth(1).fill('备选')
        field('step_node').nth(2).select_option('spare')
        field('rule_name').fill('测试业务')
        field('rule_target').fill(f'{HOST}:{sink}')
        field('rule_port').fill(str(public))
        check()
        screenshot('form')
        submit()
        expect(q('#sheet')).to_contain_text('确认后的入口')
        check()
        submit()
        def confirmed(n):
            current=api('forward-groups')
            return len(current['events'])>=n and current['events'][0]['success']
        wait('create group',lambda:confirmed(1),30)
        for udp in (False,True):
            assert sample(public,udp=udp)==b'A'
        def switchable():
            data=next(iter(api('forward-groups')['groups'].values()))
            return all(x['ok'] for x in data['samples'])
        wait('member readiness',switchable,80)
        btn('fg-fetch')
        expect(q('[data-do=fg-switch]')).to_be_visible()
        screenshot('active')
        check()
        q('[data-group-id] summary').filter(has_text='业务规则与入口').click()
        btn('fg-speed')
        submit()
        expect(q('#sheet-title')).to_have_text('确认整链测速')
        expect(q('#sheet')).to_contain_text('ix → end')
        submit()
        def rate():
            jobs=api("observe/tests")
            if not jobs or not jobs[0]['finished']:
                return False
            report=jobs[0]
            assert len(report['steps'])==4 and all(leg['result']['status']=='done' for leg in report['steps']),report
            return True
        expect(q('[data-do=observe-view][data-id=speed]')).to_have_attribute('aria-pressed','true')
        expect(q('#observe-results .observe-speed')).to_be_visible()
        wait('four authenticated participants',rate,40)
        print('PASS joint four-node speed check',flush=True)
        p.goto(origin+'/admin#forward-groups')
        p.reload(wait_until='networkidle')
        expect(q('[data-do=fg-switch]')).to_be_visible()
        btn('fg-switch')
        expect(q('#sheet-title')).to_have_text('手动切换')
        submit()
        wait('switch',lambda:confirmed(2),25)
        data=api('forward-groups')
        assert data['events'][0]['action']=='switch'
        active=next(iter(data['groups'].values()))
        assert active['group']['selected']==active['group']['members'][1]['id']
        children['mid'].terminate()
        children['mid'].wait(timeout=6)
        for udp in (False,True):
            assert sample(public,udp=udp)==b'A'
        btn('fg-fetch')
        expect(q('[data-selected=true]')).to_contain_text('备选')
        check()
        screenshot('after-switch')
        print('PASS',width,'mixed GOST and native group, both protocols, stable entry after switch and loss of former member',flush=True)

if __name__=='__main__':
    args=argparse.ArgumentParser(description=__doc__)
    args.add_argument('binary',type=Path)
    args.add_argument('--browser',choices=['both','chromium','webkit'],default='both')
    args.add_argument('--shots',type=Path)
    opt=args.parse_args()
    with sync_playwright() as pw:
        for name in (['chromium','webkit'] if opt.browser=='both' else [opt.browser]):
            with launch(pw,name) as browser:
                lab(opt.binary.resolve(),browser,name=='webkit',opt.shots)
