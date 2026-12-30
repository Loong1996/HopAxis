#!/usr/bin/env python3
"""Exercise explicitly permitted independent tests inside Docker --internal.

--debian, when provided, must contain a local and signed ARM64 Bookworm
index and matching packages. This test never downloads software or probes
anything outside its single-use internal bridge.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import secrets
import time
from test_ui import menu_item
from playwright.sync_api import expect

import test_health_probes as health
import test_selfservice_next as lab
from test_network_tools import tool_image

def config(args,block):
    methods=['tcping','ping','traceroute','mtr']
    policy={'version':1,'stations':[{'address':block+'3','port':443,'methods':methods},
                                    {'address':args.block6+'3','port':443,'methods':methods}]}
    return policy

def grant(admin,account,owner,block,allowed):
    row=owner('portal/selfservice')
    g={'first':20000,'last':20099,'limit':2,'auto':True,'protocols':['tcp'],
       'destination_mode':'custom','address_mode':'allow','addresses':[block+'3'],'target_ports':'443',
       'templates':[{'id':'private-template','label':'客户入口'}],'allow_looking_glass':allowed}
    admin('selfservice',dict(account=account,version=row['version'],revision=row['revision'],action='grant',grant=g))

def login(page,origin,creds):
    page.goto(origin+'/portal',wait_until='networkidle')
    page.locator('#portal-login [name=email]').fill(creds['email'])
    page.locator('#portal-login [name=password]').fill(creds['password'])
    page.locator('#portal-login [type=submit]').click()
    menu_item(page, "network-tests", "#portal-nav").click()

def execute(args,evidence):
    with lab.isolated(args) as (ctl,block,admin,client,port,password):
        policy=config(args,block)
        health.set_policy(ctl,policy)
        (alice,own,creds),(bob,other,_)=lab.prepare(ctl,admin,client)
        def permitted():
            row=health.state(admin)
            state=row['manifest']['state']
            if state=='invalid':raise AssertionError('local permission declined')
            return row['manifest'] if state=='ready' else None
        station=lab.wait(permitted,'local file approval')
        assert station.get('traceroute',False)==bool(args.debian) and station.get('mtr',False)==bool(args.debian)
        service='portal/network-tests'
        def view():
            state=own(service+'?account='+alice)
            text=json.dumps(state)
            for word in ('"node_id"','"front"','"127.0.0.1"','"private-template"','"authority"',bob):
                assert word not in text,word
            return state
        grant(admin,alice,own,block,False)
        assert not view()['stations']
        origin=f'https://127.0.0.1:{port}'
        with health.browsers(args,origin,password) as (panel,page,picture):
            health.click(panel,'station-grants')
            panel.locator('#sheet [data-station-global]').click()
            health.submit(panel)
            health.click(panel,'station-grants')
            form=panel.locator('#sheet')
            form.locator('[name=station_alias]').fill('独立诊断点')
            form.locator('[name=station_account][value="'+alice+'"]').check()
            for field in form.locator('[name=station_target]').all():field.check()
            form.locator('[name=station_confirm]').check()
            picture(panel,'operator-approval')
            health.submit(panel)
            assert not view()['stations'],'no separate customer entitlement'
            grant(admin,alice,own,block,True)
            stations=view()['stations']
            assert len(stations)==1 and stations[0]['alias']=='独立诊断点'
            handle=stations[0]['id']
            assert not other(service+'?account='+bob)['stations']
            payload=dict(account=alice,action='station',station=handle,target=block+'3',port=443,method='tcping',key=secrets.token_hex(12))
            other(service,dict(payload,account=bob),want=403)
            own(service,dict(payload,target=block+'4'),want=403)
            own(service,dict(payload,target='127.0.0.1'),want=422)
            own(service,dict(payload,target=block+'0/28'),want=422)
            own(service,dict(payload,port=444),want=403)
            own(service,dict(payload,argv=['invalid']),want=400)
            p=page()
            login(p,origin,creds)
            expect(p.locator('#net-stations [name=station_host]')).to_be_visible()
            def ready():
                rows=view()['tests']
                if rows and rows[0]['result']['state'] not in ('queued','running','issued'):return rows[0]
            next_at=0
            for index,method in [(0,'tcping'),(1,'ping'),(1,'tcping'),(0,'ping'),(0,'traceroute'),(0,'mtr')]:
                health.click(p,'station-pick',index)
                p.locator('[name=station_method]').select_option(method)
                if not args.debian and method in ('mtr','traceroute'):
                    expect(p.locator('#net-stations')).to_contain_text('本机缺少检测工具')
                    continue
                if index==1:p.set_viewport_size({'width':390,'height':844})
                time.sleep(max(0,next_at-time.time()))
                previous=view()['tests']
                health.click(p,'station-test')
                def complete():
                    r=ready()
                    if r and (not previous or r['id']!=previous[0]['id']):return r
                record=lab.wait(complete,method+' result',76)
                next_at=record['at']+10.5
                result=record['result']
                assert record['method']==method and record['target']==policy['stations'][index]['address']
                if method=='mtr' and result['state']=='unavailable':
                    assert result['code']=='permission',result
                else:
                    assert result['state']=='ok' and result['hops'][-1]['received']>0,result
                assert all('address' not in hop for hop in result.get('hops',[]))
                if method=='tcping' and index==0:
                    own(service,dict(payload,key=secrets.token_hex(12)),want=429)
                item=p.locator('[data-station-result="'+record['id']+'"]').first
                expect(item).to_be_visible()
                expect(p.locator('[data-do=station-test]')).to_be_visible(timeout=12000)
                item.scroll_into_view_if_needed()
                picture(p,method+('-ipv6' if index else '-ipv4'))
                evidence['checks'].append(dict(method=method,ipv6=bool(index),state=result['state'],code=result['code'],hops=result.get('hops')))
                print('PASS',args.browser,method,'IPv6' if index else 'IPv4',result['code'],flush=True)
            health.set_policy(ctl,{'version':1})
            lab.wait(lambda:not view()['stations'],'local revocation',65)
            own(service,payload,want=403)
            health.click(p,'station-sync')
            expect(p.locator('[name=station_host]')).to_have_count(0)
            picture(p,'revoked')
            evidence['revoked']=True
            evidence['pass']=True
        (args.work/(args.capture+args.browser)/'results.json').write_text(json.dumps(evidence,indent=2)+'\n')

def main():
    os.umask(0o077)
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--binary',required=True,type=Path)
    parser.add_argument('--browser',choices=['chromium','webkit'],default='chromium')
    parser.add_argument('--work',type=Path,default=lab.ROOT/'bin/next-release/self')
    parser.add_argument('--debian',type=Path)
    args=parser.parse_args()
    args.work=args.work.resolve()
    args.work.mkdir(exist_ok=True,parents=True)
    args.binary=args.binary.resolve()
    args.capture='station-'
    args.ipv6=True
    evidence={'checks':[],'pass':False,'sha256':hashlib.sha256(args.binary.read_bytes()).hexdigest()}
    with tool_image(args) as version:
        evidence['dependencies']=version
        execute(args,evidence)

if __name__=='__main__':
    main()
