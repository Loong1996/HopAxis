#!/usr/bin/env python3
"""Exercise an actual v2.2.0 database upgrade, using only isolated test containers.

Build --previous from aba2308 with -ldflags "-X main.version=v2.2.0".
The two binaries and disposable customer echo hosts stay inside this run's
Docker internal network. No live database or old commands are imported.
"""
from pathlib import Path
import argparse
import hashlib
import json
import os
import secrets
import time

import test_selfservice_next as lab
from test_selfservice_next import docker,echo,wait

STOP=r"""
const fs=require('node:fs'),[binary,role,dir,signal]=process.argv.slice(1)
if(!['/fixture/hopaxis','/fixture/previous'].includes(binary)||!['controller','node'].includes(role)||!['SIGTERM','SIGKILL'].includes(signal))process.exit(3)
const owned=[]
for(const pid of fs.readdirSync('/proc').filter(t=>/^\d+$/.test(t))){
 try{
   const v=fs.readFileSync('/proc/'+pid+'/cmdline','utf8').split('\0')
   if(v[0]===binary&&v[1]===role&&v[v.indexOf('--data')+1]===dir)owned.push(+pid)
 }catch{}
}
if(owned.length!==1)process.exit(4)
process.kill(owned[0],signal)
const stop=Date.now()+15000
const check=setInterval(()=>{
 try{
  const state=fs.readFileSync('/proc/'+owned[0]+'/stat','utf8').split(') ')[1][0]
  if(state==='Z')process.exit(0)
 }catch{process.exit(0)}
 if(Date.now()>stop)process.exit(5)
},80)
"""
OLD='/fixture/previous'
NEW='/fixture/hopaxis'
BASE='portal/selfservice'
def uid():return secrets.token_hex(12)
def stop(ctl,binary,role,directory,signal='SIGTERM'):
    docker('exec',ctl,'node','-e',STOP,binary,role,directory,signal)
def start_controller(ctl,binary,client,password):
    docker('exec','-d',ctl,binary,'controller','--profile','full','--data','/tmp/controller',
           '--listen','127.0.0.1:9810','--advertise','https://127.0.0.1:9810')
    def login():
        try:
            api=client()
            api('login',dict(password=password))
            return api
        except (ConnectionError,OSError):return None
    return wait(login,'authenticated controller restart')
def start_front(ctl,binary,fingerprint):
    docker('exec','-d',ctl,binary,'node','--controller','https://127.0.0.1:9810','--fingerprint',fingerprint,
           '--id','front','--data','/tmp/front','--token-file','/tmp/enroll')
def users(admin,client,identities=None):
    out=[]
    for name in ('alice','bob'):
        if identities:
            account,creds=identities[name]
        else:
            creds=dict(email=name+'@upgrade.test',password=secrets.token_urlsafe(24))
            account=admin('commerce/accounts',creds)['id']
        api=client();api('portal/login',creds)
        out.append((account,api,creds))
    return out
def usage(admin,service):
    return sum(x['rx']+x['tx'] for x in (admin('state')['usage'] or []) if x['role']=='entry' and x['service_id']==service)
def route(admin,service):
    return next(x for x in admin('state')['plan']['routes'] if x['service_id']==service)
def snapshot(api,action,**kw):
    data=api(BASE)
    return dict(account=data['account'],version=data['version'],revision=data['revision'],action=action,**kw)
def completed(api):
    state=api(BASE)
    assert state['status'] not in ('failed','rolling_back'),state['status']
    return state if state['status']=='succeeded' else None
def monitor(api,service):
    response=api('portal/service-live',dict(services=[service]))
    row=response['services'][0]
    assert set(row)<=set(('service','state','at','rx','tx','incomplete')) and row['service']==service
    if row['state']=='live':return row
def fresh_node(admin,expect_new):
    def ready():
        node=admin('state')['nodes'][0]
        return node['online'] and ('self-target-v1' in node['drivers'])==expect_new
    wait(ready,'expected Node generation')
def legacy_setup(ctl,block,admin,client,proof):
    catalog={'nodes':[dict(id='front',name='入口',address='127.0.0.1',bind='127.0.0.1',pool='20000-20099',excluded=[20000])],
             'templates':[dict(id='legacy-template',name='旧模板内部名',driver='native',protocol='both',paths=[dict(entry='front')],meter=True,allow=['127.0.0.1'])],
             'destinations':[dict(id='legacy-destination',name='旧落地内部名',target=block+'3:8443')]}
    review=admin('plans',dict(catalog=catalog,revision=admin('state')['revision']))
    assert admin('plans/'+review['id']+'/apply',{})['job']['status']=='succeeded'
    proof['old_catalog_revision']=admin('state')['revision']
    enrollment=admin('nodes/front/enroll',{})
    fingerprint=enrollment['fingerprint']
    docker('exec','-i',ctl,'sh','-c','umask 077; cat >/tmp/enroll',stdin=enrollment['token'].encode())
    start_front(ctl,OLD,fingerprint)
    fresh_node(admin,False)
    a,b=users(admin,client)
    alice,account,creds=a;bob,other,creds2=b
    grant=dict(first=20001,last=20049,limit=3,templates=[dict(id='legacy-template',label='旧入口别名')],
               destinations=[dict(id='legacy-destination',label='旧落地别名')])
    admin('selfservice',snapshot(account,'grant',grant=grant))
    state=account(BASE)
    template=state['grant']['templates'][0]['id']
    destination=state['grant']['destinations'][0]['id']
    assert state['valid'] and 'legacy-template' not in str(state) and 'legacy-destination' not in str(state)
    req=snapshot(account,'create',name='旧自助规则',template=template,destination=destination,port=20001)
    account(BASE,dict(req,target_host=block+'3',target_port=8443),want=400)
    rule=account(BASE,req)['id']
    wait(lambda:completed(account),'legacy assignment')
    proof['echoes'].append(echo(ctl,20001,'tcp','A:8443'))
    proof['echoes'].append(echo(ctl,20001,'udp','A:8443'))
    print('PASS aba2308 created a fixed-only rule from aliases and served TCP plus UDP',flush=True)
    commerce='commerce/action'
    admin(commerce,dict(action='adjust',account=alice,text='本地测试余额',amount=1000,key=uid()))
    offer=dict(name='旧固定订阅',template='legacy-template',destination='legacy-destination',days=30,price=150,stock=1,public=True)
    plan=admin(commerce,dict(action='offer',plan=offer,revision=admin('state')['revision']))['id']
    order=dict(account=alice,id=plan,action='purchase',key=uid(),subscription_version='0')
    purchase=account('portal/action',order)
    def paid():
        row=admin('commerce/state')
        sub=next((s for s in row['subscriptions'] if s['account']==alice and s['plan']==plan),None)
        if sub and any(s['state']=='completed' and s['id']==purchase['id'] for s in row['orders']):return sub
    sub=wait(paid,'legacy order settled')
    paid_id=next(x['id'] for x in admin('state')['catalog']['services'] if x['owner']=='portal-'+alice)
    port=route(admin,paid_id)['port']
    assert port!=20001
    proof['echoes'].append(echo(ctl,port,'tcp','A:8443'))
    proof['old_fixed_port']=port
    proof['old_accounted']=wait(lambda:usage(admin,rule),'first settled sample',60)
    proof['old_owned']=len(admin('state')['catalog']['services'])
    print('PASS original balance purchase paid once, active fixed subscription, entry',port,flush=True)
    return dict(identities={'alice':(alice,creds),'bob':(bob,creds2)},fingerprint=fingerprint,rule=rule,grant=grant,
                template=template,destination=destination,paid_id=paid_id,port=port,order=order,purchase=purchase,plan=plan,sub=sub)

def immutable_billing(admin,account,legacy):
    current=admin('commerce/state')
    sub,=[s for s in current['subscriptions'] if s['account']==account]
    assert sub['plan']==legacy['plan'] and not sub.get('selfservice')
    assert sub['expires']==legacy['sub']['expires']
    orders=[s for s in current['orders'] if s['account']==account]
    buyer=next(u for u in current['accounts'] if u['id']==account)
    assert len(orders)==1 and orders[0]['id']==legacy['purchase']['id']
    assert buyer['cents']==850
    assert route(admin,legacy['paid_id'])['port']==legacy['port']
    return {'paid_count':len(orders),'expires':sub['expires'],'cents':buyer['cents'],'price':orders[0]['charged']}

def web_legacy(args,origin,creds,block):
    from playwright.sync_api import sync_playwright,expect
    from test_ui import launch
    issues=[]
    capture=args.work/args.browser
    capture.mkdir(exist_ok=True)
    with sync_playwright() as pw:
        browser=launch(pw,args.browser)
        try:
            p=browser.new_page(ignore_https_errors=True,locale='zh-CN',reduced_motion='reduce',viewport={'width':390,'height':844})
            p.set_default_timeout(12000)
            p.route('**/*',lambda r:r.continue_() if r.request.url.startswith(origin+'/') else r.abort())
            p.on('pageerror',lambda e:issues.append(str(e)[:70]))
            p.on('requestfailed',lambda req:print('local request failed',req.url.split('?',1)[0].removeprefix(origin)[:80],(req.failure or '')[:60],flush=True))
            p.goto(origin+'/portal',wait_until='networkidle')
            if issues:raise AssertionError(issues)
            if not p.locator('#portal-login').count():
                print('first portal navigation pending, reloading the same local origin',flush=True)
                p.reload(wait_until='networkidle')
                if issues:raise AssertionError(issues)
            p.locator('#portal-login [name=email]').fill(creds['email'])
            p.locator('#portal-login [name=password]').fill(creds['password'])
            p.locator('#portal-login [type=submit]').click()
            p.locator('[data-do=tab][data-id=selfservice]').click()
            box=p.locator('#selfservice-portal')
            expect(box).to_contain_text('旧入口别名')
            expect(box).to_contain_text('旧落地别名')
            assert block not in box.inner_text() and '内部名' not in box.inner_text()
            p.locator('.self-rule').first.scroll_into_view_if_needed()
            p.screenshot(path=capture/'legacy-aliases.png')
            p.locator('[data-do=self-edit]').first.click()
            expect(p.locator('#sheet [name=target_host]:visible')).to_have_count(0)
            expect(p.locator('#sheet [name=target_port]:visible')).to_have_count(0)
            p.screenshot(path=capture/'legacy-editor.png')
            assert not issues,issues
        finally:
            browser.close()

def upgrade(args):
    proof={'pass':False,'browser':args.browser,'echoes':[],
           'previous':hashlib.sha256(args.previous.read_bytes()).hexdigest(),
           'current':hashlib.sha256(args.binary.read_bytes()).hexdigest()}
    with lab.isolated(args) as (ctl,block,admin,client,port,password):
        origin=f'https://127.0.0.1:{port}'
        legacy=legacy_setup(ctl,block,admin,client,proof)
        rule=legacy['rule']
        existing=route(admin,rule)
        paid_port=legacy['port']
        stop(ctl,OLD,'controller','/tmp/controller')
        proof['echoes'].append(echo(ctl,20001,'tcp','A:8443'))
        proof['echoes'].append(echo(ctl,paid_port,'udp','A:8443'))
        admin=start_controller(ctl,NEW,client,password)
        fresh_node(admin,False)
        (alice,user,creds),(bob,other,creds2)=users(admin,client,legacy['identities'])
        first=user(BASE)
        assert first['valid'] and first['grant']['templates'][0]['id']==legacy['template']
        assert first['grant']['destinations'][0]['id']==legacy['destination']
        assert first['rules'][0]['id']==rule and first['rules'][0]['port']==20001
        assert first['rules'][0]['destination_mode']=='fixed'
        assert block not in json.dumps(first) and 'legacy-template' not in json.dumps(first)
        assert existing['listener_ids']==route(admin,rule)['listener_ids']
        assert usage(admin,rule)>=proof['old_accounted']
        proof['billing_before']=immutable_billing(admin,alice,legacy)
        old_form=snapshot(user,'update',template=legacy['template'],destination=legacy['destination'],name='旧规则改名',
                          id=rule,port=20001)
        direct=snapshot(user,'update',id=rule,name='混合版本',template=legacy['template'],destination_mode='custom',
                        protocol='both',target_host=block+'3',target_port=443,port=20001,key=uid())
        user(BASE,direct,want=403)
        other(BASE+'?account='+alice,want=401)
        other('portal/service-live',dict(services=[rule]),want=404)
        widened=dict(legacy['grant'],destination_mode='both',manual=True,auto=True,protocols=['tcp','udp','both'],
                     target_ports='443,8443',address_mode='allow',addresses=[block+'3',block+'4'])
        admin('selfservice',snapshot(user,'grant',grant=widened),want=409)
        assert user(BASE)['rules'][0]['destination_mode']=='fixed'
        user(BASE,old_form)
        wait(lambda:completed(user),'legacy command accepted on new controller')
        proof['echoes'].append(echo(ctl,20001,'tcp','A:8443'))
        print('PASS new controller, legacy Node, existing fixed settings, direct target and premature authorization denied',flush=True)
        stop(ctl,OLD,'node','/tmp/front')
        start_front(ctl,NEW,legacy['fingerprint'])
        fresh_node(admin,True)
        assert existing['listener_ids']==route(admin,rule)['listener_ids']
        proof['echoes'].append(echo(ctl,paid_port,'tcp','A:8443'))
        proof['echoes'].append(echo(ctl,20001,'tcp','A:8443'))
        assert immutable_billing(admin,alice,legacy)==proof['billing_before']
        web_legacy(args,origin,creds,block)
        stale=old_form.copy()
        user(BASE,stale,want=409)
        admin('selfservice',snapshot(user,'grant',grant=widened))
        wait(lambda:completed(user),'grant rebinding',60)
        user(BASE,direct,want=409)
        assert user(BASE)['rules'][0]['destination_mode']=='fixed'
        print('PASS upgraded Node and mobile portal preserve aliases and billing ownership',flush=True)
        def apply(op,account=None,**data):
            account=account or user
            request=snapshot(account,op,key=uid(),**data)
            out=account(BASE,request)
            assert out['status'] in ('pending','succeeded')
            assert account(BASE,request)['id']==out['id']
            wait(lambda:completed(account),'confirmed '+op,60)
            return out['id']
        live='portal/service-live'
        def checks(user_,id_,other_,host_='A',target_=8443):
            other_(live,dict(services=[id_]),want=404)
            sample=wait(lambda:monitor(user_,id_),'live sampling',35)
            prior=usage(admin,id_)
            for proto in ('tcp','udp'):
                proof['echoes'].append(echo(ctl,20001,proto,host_+':'+str(target_)))
            def changed():
                now=monitor(user_,id_)
                if now and now['at']>sample['at'] and now['rx']+now['tx']>=sample['rx']+sample['tx']+32768:return now
            active=wait(changed,'fresh authorized live counters',35)
            proof.setdefault('live',[]).append({key:active[key] for key in ('state','rx','tx','at')})
            return wait(lambda:usage(admin,id_) if usage(admin,id_)>=prior+32768 else None,'settled payload',65)
        def endpoint(host,remote):
            return dict(id=rule,source='manual',name='迁移后的规则',template=legacy['template'],protocol='both',port=20001,
                       destination_mode='custom',target_host=host,target_port=remote)
        traffic=admin('management-traffic')
        old=traffic['nodes'][0]
        assert old['mode']=='legacy' and not old['stream']
        assert user(live,dict(services=[rule]))['services'][0]['state'] in ('waiting','unavailable')
        admin('management-traffic',dict(action='override',nodes=['front'],revision=traffic['config']['revision'],
                                        policy=dict(mode='adaptive')))
        def pulse():
            row=admin('management-traffic?node=front')
            if row['mode']=='pulse' and row['stream']:return row
        fresh=wait(pulse,'operator opted into new communications',40)
        proof['compatibility']={'initial':old['mode'],'opt_in':fresh['mode'],'stream':fresh['stream']}
        before=checks(user,rule,other)
        assert before>=proof['old_accounted']
        assert apply('update',**endpoint(block+'3',443))==rule
        assert usage(admin,rule)>=before and route(admin,rule)['port']==20001
        after=checks(user,rule,other,'A',443)
        assert after>before
        print('PASS A:8443 to A:443 preserves ID, port, cumulative usage and owner-only T04 samples',flush=True)
        traffic=admin('management-traffic')
        assert traffic['nodes'][0]['stream']
        admin('management-traffic',dict(action='override',nodes=['front'],revision=traffic['config']['revision'],
                                        policy=dict(mode='realtime',poll_only=True)))
        wait(lambda:not admin('management-traffic')['nodes'][0]['stream'],'polling-only')
        assert apply('update',**endpoint(block+'4',443))==rule
        polling=checks(user,rule,other,'B',443)
        assert polling>after
        proof['history']=[before,after,polling]
        print('PASS polling only B:443 and owner-only samples, all three cumulative readings',proof['history'],flush=True)
        assert immutable_billing(admin,alice,legacy)==proof['billing_before']
        assert rule==apply('update',id=rule,source='manual',name='恢复固定别名',template=legacy['template'],
                           protocol='both',port=20001,destination_mode='fixed',destination=legacy['destination'])
        fixed_again=user(BASE)
        assert block not in json.dumps(fixed_again['rules'])
        assert fixed_again['rules'][0]['destination_mode']=='fixed'
        assert 'target_host' not in fixed_again['rules'][0]
        proof['echoes'].append(echo(ctl,20001,'udp','A:8443'))
        assert apply('update',**endpoint(block+'4',443))==rule
        assert route(admin,rule)['listener_ids']==existing['listener_ids']
        assert apply('stop',id=rule)==rule
        admin('selfservice',snapshot(user,'stop',id=rule,key=uid()))
        paused=wait(lambda:completed(user),'two pause reasons')['rules'][0]
        assert paused['disabled'] and {'admin','user'}<=set(paused['reasons'])
        user(BASE,snapshot(user,'start',id=rule,key=uid()),want=403)
        admin('selfservice',snapshot(user,'start',id=rule,key=uid()))
        paused=wait(lambda:completed(user),'release admin restriction')['rules'][0]
        assert paused['disabled'] and 'admin' not in paused['reasons'] and 'user' in paused['reasons']
        assert apply('start',id=rule)==rule
        proof['echoes'].append(echo(ctl,20001,'tcp','B:443'))
        proof['independent_stops']=True
        print('PASS fixed and custom interchange, interleaved administrative and account stops',flush=True)
        # This collision exists only in our isolated controller container.
        docker('exec','-d',ctl,'node','-e',"""
          const fs=require('node:fs')
          const server=require('node:net').createServer(c=>c.destroy())
          server.listen(20008,'127.0.0.1',()=>fs.writeFileSync('/tmp/test-conflict','ready'))
          setTimeout(()=>server.close(),30000)
        """)
        wait(lambda:docker('exec',ctl,'sh','-c','test ! -f /tmp/test-conflict || echo ready'),'local collision')
        clash=snapshot(user,'create',name='冲突演示',source='manual',template=legacy['template'],protocol='both',port=20008,
                       destination_mode='custom',target_host=block+'4',target_port=443,key=uid())
        rejected=user(BASE,clash)
        assert rejected['status']=='pending'
        wait(lambda:user(BASE)['status']=='failed','Node refuses occupied port and acknowledges rollback',50)
        assert user(BASE,clash)['status']=='failed'
        assert all(s['id']!=rejected['id'] for s in admin('state')['catalog']['services'])
        assert immutable_billing(admin,alice,legacy)==proof['billing_before']
        proof['echoes'].append(echo(ctl,20001,'tcp','B:443'))
        proof['echoes'].append(echo(ctl,paid_port,'udp','A:8443'))
        proof['failed_rollback']=True
        print('PASS real Node port collision, rollback, no failed listener and payment unaffected',flush=True)
        stop(ctl,NEW,'controller','/tmp/controller')
        proof['echoes'].append(echo(ctl,20001,'tcp','B:443'))
        admin=start_controller(ctl,NEW,client,password)
        (alice,user,creds),(bob,other,creds2)=users(admin,client,legacy['identities'])
        wait(lambda:admin('management-traffic?node=front')['mode']=='pulse','Node reconnected after management outage',65)
        assert not admin('management-traffic?node=front')['stream']
        assert route(admin,rule)['listener_ids']==existing['listener_ids']
        proof['echoes'].append(echo(ctl,paid_port,'tcp','A:8443'))
        stop(ctl,NEW,'node','/tmp/front')
        wait(lambda:not admin('state')['nodes'][0]['online'],'explicit offline status',45)
        user(BASE,snapshot(user,'update',key=uid(),**endpoint(block+'3',443)),want=409)
        start_front(ctl,NEW,legacy['fingerprint'])
        fresh_node(admin,True)
        proof['echoes'].append(echo(ctl,20001,'tcp','B:443'))
        final=checks(user,rule,other,'B',443)
        assert final>polling
        proof['history'].append(final)
        print('PASS controller outage, durable Node forwarding, offline write denied, poll replay and recovery',flush=True)
        # Reclaim a real port. Old listener totals belong to Alice even
        # after Bob starts a new generation at exactly the same public tuple.
        bob_grant=dict(first=20001,last=20049,limit=2,manual=True,auto=True,protocols=['both'],
                       destination_mode='custom',templates=[dict(id='legacy-template',label='不同账户入口')],
                       target_ports='443,8443',address_mode='allow',addresses=[block+'3',block+'4'])
        admin('selfservice',snapshot(other,'grant',grant=bob_grant))
        second=other(BASE)
        assert second['grant']['templates'][0]['id']!=legacy['template']
        bob_template=second['grant']['templates'][0]['id']
        body=dict(source='manual',name='新账户',template=bob_template,protocol='both',port=20001,
                  destination_mode='custom',target_host=block+'3',target_port=8443)
        other(BASE,snapshot(other,'create',key=uid(),**body),want=409)
        assert apply('delete',id=rule)==rule
        user(live,dict(services=[rule]),want=404)
        prior_owner=usage(admin,rule)
        second_id=apply('create',account=other,**body)
        assert second_id!=rule and route(admin,second_id)['listener_ids']!=existing['listener_ids']
        assert usage(admin,second_id)==0
        latest=checks(other,second_id,user)
        assert usage(admin,rule)==prior_owner and latest>0
        proof['reused']={'port':20001,'previous':prior_owner,'next':latest}
        proof['billing_after']=immutable_billing(admin,alice,legacy)
        assert proof['billing_before']==proof['billing_after']
        assert apply('delete',id=second_id,account=other)==second_id
        assert len(admin('state')['catalog']['services'])==1
        proof['echoes'].append(echo(ctl,paid_port,'udp','A:8443'))
        print('PASS listener reuse retains previous owner usage, new owner starts at zero, paid port still serving',flush=True)
        proof['pass']=True
    (args.work/args.browser/'results.json').write_text(json.dumps(proof,indent=2)+'\n')

if __name__=='__main__':
    os.umask(0o077)
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--binary',required=True,type=Path)
    parser.add_argument('--previous',required=True,type=Path)
    parser.add_argument('--browser',choices=['chromium','webkit'],default='chromium')
    parser.add_argument('--work',type=Path,default=lab.ROOT/'bin/next-release/self/upgrade')
    args=parser.parse_args()
    args.binary=args.binary.resolve()
    args.previous=args.previous.resolve()
    args.work=args.work.resolve()
    args.work.mkdir(exist_ok=True,parents=True)
    upgrade(args)
