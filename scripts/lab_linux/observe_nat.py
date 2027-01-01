"""A disposable Debian guest. Its only network is loopback with a mapped IX."""
import os
from pathlib import Path
import secrets
import subprocess as sp
import sys
import tempfile

import lab

ROOT = Path(__file__).resolve().parents[2]
GUEST = r'''
set -eu
test ! -f /usr/local/bin/hopaxis
test -z "$(ip route show default)"
test -z "$(ip -6 route show default)"
cd /root
chmod 755 node
for n in 1 2 3;do ip address add 198.18.5.$n/32 dev lo;done
printf '198.18.5.3 ix.hopaxis.test\n2001:db8::3 ix.hopaxis.test\n' >>/etc/hosts
systemd-run -q --unit=qa-controller -p 'Environment=HOPAXIS_AUTO_CHECK=0 HOPAXIS_MIRROR_ONLY=1' /root/node controller --listen 127.0.0.1:39112 --data /root/qa --profile full
python3 -u - <<'PY'
import json,os,time,ssl,urllib.request as w,subprocess as sp,threading,socket,select
from pathlib import Path
os.umask(0o077)
base='https://127.0.0.1:39112'
client=w.build_opener(w.ProxyHandler({}),w.HTTPCookieProcessor(),w.HTTPSHandler(context=ssl._create_unverified_context()))
def wait(fn,label,timeout=45):
 end=time.monotonic()+timeout
 while time.monotonic()<end:
  if v:=fn(): return v
  time.sleep(.3)
 raise RuntimeError("timeout "+label)
def api(p='state',data=None):
 req=w.Request(base+'/api/v2/'+p,None if data is None else json.dumps(data).encode(),{'Content-Type':'application/json','Origin':base})
 try:
  with client.open(req,timeout=29) as res:
   raw=res.read()
   return json.loads(raw) if raw else None
 except w.HTTPError as exc:
  raise RuntimeError(p,exc.code,exc.read().decode()[:165]) from None
def start_task(fn,*args):
 threading.Thread(target=fn,args=args,daemon=True).start()
def bridge(a,remote):
 with a,socket.create_connection(remote,4,source_address=("198.18.5.1",0)) as b:
  for x in [a,b]:x.settimeout(6)
  while True:
   readable,_,_=select.select([a,b],[],[],10)
   if not readable:break
   for s in readable:
    data=s.recv(65536)
    if not data:return
    (a if s==b else b).sendall(data)
def forward(ext,local,kind):
 with socket.socket(socket.AF_INET,kind) as s:
  s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1)
  s.bind(("198.18.5.3",ext))
  remote=("198.18.5.2",local)
  if kind==socket.SOCK_STREAM:
   s.listen(32)
   while True:start_task(bridge,s.accept()[0],remote)
  else:
   peers={}
   while True:
    for r in select.select([s,*peers.values()],[],[],1)[0]:
     if r==s:
      b,addr=r.recvfrom(2048)
      if addr not in peers:
       t=socket.socket(socket.AF_INET,socket.SOCK_DGRAM)
       t.bind(("198.18.5.1",0)); peers[addr]=t
      peers[addr].sendto(b,remote)
     else:
      b,peer=r.recvfrom(2048)
      if peer==remote:s.sendto(b,next(k for k,v in peers.items() if v==r))
for protocol in [socket.SOCK_STREAM,socket.SOCK_DGRAM]:
 start_task(forward,32010,22010,protocol)
 start_task(forward,32011,22011,protocol)
wait(lambda:Path('/root/qa/.node-packages/.hopaxis-node-cache-v1').exists(),'init')
api('login',dict(password=Path('/root/qa/admin-password').read_text().strip()))
nodes=[dict(id='entry',address='198.18.5.1',bind='198.18.5.1',pool='23000-23005'),
 dict(id='relay',address='ix.hopaxis.test',bind='198.18.5.2',pool='22010-22011',ix_probe_port=22011,
      nat=[dict(port=22010,external=32010),dict(port=22011,external=32011)])]
pinned=bool(os.environ.get("QA_FIXED"))
if pinned:
 nodes[0]["egress_ip"]="198.18.5.1"
def apply(**kwargs):
 req=api('plans',dict(revision=api()['revision'],catalog=dict(nodes=nodes,**kwargs)))
 j=api('plans/'+req['id']+'/apply',{})['job']
 def applied():
  item=next(i for i in api()['jobs'] if i['id']==j['id'])
  if item['status']=='failed':raise AssertionError(item['status'])
  return item['status']=='succeeded'
 wait(applied,'plan')
apply()
for n in nodes:
 k=n['id']
 e=api('nodes/'+k+'/enroll',{})
 Path(k+'.token').write_text(e['token'])
 sp.run(['systemd-run','-q','--unit=qa-'+k,'/root/node','node','--id',k,'--controller',base,'--data','/root/'+k,'--fingerprint',e['fingerprint'],'--token-file','/root/'+k+'.token'],check=True)
wait(lambda:all(n['online'] and 'observe-path-v2' in n['drivers'] for n in api()['nodes']),'online')
apply(templates=[dict(id='t',driver='native',protocol='both',allow=['198.18.5.1'],paths=[dict(entry='entry',hops=['relay'])])],
 services=[dict(id='line',template_id='t',port=23000,target='198.18.5.1:25000')])
def proven():
 checks=api("ix-sources?node=entry")['items'][0]['checks']
 return len(checks)==2 and all(v.get('samples') and v.get('external')==32011 for v in checks)
if pinned:
 before=api()
 def frozen(v):
  return v['revision'],v['catalog']['nodes'],[(l['id'],l['allow']) for l in v['plan']['listeners']]
 for kind in ['mtr','udp-chain-rate']:
  proof=api("observe/path/verify",dict(service_id="line",entry="entry",kind=kind,revision=before["revision"],confirm=True))
  assert proof==dict(verified=True,probe_port=22011,external_port=32011),proof
  assert frozen(before)==frozen(api()),"manual egress or source list changed"
  print("PASS pinned source, immutable ACL",kind,proof,flush=True)
  if kind=='mtr':time.sleep(10.5)
else:
 wait(proven,'IX path',66)
 print('PASS dual transport proof on translated 32011 -> 22011',flush=True)
print('preview',api('observe/path',dict(service_id='line',entry='entry',kind='tcp-chain-rate',revision=api()['revision']))['path'],flush=True)
last=0
for kind in ['mtr','tcp-chain-rate','udp-chain-rate','diagnose']:
 req=dict(service_id='line',entry='entry',kind=kind,hop=0)
 rev=api()['revision']
 time.sleep(max(0,last+10.5-time.monotonic()))
 if kind=='mtr':
  req['grant']=api('observe/authorize',dict(**req,revision=rev))['grant']
 else:
  req['revision']=rev
  if kind.endswith('rate'):
   req['load']=dict(seconds=2,mbps=2.4)
   preview=api('observe/path',req)
   assert preview['path'][0]['external_port']==32011 and preview['path'][0]['probe_port']==22011 and preview['path'][0]['verified'],preview
 job=api('observe/tests',req)
 last=time.monotonic()
 done=wait(lambda:next((t for t in api('observe/tests?live='+job['id']) if t['id']==job['id'] and t['finished']),None),'job')
 statuses=[(r['node'],r['result']['status'],r['result'].get('error')) for r in done['steps']]
 print(kind,statuses,flush=True)
 if kind=='diagnose':
  packets=[s['result'].get('datagram',{}) for s in done['steps'] if s.get('udp') in ('send','receive')]
  assert len(packets)==2 and all(r.get('received')==8 for r in packets),packets
  failed=[v for v in statuses if v[1]!='done']
  assert len(failed)==1 and failed[0][0]=='relay' and '198.18.5.1:25000' in failed[0][2] and 'refused' in failed[0][2],failed
 else:
  assert all(t[1]=='done' for t in statuses),statuses
  if kind=='mtr':
   report=done['steps'][0]['result']['output']
   assert any('198.18.5.3' in line.split() and '0%' in line.split() for line in report.splitlines()[2:]),report
   print("PASS terminal hop",report.splitlines()[-1],flush=True)
  else:
   for j,d in [(0,'upload'),(-1,'download')]:
    rate=done['steps'][j]['result'][d]['mbps']
    print('measured',kind,d,rate,flush=True)
    assert rate>0
print('PASS MTR, TCP/UDP chain, and diagnostic over a mapped dual-stack DNS name without port 19001',flush=True)
PY
'''

def main():
    if sys.platform != 'darwin' or os.uname().machine != 'arm64':
        raise SystemExit("Requires the isolated Debian lab on Apple Silicon.")
    name = 'nat-'+secrets.token_hex(5)
    vm = lab.VMS / name
    with tempfile.TemporaryDirectory() as tmp:
        exe=Path(tmp)/'node'
        sp.run(['go','build','-p','2','-trimpath','-ldflags=-X main.version=v2.11.0','-o',exe,'./cmd/hopaxis'],cwd=ROOT,check=True,env=dict(os.environ,GOOS='linux',GOARCH='arm64',CGO_ENABLED='0'))
        try:
            sp.run([sys.executable,'-B',lab.__file__,'create',name,'--memory','1320'],check=True,stdout=sp.DEVNULL)
            with exe.open('rb') as data:
                lab.remote(vm,'cat >/root/node',stdin=data)
            env='QA_FIXED=1 ' if '--fixed-source' in sys.argv else ''
            lab.remote(vm,env+'/bin/bash -se',input=GUEST.encode(),timeout=215)
        finally:
            if (vm/'instance.json').exists():
                sp.run([sys.executable,'-B',lab.__file__,'destroy',name,'--force'],check=True)

if __name__=='__main__':
    main()
