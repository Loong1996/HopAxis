#!/usr/bin/env python3
"""Verify A13 host attribution on three isolated Linux network namespaces."""
from collections import defaultdict
import hashlib
import json
import os
import secrets
import time
import test_selfservice_next as lab
import test_health_probes as health

# End-to-end mTLS continues to terminate on this disposable controller.
# Only the two named test peers have an attached route to this local front.
CONTROL=r"""
const net=require('node:net')
const peers=process.argv.slice(1)
net.createServer(c=>{
 c.on('error',()=>{})
 if(!peers.includes(c.remoteAddress)){c.destroy();return}
 const s=net.createConnection(9810,'127.0.0.1')
 s.on('error',()=>c.destroy())
 s.pipe(c).pipe(s)
}).listen(19810,'0.0.0.0')
"""
def run(args):
    evidence={'pass':False,'sha256':hashlib.sha256(args.binary.read_bytes()).hexdigest()}
    with lab.isolated(args) as (ctl,block,admin,client,_,_):
        lab.docker('exec','-d',ctl,'node','-e',CONTROL,block+'3',block+'4')
        nodes={'entry':ctl,'middle':args.echo_a,'exit':args.echo_b}
        hosts=[dict(id=key,address=block+str(i+2),bind='0.0.0.0',interfaces=['eth0'],
                    pool=f'{20001+i*100}-{20099+i*100}') for i,key in enumerate(nodes)]
        catalog={'nodes':hosts,'templates':[dict(id='t',paths=[dict(entry='entry',hops=['middle','exit'])],protocol='both',driver='gost',
                   allow=['127.0.0.1'],meter=True,transit_meter=True)],'destinations':[dict(id='fixed',name='isolated echo',target='127.0.0.1:443')]}
        plan=admin('plans',{'catalog':catalog,'revision':admin('state')['revision']})
        assert admin('plans/'+plan['id']+'/apply',{})['job']['status']=='succeeded'
        profile=admin('observe/carriers')['branches'][0]['path']
        for key,device in nodes.items():
            op=admin('nodes/'+key+'/enroll',{})
            command='umask 077; mkdir /tmp/check; cat >/tmp/check/network-tests.json'
            lab.docker('exec','-i',device,'sh','-c',command,stdin=json.dumps(dict(version=1,carriers=[profile])).encode())
            lab.docker('exec','-i',device,'sh','-c','umask 077;cat >/tmp/credential',stdin=op['token'].encode())
            lab.docker('exec','-d',device,'/fixture/hopaxis','node','--controller','https://127.0.0.1:9810' if key=='entry' else 'https://'+block+'2:19810',
                       '--fingerprint',op['fingerprint'],'--data','/tmp/check','--id',key,'--token-file','/tmp/credential')
        def ready():
            branch=admin('observe/carriers')['branches'][0]
            return branch['approved'] and branch['runtime']
        lab.wait(ready,'all approved isolated peers',45)
        # Use a bounded report period for the host-only stage. Adaptive
        # idle usage can otherwise intentionally defer host counters to 300 s.
        adaptive=os.environ.get('HOPAXIS_TEST_CARRIER_ADAPTIVE')=='1'
        if not adaptive:
            traffic=admin('management-traffic')['config']
            admin('management-traffic',dict(action='override',revision=traffic['revision'],nodes=list(nodes),
                                           policy={'mode':'realtime'}))
        evidence['mode']='adaptive' if adaptive else 'realtime'
        creds={'email':'meter@customer.test','password':secrets.token_urlsafe(24)}
        account=admin('commerce/accounts',creds)['id']
        user=client()
        user('portal/login',creds)
        path='portal/selfservice'
        row=user(path)
        grant=dict(first=20001,last=20099,limit=3,templates=[dict(id='t',label='正式路径')],destinations=[dict(id='fixed',label='固定目标')])
        admin('selfservice',dict(action='grant',grant=grant,account=account,version=row['version'],revision=row['revision']))
        row=user(path)
        req=dict(action='create',account=account,version=row['version'],revision=row['revision'],port=20001,name='正常业务',
                 template=row['grant']['templates'][0]['id'],destination=row['grant']['destinations'][0]['id'],key=secrets.token_hex(12))
        id=user(path,req)['id']
        lab.wait(lambda:user(path)['status']=='succeeded','real managed rule',60)
        def current():
            data=admin('state')
            counters={node:defaultdict(int) for node in nodes}
            for r in data['usage'] or []:
                counters[r['node_id']][r['role']]+=r['rx']+r['tx']
            return {k:{role:v[role] for role in ('host','entry','transit')} for k,v in counters.items()}
        print('PASS active three-node GOST customer service',flush=True)
        evidence['before_echo']=lab.echo(ctl,20001,'tcp','B:443')
        def accounted():
            totals=current()
            if totals['entry']['entry']>32768 and totals['middle']['transit'] and totals['exit']['transit']:return totals
        before=lab.wait(accounted,'live customer and transit rows',70)
        print('baseline',before,flush=True)
        def counters():
            return {key:sum(map(int,lab.docker('exec',device,'cat','/sys/class/net/eth0/statistics/rx_bytes','/sys/class/net/eth0/statistics/tx_bytes').split())) for key,device in nodes.items()}
        nic_before=counters()
        measured=user(path)['rules'][0]['usage']
        assert measured['rx']+measured['tx']>32768
        checks='observe/carriers'
        data=admin(checks)
        selected=data['branches'][0]
        choice=dict(branch=selected['id'],version=data['version'],revision=data['revision'],signature=selected['signature'],protocol='tcp')
        admin(checks,dict(choice,action='enable',confirm=True))
        for protocol in ('tcp','udp'):
            data=admin(checks)
            control=dict(choice,action='preview',version=data['version'],mode='speed',protocol=protocol,profile=dict(mbps=2,seconds=1))
            token=admin(checks,control)['ticket']
            run=admin(checks,dict(action='start',ticket=token,confirm=True))
            def ended():
                state=admin(checks)
                if state['history'] and state['history'][0]['id']==run['id']:return state['history'][0]
            result=lab.wait(ended,'carrier test '+protocol,45)
            assert result['status']=='succeeded',result
            print('measured',protocol,result['upload']['bytes'],result['download']['bytes'],flush=True)
            evidence[protocol]=[result['upload']['bytes'],result['download']['bytes']]
        nic_after=counters()
        deltas={k:v-nic_before[k] for k,v in nic_after.items()}
        print('isolated NIC totals',deltas,'controller state',current(),flush=True)
        evidence['kernel_bytes']=deltas
        assert all(v>=900000 for v in deltas.values()),deltas
        def sampled():
            after=current()
            if adaptive:time.sleep(3)
            if all(after[node]['host']-before[node]['host']>=900000 for node in nodes):return after
        started=time.monotonic()
        try:after=lab.wait(sampled,'carrier activity in host samples',370 if adaptive else 80)
        except AssertionError:
            print('check host totals',before,current(),flush=True)
            raise
        for key in nodes:
            for role in ('entry','transit'):
                assert after[key][role]==before[key][role],(before,after)
        if adaptive:
            # The idle keep-alive connection may have timed out during the
            # five-minute wait. Reopen TLS and retain the existing session.
            user.__self__.conn.close()
        customer=user(path)['rules'][0]
        assert customer['id']==id and customer['usage']==measured
        evidence['after_echo']=lab.echo(ctl,20001,'udp','B:443')
        evidence['pass']=True
        evidence['report_delay_seconds']=round(time.monotonic()-started,1)
        evidence['before']=before
        evidence['after']=after
        print('PASS isolated entry, middle, exit host deltas',
              [after[n]['host']-before[n]['host'] for n in nodes],'entry unchanged',before['entry']['entry'],flush=True)
    (args.work/('carrier-accounting-adaptive.json' if adaptive else 'carrier-accounting.json')).write_text(json.dumps(evidence,indent=2)+'\n')
if __name__=='__main__':
    run(health.parse_options())
