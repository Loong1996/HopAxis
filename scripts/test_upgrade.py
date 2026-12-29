"""Offline end-to-end maintenance exercise. Linux only; accepts two local build fixtures."""
import hashlib
import http.cookiejar
import json
import os
import pathlib
import platform
import ssl
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
from contextlib import ExitStack,contextmanager

@contextmanager
def process(binary,*args):
    p=subprocess.Popen([binary,*args],env={k:v for k,v in os.environ.items() if not k.startswith("HOPAXIS_")})
    try: yield p
    finally:
        p.terminate()
        p.wait(timeout=20)

def wait(test):
    limit=time.monotonic()+50
    while time.monotonic()<limit:
        try:
            v=test()
            if v:return v
        except (FileNotFoundError,urllib.error.URLError,ConnectionRefusedError):
            pass
        time.sleep(.25)
    raise TimeoutError(test)

def verify(d,original,updated):
    with ExitStack() as stack:
        ctl=d/'ctrl'
        node=d/'edge'
        import socket
        with socket.socket() as s:
            s.bind(('127.0.0.1',0))
            addr='127.0.0.1:'+str(s.getsockname()[1])
        url='https://'+addr
        stack.enter_context(process(original,'controller','--data',ctl,'--listen',addr))
        wait(lambda:(ctl/'controller-ca.pem').is_file())
        client=urllib.request.build_opener(urllib.request.ProxyHandler({}),urllib.request.HTTPSHandler(context=ssl.create_default_context(cafile=str(ctl/'controller-ca.pem'))),urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
        def api(path,obj=None):
            req=urllib.request.Request(url+'/api/v2/'+path,json.dumps(obj).encode() if obj is not None else None,{'Content-Type':'application/json'})
            with client.open(req,timeout=18) as r:
                if path.startswith('backup'):return r.read()
                return json.load(r)
        wait(lambda:api('login',{'password':(ctl/'admin-password').read_text().strip()}))
        def apply(rev,catalog):
            plan=api('plans',{'revision':rev,'catalog':catalog})
            job=api('plans/'+plan['id']+'/apply',{})['job']
            wait(lambda:api('jobs/'+job['id'])['status']=='succeeded')
        apply(0,{'nodes':[{'id':'a','name':'Local','address':'127.0.0.1','pool':'20001-20010','excluded':[20004]}]})
        tokens=api('nodes/a/enroll',{})
        f=d/'token'
        f.write_text(tokens['token'])
        pkg=d/'local'/'v2.1.1'
        pkg.mkdir(parents=True)
        asset='hopaxis-linux-'+{'aarch64':'arm64','x86_64':'amd64','armv7l':'armv7'}[platform.machine()]
        (pkg/asset).write_bytes(updated.read_bytes())
        (pkg/'SHA256SUMS').write_text('0'*64+'  '+asset)
        child=stack.enter_context(process(original,'node','--id','a','--controller',url,'--data',node,'--allow-updates','--token-file',f,'--fingerprint',tokens['fingerprint'],'--package-dir',pkg.parent))
        wait(lambda:api('state')['nodes'][0]['online'])
        assert api('nodes/a/ports?protocol=both')['free']==9
        def task(kind,expected='succeeded',**kwargs):
            api('maintenance',dict(nodes=['a'],action=kind,**kwargs))
            def status():
                assert child.poll() is None
                job=api("maintenance")[0]
                return job if job['status']!='pending' else None
            result=wait(status)
            assert result['status']==expected,result
            return result
        task('proxy',proxy='direct')
        task('proxy','failed',proxy='http://127.0.0.1:1')
        task('upgrade','failed',version='v2.1.1')
        assert api('state')['nodes'][0]['version']=='v2.1.0'
        (pkg/'SHA256SUMS').write_text(hashlib.sha256(updated.read_bytes()).hexdigest()+'  '+asset)
        task('upgrade',version='v2.1.1')
        assert api('state')['nodes'][0]['version']=='v2.1.1'
        task('rollback')
        assert api('state')['nodes'][0]['version']=='v2.1.0'
        print('PASS proxy fallback, digest rejection, supervised upgrade and rollback',flush=True)
        passphrase=d/'passphrase'
        passphrase.write_text(os.urandom(22).hex())
        age=d/'archive.age'
        age.write_bytes(api('backup/encrypted',dict(passphrase=passphrase.read_text())))
        assert age.read_bytes().startswith(b'age-encryption.org/v1')
        bad=d/'wrong'
        bad.write_text('incorrect-passphrase')
        assert subprocess.call([original,'restore','--data',d/'restore','--from',age,'--passphrase-file',bad])!=0
        assert not (d/'restore'/'controller.db').exists()
        subprocess.run([original,'restore','--data',d/'restore','--from',age,'--passphrase-file',passphrase],check=True)
        assert (d/'restore'/'controller.db').exists()
        print('PASS age encryption and safe offline restore',flush=True)
if __name__=='__main__':
    with tempfile.TemporaryDirectory() as tmp:
        verify(pathlib.Path(tmp),*[pathlib.Path(arg).resolve() for arg in sys.argv[1:]])
