#!/usr/bin/env python3
"""Local B07 test. Standard iperf3 runs only in authenticated, isolated fixtures."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import secrets
import shlex
import subprocess as sp
import time

from playwright.sync_api import expect
import test_health_probes as health
import test_network_station as station
import test_selfservice_next as lab
from test_network_tools import tool_image

# Only inspect the Node process we created in this test-owned container.
RESTART=r"""
const fs=require('node:fs')
const found=[]
for(const pid of fs.readdirSync('/proc').filter(v=>/^\d+$/.test(v))){
 try{
  const a=fs.readFileSync('/proc/'+pid+'/cmdline','utf8').split('\0')
  if(a[0]==='/fixture/hopaxis'&&a[1]==='node'&&a[a.indexOf('--data')+1]==='/tmp/front'&&a[a.indexOf('--id')+1]==='front')found.push(+pid)
 }catch{}
}
if(found.length!==1)process.exit(2)
process.kill(found[0],'SIGKILL')
"""
STATUS=r"""
const socket=require('node:net').createConnection({host:process.argv[1],port:+process.argv[2]})
socket.once('error',e=>{console.log(e.code);process.exit(0)})
socket.once('connect',()=>{socket.destroy();console.log('listening');process.exit(0)})
setTimeout(()=>process.exit(2),1800)
"""
def request_id():
    return secrets.token_hex(12)

def test(args,proof):
    with lab.isolated(args) as (ctl,block,admin,client,port,password):
        public,approved=block+'2',block+'4'
        main,conflict=29080,29081
        permits=[dict(address=public,port=p,client=approved,seconds=ttl,mbps=6,mib=4)
                 for p,ttl in ((main,35),(main+2,12),(20008,20),(conflict,25))]
        policy={'version':1,'iperf3':permits}
        health.set_policy(ctl,policy)
        (alice,own,creds),(bob,other,_)=lab.prepare(ctl,admin,client)
        m=lab.wait(lambda:health.state(admin)['manifest'].get('iperf3'),'trusted iperf3',45)
        assert m
        station.grant(admin,alice,own,block,True)
        station.grant(admin,bob,other,block,True)
        initial=own('portal/selfservice')
        service=own('portal/selfservice',dict(account=alice,action='create',version=initial['version'],revision=initial['revision'],
             key=request_id(),source='manual',name='正常业务对照',template=initial['grant']['templates'][0]['id'],
             protocol='tcp',destination_mode='custom',target_host=block+'3',target_port=443,auto=True))['id']
        lab.wait(lambda:own('portal/selfservice')['status']=='succeeded','control service')
        proof['control']=lab.echo(ctl,next(r['port'] for r in own('portal/selfservice')['rules'] if r['id']==service),'tcp','A:443')
        def totals():
            rows=admin('state')['usage'] or []
            assert all(r['role']=='host' or r['service_id']==service for r in rows)
            return {role:sum(x['rx']+x['tx'] for x in rows if x['role']==role) for role in ('host','entry','transit')}
        lab.wait(lambda:totals()['entry']>=32768,'paid sample',65)
        before=totals()
        access='health-probes/access'
        rights=admin(access+'?node=front')
        admin(access,dict(action='switch',version=rights['version'],enabled=True))
        resource='portal/network-tests'
        def view():
            return own(resource+'?account='+alice)
        def status(id=None):
            rows=view()['tests']
            if rows and (not id or id==rows[0]['id']):return rows[0]
        def closed(num=main):
            return lab.docker('exec',args.echo_a,'node','-e',STATUS,public,str(num))=='ECONNREFUSED'
        origin=f'https://127.0.0.1:{port}'
        with health.browsers(args,origin,password) as (panel,page,picture):
            health.click(panel,'station-grants')
            form=panel.locator('#sheet')
            form.locator('[name=station_alias]').fill('测速主机')
            form.locator('[name=station_account][value="'+alice+'"]').check()
            for field in form.locator('select[name^=station_client_]').all():field.select_option(alice)
            form.locator('[name=station_confirm]').check()
            picture(panel,'client-permissions')
            health.submit(panel)
            assert not other(resource+'?account='+bob)['stations']
            allowed=view()['stations'][0]
            handle=allowed['id']
            clients={p['permit']['port']:p['id'] for p in allowed['clients']}
            assert len(clients)==len(permits)
            def command(num=main):
                return dict(action='iperf3',account=alice,station=handle,client=clients[num],key=request_id())
            other(resource,dict(command(),account=bob),want=403)
            own(resource,command(20008),want=409)
            own(resource,dict(command(),target=public),want=400)
            p=page()
            station.login(p,origin,creds)
            expect(p.locator('[name=station_iperf]')).to_be_visible()
            p.locator('[name=station_iperf]').select_option(clients[main])
            health.click(p,'station-iperf')
            code=p.locator('#net-client-command')
            expect(code).to_be_visible(timeout=18000)
            code.scroll_into_view_if_needed()
            picture(p,'listening')
            argv=shlex.split(code.inner_text())
            assert argv==['iperf3','-4','-c',public,'-p',str(main),'-P','1','-t','2','-l','16K','-b','6M'],argv
            first=status()
            own(resource,command(),want=409)
            def external(container):
                result=sp.run(['docker','exec',container,'/usr/bin/iperf3',*argv[1:],'-J'],capture_output=True,timeout=15)
                try:return json.loads(result.stdout)
                except ValueError:return {'error':'client closed'}
            denied=external(args.echo_a)
            assert denied.get('error'),'unlisted source connected'
            assert status()['result']['state']=='running'
            result=external(args.echo_b)
            def done(id):
                row=status(id)
                if row and row['result']['state'] not in ('queued','issued','running'):return row
            completed=lab.wait(lambda:done(first['id']),'external client completion',50)
            if completed['result']['state']!='ok':
                raise AssertionError((completed['result'],str(result.get('error',''))[:75]))
            client=result['end']['sum_received']
            assert client['bytes']==completed['result']['bytes'] and 1<<20<client['bytes']<=4<<20
            proof['speed']=completed['result']
            proof['source_rejected']=True
            print('PASS actual TCP iperf3 one client, unapproved source rejected, received bytes',client['bytes'],flush=True)
            expect(p.locator('[data-do=station-iperf]')).to_be_visible(timeout=15000)
            p.set_viewport_size({'width':390,'height':844})
            p.locator('[data-station-result]').first.scroll_into_view_if_needed()
            picture(p,'result-mobile')
            assert closed()
            def start(num=main,wait=True):
                prev=status()
                time.sleep(max(0,prev['at']+10.4-time.time()))
                cmd=command(num)
                rec=own(resource,cmd)
                assert own(resource,cmd)['id']==rec['id']
                if wait:lab.wait(lambda:(status(rec['id']) or {}).get('result',{}).get('code')=='listening','listener ready',10)
                return rec['id']
            live=start()
            health.click(p,'station-sync')
            health.click(p,'station-stop')
            lab.wait(closed,'stopped')
            assert done(live)['result']['code']=='cancelled'
            proof['manual_stop']=True
            lab.docker('exec','-d',ctl,'node','-e',"const s=require('node:net').createServer(c=>c.destroy());s.listen(+process.argv[2],process.argv[1]);setTimeout(()=>s.close(),19000)",public,str(conflict))
            collision=start(conflict,False)
            failed=lab.wait(lambda:done(collision),'occupied port')
            assert failed['result']['code']=='conflict',failed
            proof['conflict']=True
            print('PASS operation replay, stop, business pool conflict and occupied local port',flush=True)
            short=start(main+2)
            lab.wait(lambda:closed(main+2),'session expiry',22)
            assert lab.wait(lambda:done(short),'expiry report')['result']['state']!='ok'
            proof['expiry']=True
            restart=start()
            lab.docker('exec',ctl,'node','-e',RESTART)
            lab.wait(closed,'process exit released port')
            lab.docker('exec','-d',ctl,'/fixture/hopaxis','node','--controller','https://127.0.0.1:9810',
                       '--fingerprint',admin('state')['fingerprint'],'--data','/tmp/front','--id','front')
            row=lab.wait(lambda:done(restart),'post-restart receipt',50)
            assert row['result']['state']!='ok' and closed(),row
            proof['restart']=True
            after=totals()
            proof['usage']={'before':before,'after':after}
            assert after['host']-before['host']>=proof['speed']['bytes'],proof['usage']
            assert before['entry']==after['entry'] and before['transit']==after['transit']==0,proof['usage']
            print('PASS expiry and Node crash/restart no exposed server, no customer traffic charges',flush=True)
            proof['pass']=True
    (args.work/(args.capture+args.browser)/'results.json').write_text(json.dumps(proof,indent=2)+'\n')

if __name__=='__main__':
    os.umask(0o077)
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--debian',required=True,type=Path)
    parser.add_argument('--binary',required=True,type=Path)
    parser.add_argument('--browser',choices=['chromium','webkit'],default='chromium')
    parser.add_argument('--work',type=Path,default=lab.ROOT/'bin/next-release/self')
    options=parser.parse_args()
    options.binary=options.binary.resolve()
    options.work=options.work.resolve()
    options.work.mkdir(exist_ok=True,parents=True)
    options.capture='iperf-'
    with tool_image(options) as version:
        test(options,{'pass':False,'sha256':hashlib.sha256(options.binary.read_bytes()).hexdigest(),'tool':version})
