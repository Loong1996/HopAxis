"""End-to-end SQLite handoff on loopback. Does not require root or external traffic."""
import contextlib
import hashlib
import http.cookiejar
import json
import os
from pathlib import Path
import socket
import socketserver
import ssl
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request


class Echo(socketserver.BaseRequestHandler):
    def handle(self):
        while data := self.request.recv(4096):
            self.request.sendall(data)


def spare_ports():
    with contextlib.ExitStack() as st:
        sockets = [st.enter_context(socket.socket()) for _ in range(4)]
        for s in sockets:
            s.bind(('127.0.0.1', 0))
        return [s.getsockname()[1] for s in sockets]


def wait(probe):
    end = time.monotonic() + 25
    while time.monotonic() < end:
        try:
            if result := probe():
                return result
        except (FileNotFoundError, OSError, urllib.error.URLError):
            pass
        time.sleep(.2)
    raise TimeoutError(probe)


def exercise(binary, work):
    env = {k: v for k, v in os.environ.items() if not k.startswith('HOPAXIS_')}
    env.update(NO_PROXY='*', no_proxy='*')
    src, dst, node = work/'old', work/'new', work/'node'
    source, destination, listener, other = spare_ports()
    original, replacement = f'127.0.0.1:{source}', f'127.0.0.1:{destination}'
    password = work/'admin-password'
    password.write_text(os.urandom(24).hex())
    password.chmod(0o600)
    secret = work/'passphrase'
    secret.write_text(os.urandom(20).hex())

    def run(*args, success=True):
        p = subprocess.run([binary, *args], cwd=work, env=env, capture_output=True, timeout=40)
        if (p.returncode == 0) != success:
            raise AssertionError(p.stderr.decode())

    def start(*args):
        p = subprocess.Popen([binary, *args], cwd=work, env=env,
                             stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        stack.callback(stop, p)
        return p

    def stop(child):
        if child.poll() is None:
            child.terminate()
            child.wait(timeout=15)

    def connect(host, ca):
        wait(ca.is_file)
        client = urllib.request.build_opener(urllib.request.ProxyHandler({}),
                    urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()),
                    urllib.request.HTTPSHandler(context=ssl.create_default_context(cafile=str(ca))))

        def call(path, data=None):
            req = urllib.request.Request('https://'+host+'/api/v2/'+path,
                None if data is None else json.dumps(data).encode(), {'Content-Type':'application/json'})
            with client.open(req, timeout=6) as r:
                return json.load(r)
        wait(lambda:call('login', {'password':password.read_text().strip()}))
        return call

    def apply(api,rev,catalog):
        plan = api('plans', {'revision':rev, 'catalog':catalog})
        job = api('plans/'+plan['id']+'/apply', {})['job']
        wait(lambda:api('jobs/'+job['id'])['status']=='succeeded')

    def echo(sock):
        payload = os.urandom(64)
        sock.sendall(payload)
        assert sock.recv(len(payload),socket.MSG_WAITALL)==payload

    with contextlib.ExitStack() as stack:
        server = stack.enter_context(socketserver.ThreadingTCPServer(('127.0.0.1',0), Echo))
        threading.Thread(target=server.serve_forever, daemon=True).start()
        stack.callback(server.shutdown)
        old = start('controller','--data',src,'--listen',original,'--password-file',password,'--unattended-setup')
        api = connect(original,src/'controller-ca.pem')
        pin = api('state')['fingerprint']
        catalog = {'nodes':[{'id':'a','address':'127.0.0.1','bind':'127.0.0.1'}]}
        apply(api,0,catalog)
        token=work/'token'
        token.write_text(api('nodes/a/enroll',{})['token'])
        n=start('node','--data',node,'--id','a','--fingerprint',pin,'--controller','https://'+original,
              '--token-file',token)
        wait(lambda:api('state')['nodes'][0]['online'])
        catalog['templates']=[{'id':'t','protocol':'tcp','driver':'native','allow':['127.0.0.1'],'paths':[{'entry':'a'}]}]
        catalog['services']=[{'id':'s','template_id':'t','port':listener,'target':f'127.0.0.1:{server.server_address[1]}'}]
        apply(api,1,catalog)
        stream = stack.enter_context(socket.create_connection(('127.0.0.1', listener),timeout=3))
        echo(stream)
        args=['handoff','receive','--controller','https://'+original,'--fingerprint',pin,
              '--password-file',password,'--passphrase-file',secret,'--data',dst,'--revision','2']
        run(*args,success=False)
        run(*args[:-1],'1','--retire-source',success=False)
        run(*args,'--retire-source','--fingerprint','0'*64,success=False)
        assert api('state')['revision']==2 and not (src/'handed-off').exists()
        dst.mkdir(exist_ok=True)
        marker=dst/'unrelated'
        marker.touch()
        run(*args,'--retire-source',success=False)
        assert marker.exists() and api('state')['revision']==2
        marker.unlink()
        print('PASS confirmation, revision, pin and empty destination guards',flush=True)
        run(*args,'--retire-source')
        try:
            api('state')
        except urllib.error.HTTPError as e:
            assert e.code==503
        else:
            raise AssertionError('source was not fenced')
        receipt=json.loads((src/'handed-off/receipt.json').read_text())
        snapshot=(src/'handed-off/controller.db.age').read_bytes()
        assert snapshot.startswith(b'age-encryption.org/v1')
        assert receipt['sha256']==hashlib.sha256(snapshot).hexdigest()
        assert receipt['revision']==2
        echo(stream)
        stop(old)
        run('controller','--data',src,'--listen',original,success=False)
        start('controller','--data',dst,'--listen',replacement)
        api2=connect(replacement,src/'controller-ca.pem')
        assert api2('state')['fingerprint']==pin
        print('PASS encrypted final snapshot and durable source retirement',flush=True)
        rogue=work/'unrelated'
        start('controller','--data',rogue,'--listen',f'127.0.0.1:{other}')
        wait((rogue/'controller-ca.pem').is_file)
        run('handoff','relay','--data',src,'--listen',original,'--target',f'127.0.0.1:{other}',success=False)
        run('handoff','relay','--data',dst,'--listen',original,'--target',replacement,success=False)
        seen=api2('state')['nodes'][0]['last_seen']
        start('handoff','relay','--data',src,'--listen',original,'--target',replacement)
        wait(lambda:api2('state')['nodes'][0]['last_seen']>seen)
        assert n.poll() is None
        echo(stream)
        through = connect(original,src/'controller-ca.pem')
        catalog['nodes'][0]['name']='moved'
        apply(through,2,catalog)
        assert api2('state')['catalog']['nodes'][0]['name']=='moved'
        assert api2('state')['revision']==3
        print('PASS pinned relay, same Node, continuous TCP and new controller commits',flush=True)


if __name__=='__main__':
    with tempfile.TemporaryDirectory(prefix="hopaxis-handoff-") as tmp:
        exercise(Path(sys.argv[1]).resolve(strict=True),Path(tmp))
