#!/usr/bin/env python3
"""B05 and C17 local UI journey with authenticated Nodes and no default route."""
import hashlib
import json
import secrets
import time
from test_ui import menu_item
from playwright.sync_api import expect
import test_health_probes as health
import test_selfservice_next as lab
from test_selfservice_egress import enroll

def provision(ctl,admin,client,protocol='tcp'):
    nodes=[{'id':node,'name':'private-'+node,'address':'127.0.0.1','bind':'127.0.0.1',
            'pool':f'{20001+i*100}-{20099+i*100}'} for i,node in enumerate(('entry','middle','exit-one','exit-two'))]
    template={'id':'hidden-route','name':'Private route','driver':'gost','protocol':protocol,'meter':True,
              'allow':['127.0.0.1'],'paths':[{'entry':'entry','hops':['middle']}],
              'policy':{'strategy':'failover','exits':['exit-one','exit-two']}}
    payload={'catalog':{'nodes':nodes,'templates':[template]},'revision':admin('state')['revision']}
    patch=admin('plans',payload)
    assert admin('plans/'+patch['id']+'/apply',{})['job']['status']=='succeeded'
    for n in nodes:
        enroll(ctl,admin,n['id'],False)
    lab.wait(lambda:all(n['online'] and 'health-probes-v1' in n['drivers'] for n in admin('state')['nodes']),'ready Nodes')
    admin('commerce/action',{'action':'settings','settings':{'tickets':True}})
    users=[]
    for user in ('alice','bob'):
        creds={'email':user+'@diagnosis.test','password':secrets.token_urlsafe(24)}
        uid=admin('commerce/accounts',creds)['id']
        call=client()
        call('portal/login',creds)
        users.append((uid,call,creds))
    return users

def check(args):
    evidence={'pass':False,'sha256':hashlib.sha256(args.binary.read_bytes()).hexdigest()}
    engine=args.browser
    args.capture='diagnosis-'
    with lab.isolated(args) as (ctl,block,admin,client,port,password):
        (uid,user,creds),(other,bob,_)=provision(ctl,admin,client)
        def state():
            return user('portal/selfservice')
        def ack():
            row=state()
            assert row['status'] not in ('failed','rolling_back')
            return row if row['status']=='succeeded' else None
        first=state()
        grant={'action':'grant','account':uid,'version':first['version'],'revision':first['revision'],
               'grant':{'first':20001,'last':20099,'limit':2,'manual':True,'auto':True,'protocols':['tcp'],
                        'destination_mode':'custom','address_mode':'allow','addresses':[block+'3',block+'4'],
                        'domains':['a.customer.test'],'target_ports':'443,8446','allow_test':True,
                        'templates':[{'id':'hidden-route','label':'自管线路'}]}}
        admin('selfservice',grant)
        def change(remote,id=None):
            data=state()
            item=dict(action='update' if id else 'create',name='我的检测线路',account=uid,revision=data['revision'],
                      version=data['version'],key=secrets.token_hex(12),source='manual',protocol='tcp',
                      template=data['grant']['templates'][0]['id'],port=20001,destination_mode='custom',
                      target_host='a.customer.test',target_port=remote)
            if id:item['id']=id
            result=user('portal/selfservice',item)
            lab.wait(ack,'confirmed route',70)
            return result['id']
        rule=change(443)
        evidence['before']=lab.echo(ctl,20001,'tcp','A:443')
        resource='portal/network-tests'
        query=resource+'?account='+uid+'&service='+rule
        bob(resource+'?account='+other+'&service='+rule,want=403)
        bob(query,want=401)
        user(resource,dict(account=uid,revision=state()['revision'],service=rule,key=secrets.token_hex(12),
                           action='diagnose',target='not-a-permitted-field'),want=400)
        def history():
            data=user(query)
            body=json.dumps(data)
            for secret in ('127.0.0.1','a.customer.test','hidden-route','exit-one','exit-two','private-','middle',
                           'listener_id','node_id','operation',block):
                assert secret not in body,secret
            return data['history']
        def done():
            rows=history()
            if rows and rows[0]['status'] in ('ok','failed','timeout'):return rows[0]
        origin=f'https://127.0.0.1:{port}'
        capture=args.work/('diagnosis-'+engine)
        capture.mkdir(exist_ok=True)
        with health.browsers(args,origin,password) as (admin_page,page,picture):
            p=page()
            p.goto(origin+'/portal',wait_until='networkidle')
            if not p.locator('#portal-login').count():
                p.reload(wait_until='networkidle')
            p.locator('#portal-login [name=email]').fill(creds['email'])
            p.locator('#portal-login [name=password]').fill(creds['password'])
            p.locator('#portal-login [type=submit]').click()
            p.locator('[data-do=tab][data-id=selfservice]').click()
            health.click(p,'network-rule')
            health.click(p,'net-diagnose')
            good=lab.wait(done,'diagnosis success',95)
            evidence['good']=good
            assert good['status']=='ok' and len(good['steps'])>=5,good
            assert sum(x['role']=='final' for x in good['steps'])==2
            expect(p.locator('#network-rule [data-do=net-diagnose]')).to_be_visible()
            picture(p,'diagnosis-success')
            health.click(p,'close')
            evidence['after']=lab.echo(ctl,20001,'tcp','A:443')
            print('PASS two authenticated customer sessions, actual private middle hop and two authorized exits, DNS target',flush=True)
            rule=change(8446,rule)
            assert not history(),'stale route history'
            user('portal/tickets',dict(action='resources',service=rule,diagnosis=good['id'],account=uid),want=403)
            menu_item(p, "network-tests", "#portal-nav").click()
            health.click(p,'network-rule')
            until=good['at']+11
            if until>time.time():time.sleep(max(0,until-time.time()))
            health.click(p,'net-diagnose')
            failed=lab.wait(done,'failed segments',95)
            evidence['failed']=failed
            assert failed['status']=='failed' and failed['failed']==2,failed
            assert all(x['state']=='failed' and x['code']=='refused' for x in failed['steps'] if x['role']=='final')
            expect(p.locator('#network-rule .net-check').first).to_contain_text('目标拒绝连接')
            p.set_viewport_size({'width':390,'height':844})
            picture(p,'diagnosis-failed')
            health.click(p,'net-ticket')
            expect(p.locator('#sheet [name=diagnosis]')).to_be_checked()
            assert p.locator('#sheet [name=diagnosis]').input_value()==failed['id']
            assert 'a.customer.test' not in p.locator('#sheet').inner_text()
            p.locator('#sheet [name=text]').fill('请核对已获准线路的目标连接失败。')
            picture(p,'diagnosis-ticket')
            health.submit(p)
            health.click(p,'biz-ticket')
            expect(p.locator('.ticket-ref')).to_contain_text('规则自测')
            evidence['ticket']=True
            picture(p,'diagnosis-ticket-ref')
            health.click(p,'close')
            print('PASS current route failed destination segmented results, direct ticket reference and stale generation rejection',flush=True)
            p.evaluate("localStorage.setItem('hopaxis-language','en')")
            p.reload(wait_until='networkidle')
            menu_item(p, "network-tests", "#portal-nav").click()
            health.click(p,'network-rule')
            expect(p.locator('#network-rule .net-check').first).to_contain_text('Connection refused')
            expect(p.locator('#network-rule')).to_contain_text('我的检测线路')
            picture(p,'diagnosis-failed-en')
            health.click(p,'close')
            pending=state()
            admin('selfservice',dict(action='disable',account=uid,revision=pending['revision'],version=pending['version']))
            user(query,want=403)
            evidence['revoked']=True
            evidence['pass']=True
        (capture/'results.json').write_text(json.dumps(evidence,indent=2)+'\n')

if __name__=='__main__':
    options=health.parse_options()
    options.internal_names=True
    check(options)
