"""Exercise a controller and three separate Node processes on loopback, using real TCP and UDP."""
import contextlib
import http.cookiejar
import json
import os
from pathlib import Path
import re
import socket
import socketserver
import ssl
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request

from fixture_setup import finish_installation

binary = str(Path(sys.argv[1]).resolve())
addr = '127.0.0.1'
class Echo(socketserver.BaseRequestHandler):
    def handle(self):
        if isinstance(self.request,tuple):
            b,s=self.request
            s.sendto(b,self.client_address)
        else:
            self.request.sendall(self.request.recv(4096))

def test_port(port):
    for typ in (socket.SOCK_STREAM,socket.SOCK_DGRAM):
        with socket.socket(socket.AF_INET,typ) as s:
            s.settimeout(3)
            s.connect((addr,port))
            data=os.urandom(1024)
            s.sendall(data)
            assert s.recv(2048)==data

def ports(n):
    with contextlib.ExitStack() as stack:
        used=[]
        while len(used)<n:
            s=stack.enter_context(socket.socket())
            s.bind((addr,0))
            u=stack.enter_context(socket.socket(type=socket.SOCK_DGRAM))
            try:u.bind(s.getsockname())
            except OSError:continue
            used.append(s.getsockname()[1])
        return used

def wait(fn,timeout=30):
    end=time.monotonic()+timeout
    while True:
        v=fn()
        if v:return v
        if time.monotonic()>end: raise AssertionError(f'timed out: {fn}')
        time.sleep(.2)

def smoke(tmp):
    processes={}
    def start(name,*args):
        with open(tmp/(name+'.log'),'ab') as log:
            processes[name]=subprocess.Popen([binary,*args],stdout=log,stderr=log)
    def stop(name):
        child=processes.pop(name)
        child.terminate()
        try: child.wait(timeout=15)
        except subprocess.TimeoutExpired:
            child.kill()
            child.wait()
            raise
        assert child.returncode==0,name
    port,a,b,ix,target,blocked=ports(6)
    origin=f'https://{addr}:{port}'
    folder=tmp/'controller'
    password=folder/'admin-password'
    def run_controller(directory):
        start('controller','controller','--data',directory,'--listen',f'{addr}:{port}')
        def certificate():
            assert processes['controller'].poll() is None
            try:return ssl.get_server_certificate((addr,port))
            except OSError:return None
        # The test launches the server locally. Subsequent calls trust only this certificate.
        tls=ssl.create_default_context(cadata=wait(certificate))
        tls.verify_flags |= ssl.VERIFY_X509_PARTIAL_CHAIN
        return urllib.request.build_opener(urllib.request.ProxyHandler({}),urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()),urllib.request.HTTPSHandler(context=tls))
    def request(path,data=None):
        raw=None if data is None else json.dumps(data).encode()
        q=urllib.request.Request(origin+'/api/v2/'+path,raw,{'Content-Type':'application/json'})
        try:
            with client.open(q,timeout=10) as resp:
                return resp.read() if path=='backup' else json.load(resp)
        except urllib.error.HTTPError as e:
            raise RuntimeError(path,e.code,e.read()) from None
    def apply(catalog,expected='succeeded'):
        rev=request('state')['revision']
        plan=request('plans',{'revision':rev,'catalog':catalog})
        path='plans/'+plan['id']+'/apply'
        first=request(path,{})['job']
        assert request(path,{})['job']['id']==first['id']
        def finished():
            j=request('jobs/'+first['id'])
            return j if j['status'] in ('failed','succeeded') else None
        job=wait(finished,60)
        assert job['status']==expected,job
        return plan['plan']
    def start_node(name):
        start(name,'node','--data',tmp/name,'--controller',origin,'--id',name,'--fingerprint',pin,'--token-file',tmp/(name+'.token'))
    with contextlib.ExitStack() as stack:
        for kind in [socketserver.TCPServer,socketserver.UDPServer]:
            srv=stack.enter_context(kind((addr,target),Echo))
            threading.Thread(target=srv.serve_forever,daemon=True).start()
            stack.callback(srv.shutdown)
        try:
            client=run_controller(folder)
            request('login',{'password':password.read_text().strip()})
            assert (password.stat().st_mode & 0o777) == 0o600
            current_password=finish_installation(request,password.read_text().strip())
            print('PASS first-run password rotation and sign-in',flush=True)
            pin=request('state')['fingerprint']
            assert re.fullmatch('[a-f0-9]{64}',pin)
            cat={'nodes':[{'id':name,'address':addr,'bind':addr,'pool':str(p)} for name,p in [('a',a),('b',b),('ix',ix)]]}
            apply(cat)
            for name in ['a','b','ix']:
                token=request('nodes/'+name+'/enroll',{})['token']
                (tmp/(name+'.token')).write_text(token)
                start_node(name)
            wait(lambda: all(n['online'] for n in request('state')['nodes']))
            print('PASS 3 independent mTLS Nodes',flush=True)
            cat['templates']=[{'id':n,'protocol':'both','driver':'gost','allow':[addr],'meter':True,'transit_meter':True,'paths':[{'entry':n,'hops':['ix']}]} for n in ('a','b')]
            cat['services']=[{'id':n,'template_id':n,'target':f'{addr}:{target}','port':p,'up_mbps':10,'down_mbps':10} for n,p in [('a',a),('b',b)]]
            plan=apply(cat)
            assert len(plan['listeners'])==3 and len(plan['routes'])==2,plan
            test_port(a);test_port(b)
            state=json.dumps(request('state'))
            assert 'PRIVATE KEY' not in state and '"password"' not in state
            print('PASS shared GOST TLS relay, TCP and UDP',flush=True)
            with socket.socket() as conflict:
                conflict.bind((addr,blocked));conflict.listen()
                original=cat['nodes'][0]['pool']
                cat['nodes'][0]['pool']=str(blocked)
                cat['services'][0]['port']=blocked
                apply(cat,expected='failed')
                cat['nodes'][0]['pool']=original
                cat['services'][0]['port']=a
                test_port(a);test_port(b)
            print('PASS bind conflict and compensation',flush=True)
            backup=tmp/'backup.db';backup.write_bytes(request('backup'))
            stop('controller')
            test_port(a)
            stop('b');start_node('b')
            def echo_retry():
                try:test_port(b);return True
                except OSError:return False
            wait(echo_retry)
            print('PASS offline forwarding and offline restart',flush=True)
            restored=tmp/'restored'
            subprocess.run([binary,'restore','--data',restored,'--from',backup],check=True)
            client=run_controller(restored)
            request('login',{'password':current_password})
            assert request('state')['fingerprint']==pin
            wait(lambda:any(x['role']=='entry' and x['rx']>0 and x['tx']>0 for x in request('state')['usage'] or []),50)
            print('PASS restore, reconnect and traffic',flush=True)
            cat['services'][0]['disabled']=True
            plan=apply(cat)
            assert len(plan['listeners'])==2
            test_port(b)
            cat['services']=[]
            assert not apply(cat)['listeners']
            print('PASS deleting one reference and final release',flush=True)
        except Exception:
            for f in tmp.glob('*.log'):print(f.name,f.read_text()[-2000:],file=sys.stderr)
            raise
        finally:
            for name in list(processes):stop(name)

if __name__=='__main__':
    with tempfile.TemporaryDirectory() as root:
        smoke(Path(root))
