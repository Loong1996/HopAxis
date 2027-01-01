#!/usr/bin/env python3
"""Admin A13 UI through an actual authenticated GOST chain in the isolated lab."""
import hashlib
import json
import os
from pathlib import Path
from playwright.sync_api import expect
import test_health_probes as health
import test_selfservice_next as lab
from test_customer_diagnosis import provision

def evaluate(args):
    proof={'pass':False,'sha256':hashlib.sha256(args.binary.read_bytes()).hexdigest(),'engine':args.browser}
    args.capture='carrier-'
    with lab.isolated(args) as (ctl,block,admin,client,port,password):
        provision(ctl,admin,client,protocol='both')
        path='observe/carriers'
        def state():return admin(path)
        origin=f'https://127.0.0.1:{port}'
        with health.browsers(args,origin,password) as (p,page,picture):
            p.goto(origin+'/admin#carrier-tests',wait_until='networkidle')
            cards=p.locator('#carrier-tests [data-carrier]')
            expect(cards).to_have_count(2)
            assert not admin('state')['plan']['listeners']
            branches=state()['branches']
            assert all(not b['enabled'] and not b['approved'] for b in branches)
            health.click(p,'carrier-permit')
            raw=json.loads(p.locator('#carrier-manifest').input_value())
            assert raw['carriers'][0]==branches[0]['path']
            picture(p,'permit')
            health.click(p,'close')
            for node in ('entry','middle','exit-one','exit-two'):
                rows=[b['path'] for b in branches if node in [n['id'] for n in b['path']['nodes']]]
                assert rows
                command=f'umask 077; cat > /tmp/{node}/.test-permit; mv /tmp/{node}/.test-permit /tmp/{node}/network-tests.json'
                lab.docker('exec','-i',ctl,'sh','-c',command,stdin=json.dumps({'version':1,'carriers':rows}).encode())
            lab.wait(lambda:all(b['approved'] and b['runtime'] for b in state()['branches']),'all local approvals',50)
            health.click(p,'carrier-refresh')
            for i in range(2):
                health.click(p,'carrier-edit',i)
                p.locator('[name=carrier_confirm]').check()
                health.submit(p)
            assert all(b['enabled'] for b in state()['branches'])
            picture(p,'enabled')
            summary=[]
            for i,op,protocol in [(0,'probe','tcp'),(0,'speed','tcp'),(1,'speed','udp')]:
                before=state()['history']
                health.click(p,'carrier-'+op,i)
                p.locator('[name=carrier_protocol]').select_option(protocol)
                if op=='speed':
                    p.locator('[name=carrier_rate]').fill('2')
                    p.locator('[name=carrier_seconds]').fill('1')
                p.locator('#sheet [type=submit]').click()
                expect(p.locator('#sheet [name=carrier_confirm]')).to_be_visible()
                p.locator('[name=carrier_confirm]').check()
                if op=='speed' and i==0:picture(p,'preview')
                health.submit(p)
                def completed():
                    current=state()
                    if len(current['history'])>len(before):return current['history'][0]
                result=lab.wait(completed,'actual transfer '+protocol,55)
                assert result['status']=='succeeded',result
                assert len(result['steps'])==3 and result['steps'][1]['node']=='middle'
                assert result['steps'][2]['node']==branches[i]['path']['nodes'][2]['id']
                if op=='speed':
                    assert result['upload']['bytes']==result['download']['bytes']==result['bytes_per_direction']
                summary.append(result)
                health.click(p,'carrier-refresh')
                expect(cards.nth(i)).to_contain_text('最近实测可达')
            proof['results']=summary
            assert not any(u['role']!='host' for u in (admin('state')['usage'] or []))
            picture(p,'results')
            p.set_viewport_size({'width':390,'height':844})
            p.evaluate("localStorage.setItem('hopaxis-language','en')")
            p.reload(wait_until='networkidle')
            expect(cards.nth(1)).to_contain_text('Last test succeeded')
            cards.nth(1).locator('progress').first.scroll_into_view_if_needed()
            picture(p,'mobile-udp')
            health.click(p,'carrier-disable',1)
            health.submit(p)
            assert not state()['branches'][1]['enabled']
            assert not admin('state')['plan']['listeners']
            proof['pass']=True
            print('PASS',args.browser,'two approved GOST branches, HMAC check, TCP/UDP, metrics, disable, no service listeners',flush=True)
    (args.work/(args.capture+args.browser)/'results.json').write_text(json.dumps(proof,indent=2)+'\n')

if __name__=='__main__':
    evaluate(health.parse_options())
