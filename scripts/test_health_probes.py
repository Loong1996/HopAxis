#!/usr/bin/env python3
"""Real authenticated Node checks in an isolated internal-only Docker network.

Only targets in the two ephemeral echo containers are admitted. Test server
keys stay in a private temporary directory and the server's disposable /tmp.
No permissions, tools or network changes are installed on the host.
"""
import argparse
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile
import time

import test_selfservice_next as lab
from test_selfservice_next import docker, wait
from test_ui import launch

SERVER = r"""
const fs=require('node:fs')
const serve=(req,res)=>{
  const good=req.method==='HEAD'&&!req.headers.cookie&&!req.headers.authorization
  fs.appendFileSync('/tmp/health-log',JSON.stringify({method:req.method,path:req.url,
    good,host:req.headers.host})+'\n')
  if(!good)return res.writeHead(403).end()
  if(req.url==='/slow')return setTimeout(()=>res.writeHead(204).end(),1700)
  if(req.url==='/redirect')return res.writeHead(302,{Location:'/must-not-follow'}).end()
  res.writeHead(req.url==='/ok'?204:503).end()
}
require('node:http').createServer(serve).listen(18080,'0.0.0.0')
require('node:https').createServer({key:fs.readFileSync('/tmp/checks-key.pem'),
  cert:fs.readFileSync('/tmp/checks-ca.pem')},serve).listen(18443,'0.0.0.0',
  ()=>fs.writeFileSync('/tmp/health-ready','ready'))
"""

def service_policy(args, ctl, block):
    with tempfile.TemporaryDirectory(dir=args.work) as raw:
        work=Path(raw)
        config=work/'openssl.cnf'
        config.write_text("""[req]
prompt = no
distinguished_name = dn
x509_extensions = v3
[dn]
CN = health.customer.test
[v3]
basicConstraints = critical, CA:TRUE
keyUsage = digitalSignature,keyEncipherment,keyCertSign
extendedKeyUsage = serverAuth
subjectAltName = DNS:health.customer.test
""")
        key,pem=work/'key',work/'crt'
        subprocess.run(['openssl','req','-x509','-newkey','rsa:2048','-nodes','-sha256','-days','1',
                        '-config',str(config),'-keyout',str(key),'-out',str(pem)],check=True,
                       capture_output=True,timeout=20)
        docker('exec','-i',args.echo_a,'sh','-c','umask 077; cat >/tmp/checks-key.pem',stdin=key.read_bytes())
        for target in (ctl,args.echo_a):
            docker('exec','-i',target,'sh','-c','umask 077; cat >/tmp/checks-ca.pem',stdin=pem.read_bytes())
    docker('exec','-d',args.echo_a,'node','-e',SERVER)
    wait(lambda:docker('exec',args.echo_a,'sh','-c','if test -f /tmp/health-ready; then echo ready; fi'),'private service')
    ip=block+'3'
    names=('https://health.customer.test:18443/ok','https://invalid.customer.test:18443/ok',
           'http://'+ip+':18080/unexpected','http://'+ip+':18080/slow','http://'+ip+':18080/redirect')
    checks=[dict(kind=url.split(':')[0],target=url,address=ip) for url in names]
    checks.extend([dict(kind='tcping',target=ip+':443'),dict(kind='ping',target=ip)])
    return {'version':1,'checks':checks}

def set_policy(ctl,value):
    docker('exec','-i',ctl,'sh','-c',
           'umask 077; mkdir -p /tmp/front; cat >/tmp/front/.network-tests && mv /tmp/front/.network-tests /tmp/front/network-tests.json',
           stdin=json.dumps(value).encode())

def state(admin):
    return admin('health-probes?node=front')

def edit(admin,action,**fields):
    return admin('health-probes',dict(node='front',version=state(admin)['version'],action=action,**fields))

@contextmanager
def browsers(args,origin,secret):
    from playwright.sync_api import sync_playwright, expect
    capture=args.work/(getattr(args,'capture','health-')+args.browser)
    capture.mkdir(exist_ok=True)
    issues=[]
    requests=[]
    with sync_playwright() as pw:
        browser=launch(pw,args.browser)
        try:
            def page():
                tab=browser.new_page(ignore_https_errors=True,locale='zh-CN',reduced_motion='reduce',
                                     viewport={'width':1370,'height':900})
                tab.set_default_timeout(15000)
                tab.route('**/*',lambda r:r.continue_() if r.request.url.startswith(origin+'/') else r.abort())
                tab.on('pageerror',lambda exc: issues.append(str(exc)[:85]))
                def response(r):
                    path=r.url.split('?',1)[0].removeprefix(origin)
                    if path in ('/api/v2/observe/carriers','/api/v2/health-probes','/api/v2/health-probes/access',
                                '/api/v2/selfservice','/api/v2/portal/selfservice','/api/v2/portal/service-live',
                                '/api/v2/management-relays','/api/v2/management-relays/preview','/api/v2/management-relays/apply',
                                '/api/v2/portal/network-tests','/api/v2/portal/tickets'):
                        requests.append([r.request.method,path,r.status])
                tab.on('response',response)
                return tab
            def picture(tab,name):
                assert not tab.locator('input[type=password]:visible, #join-token, #discover-key').count()
                overflow=tab.evaluate("""Array.from(document.querySelectorAll('html,main,.sheet-body,.network-tests,.probe-card'))
                     .filter(el=>el.scrollWidth>el.clientWidth+1).map(el=>el.id||el.className||el.tagName)""")
                assert not overflow,(name,overflow)
                tab.screenshot(path=capture/(name+'.png'))
            panel=page()
            panel.goto(origin+'/admin#health-probes',wait_until='networkidle')
            panel.locator('#password').fill(secret)
            panel.locator('#login [type=submit]').click()
            expect(panel.locator('#health-probes [name=probe_node]')).to_be_visible()
            yield panel,page,picture
            assert not issues,issues
            (capture/getattr(args,'request_log','requests.json')).write_text(json.dumps(requests,indent=2)+'\n')
        finally:
            browser.close()

def click(page,op,index=0):
    page.locator(f'[data-do="{op}"]:visible').nth(index).click()

def submit(page):
    from playwright.sync_api import expect
    page.locator('#sheet [type=submit]').click()
    page.wait_for_selector('body:not(.busy)',state='attached')
    if page.locator('#sheet-error:visible').count():
        raise AssertionError(page.inner_text('#sheet-error')[:120])
    expect(page.locator('#sheet')).to_be_hidden()

def check_probes(args,admin,panel,picture,policy,summary):
    from playwright.sync_api import expect
    click(panel,'probe-add')
    form=panel.locator('#sheet')
    form.locator('[name=probe_alias]').fill('HTTPS 就绪检查')
    form.locator('[name=probe_expected]').fill('204')
    form.locator('[name=probe_interval]').fill('300')
    picture(panel,'new-service')
    submit(panel)
    wait(lambda:state(admin)['checks'][0]['history'],'first authorized HEAD')
    click(panel,'probe-refresh')
    expect(panel.locator('.probe-card').first).to_contain_text('HTTP 204')
    click(panel,'probe-retest')
    wait(lambda:len(state(admin)['checks'][0]['history'])>=2,'manual check')
    click(panel,'probe-refresh')
    click(panel,'probe-history')
    expect(form).to_contain_text('手动复测')
    picture(panel,'history')
    click(panel,'close')
    click(panel,'probe-pause')
    expect(panel.locator('.probe-card').first).to_contain_text('已暂停')
    click(panel,'probe-resume')
    wait(lambda:state(admin)['checks'][0]['history'],'resumed')
    for i,ep in enumerate(policy['checks'][1:],1):
        spec={'alias':['','证书主机名','状态码','超时','不跟随跳转','TCP 连接','ICMP 回显'][i],
              'endpoint':ep,'interval':300,'timeout_ms':500 if i==3 else 2200,
              'failures':1,'recoveries':2,'expected':204 if i<5 else 0}
        edit(admin,'save',check=spec)
    wait(lambda:all(row['history'] for row in state(admin)['checks']),'all server checks',85)
    rows=state(admin)['checks']
    codes=[row['history'][-1]['code'] for row in rows]
    assert codes[:6]==['reachable','certificate','status','timeout','status','reachable'],codes
    assert codes[6] in ('reachable','permission','family'),codes
    events=[json.loads(line) for line in docker('exec',args.echo_a,'cat','/tmp/health-log').splitlines()]
    assert events and all(x['good'] and x['path']!='/must-not-follow' for x in events)
    assert any(x['host']=='health.customer.test:18443' for x in events)
    summary.update(service=codes,head_count=len(events),http_responses=[x['history'][-1].get('http',0) for x in rows])
    click(panel,'probe-refresh')
    expect(panel.locator('.probe-card')).to_have_count(7)
    picture(panel,'overview')
    panel.set_viewport_size({'width':390,'height':844})
    picture(panel,'mobile')
    panel.evaluate("localStorage.setItem('hopaxis-language','en')")
    panel.reload(wait_until='networkidle')
    expect(panel.locator('.probe-card')).to_have_count(7)
    expect(panel.locator('#health-probes')).to_contain_text('Certificate verification failed')
    picture(panel,'mobile-en')
    print('PASS',args.browser,'HTTPS HEAD, cert mismatch, HTTP status, timeout, no redirect, TCP, Ping',codes[-1],flush=True)

def run(args):
    summary={'pass':False,'sha256':hashlib.sha256(args.binary.read_bytes()).hexdigest()}
    with lab.isolated(args) as (ctl,block,admin,client,port,password):
        policy=service_policy(args,ctl,block)
        set_policy(ctl,policy)
        lab.prepare(ctl,admin,client,health_trust=True)
        wait(lambda:state(admin)['manifest']['state']=='ready','Node local permissions')
        with browsers(args,f'https://127.0.0.1:{port}',password) as (panel,page,picture):
            check_probes(args,admin,panel,picture,policy,summary)
        set_policy(ctl,{'version':1})
        wait(lambda:not any(x['enabled'] for x in state(admin)['checks']),'revocation',60)
        summary.update(pass_local_revocation=True)
    summary['pass']=True
    (args.work/('health-'+args.browser)/'results.json').write_text(json.dumps(summary,indent=2)+'\n')

def parse_options():
    os.umask(0o077)
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--binary',required=True,type=Path)
    parser.add_argument('--browser',choices=['chromium','webkit'],default='chromium')
    parser.add_argument('--work',type=Path,default=lab.ROOT/'bin/next-release/self')
    args=parser.parse_args()
    args.binary=args.binary.resolve()
    args.work=args.work.resolve()
    args.work.mkdir(parents=True,exist_ok=True)
    return args

if __name__=='__main__':
    run(parse_options())
