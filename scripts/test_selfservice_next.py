#!/usr/bin/env python3
"""Run the actual controller/Node and customer flow against private echo fixtures.

The two Linux containers are only attached to a Docker --internal bridge.
Each test IPv4 literal is assigned to a fixture before an API accepts it.
The local TLS adapter can only connect to this run's loopback controller.
No Internet targets, user accounts or global Docker configuration are used.
"""
import argparse
from fixture_setup import finish_installation
from contextlib import contextmanager
import hashlib
import http.client
import json
import os
from pathlib import Path
import secrets
import shutil
import socketserver
import ssl
import subprocess as sp
import tempfile
import threading
import time

ROOT = Path(__file__).resolve().parents[1]
IMAGE = "node:24-bookworm-slim"
ECHO = r"""
const net = require('node:net'), udp = require('node:dgram')
const label=process.argv[1]
const v6=process.argv[2]==='dual'
for (const port of [443,8443,8444,8445]){
 const server=net.createServer(c=>{
  c.on('error',()=>{})
  let data=Buffer.alloc(0)
  c.on('data',b=>{
   data=Buffer.concat([data,b])
   const at=data.indexOf('CHECK:')
   if(at<0||data.length<at+32768)return
   const header=data.subarray(0,at).toString('hex')
   c.end(label+':'+port+':'+header+':'+data.subarray(at+6,at+38).toString())
  })
 })
 server.listen(port,v6?'::':'0.0.0.0')
 const sock=udp.createSocket(v6?'udp6':'udp4')
 sock.on('message',(b,r)=>sock.send(label+':'+port+':'+b.toString(),r.port,r.address))
 sock.bind(port,v6?'::':'0.0.0.0')
}
"""
TRAFFIC = r"""
const [port,protocol,nonce]=process.argv.slice(1)
const timer=setTimeout(()=>process.exit(5),5000)
function finish(body){clearTimeout(timer);console.log(body);process.exit(0)}
if(protocol==='tcp'){
 const client=require('node:net').createConnection({host:'127.0.0.1',port:+port},()=>{
  const payload=Buffer.alloc(32768);payload.write('CHECK:'+nonce);client.write(payload)
 })
 let reply=''
 client.on('data',b=>reply+=b)
 client.on('end',()=>finish(reply))
 client.on('error',()=>process.exit(3))
}else{
 const client=require('node:dgram').createSocket('udp4')
 client.on('message',b=>finish(b.toString()))
 client.on('error',()=>process.exit(3))
 client.send(nonce,+port,'127.0.0.1')
}
"""
BRIDGE = r"""
const s=require('node:net').createConnection(9810,'127.0.0.1')
s.on('error',()=>process.exit(1))
process.stdin.on('error',()=>s.destroy())
s.on('close',()=>process.exit(0))
process.stdin.pipe(s).pipe(process.stdout)
"""


def wait(fn, label, timeout=40):
    until = time.monotonic() + timeout
    while time.monotonic() < until:
        value = fn()
        if value:
            return value
        time.sleep(.2)
    raise AssertionError(label)


def docker(*args, stdin=None):
    result = sp.run(["docker", *args], input=stdin, capture_output=True, timeout=25)
    if result.returncode:
        if args[:2] == ("network", "create") and b"overlap" in result.stderr.lower():
            raise FileExistsError("test subnet already allocated")
        raise AssertionError(f"Docker {args[0]} returned {result.returncode}")
    return result.stdout.decode().strip()


@contextmanager
def controller_adapter(container):
    class Bridge(socketserver.BaseRequestHandler):
        def handle(self):
            with sp.Popen(["docker", "exec", "-i", container, "node", "-e", BRIDGE],
                          stdin=sp.PIPE, stdout=sp.PIPE, stderr=sp.DEVNULL, bufsize=0) as relay:
                def write():
                    try:
                        while block := self.request.recv(65536):
                            view = memoryview(block)
                            while view:
                                view = view[relay.stdin.write(view):]
                    except (OSError, ValueError):
                        pass
                    finally:
                        relay.stdin.close()
                sender = threading.Thread(target=write, daemon=True)
                sender.start()
                try:
                    while block := relay.stdout.read(65536):
                        self.request.sendall(block)
                except OSError:
                    pass
                finally:
                    self.request.close()
                    if relay.poll() is None:
                        relay.terminate()
                    sender.join(timeout=2)

    with socketserver.ThreadingTCPServer(("127.0.0.1", 0), Bridge) as server:
        server.daemon_threads = True
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield server.server_address[1]
        finally:
            server.shutdown()
            thread.join(timeout=4)


class API:
    def __init__(self, port, pem):
        self.conn = http.client.HTTPSConnection("127.0.0.1", port, timeout=16,
                                              context=ssl.create_default_context(cadata=pem))
        self.session = ""

    def call(self, path, data=None, want=200):
        headers = {"Content-Type": "application/json"}
        if self.session:
            headers["Cookie"] = self.session
        self.conn.request("GET" if data is None else "POST", "/api/v2/" + path,
                          json.dumps(data).encode() if data is not None else None, headers)
        res = self.conn.getresponse()
        body = json.loads(res.read())
        if res.status != want:
            raise AssertionError((path.split("?")[0], res.status, want, str(body.get("error", ""))[:128]))
        if res.getheader("set-cookie"):
            self.session = res.getheader("set-cookie").split(";")[0]
        return body


@contextmanager
def isolated(args):
    endpoint = os.getenv("DOCKER_HOST") or docker("context", "inspect", docker("context", "show"),
                                              "--format", "{{.Endpoints.docker.Host}}")
    assert endpoint.startswith("unix:///") and Path(endpoint[7:]).is_socket()
    image = docker("image", "inspect", IMAGE, "--format", "{{.Id}}")
    label = "self-" + secrets.token_hex(6)
    # These globally shaped addresses are only reachable on the isolated
    # bridge. The process originating customer traffic has no default route.
    block = "45.244." + str(30 + secrets.randbelow(180)) + "."
    with tempfile.TemporaryDirectory(dir=args.work) as d:
        payload = Path(d)
        shutil.copyfile(args.binary, payload / "hopaxis")
        (payload / "hopaxis").chmod(0o555)
        payload.chmod(0o755)
        previous=getattr(args,"previous",None)
        if previous:
            shutil.copyfile(previous,payload/"previous")
            (payload/"previous").chmod(0o555)
        if getattr(args, "driver_files", None):
            for driver in ("realm", "gost"):
                shutil.copyfile(args.driver_files / driver, payload / driver)
                (payload / driver).chmod(0o555)
        dual = getattr(args, "ipv6", False)
        if dual:
            args.block6=f"2a19:{secrets.randbelow(65535)+1:x}:{secrets.randbelow(65535)+1:x}:e::"
        ipv6 = ["--ipv6","--subnet",args.block6+"0/64"] if dual else []
        for attempt in range(8):
            try:
                network = docker("network", "create", "--internal", "--subnet", block + "0/28", *ipv6,
                                 "--opt", "com.docker.network.bridge.enable_ip_masquerade=false", label)
                break
            except FileExistsError:
                # Other local acceptance tests can hold a subnet concurrently.
                # Retry with a fresh isolated block. Never reuse an existing bridge.
                if attempt == 7:
                    raise
                block = "45.244." + str(30 + secrets.randbelow(180)) + "."
        instances = []
        sessions = []

        def start(number, entry, *command):
            extra = []
            # Optional private test merchant, never mounted into the echo servers.
            if number == 2 and getattr(args, "commerce_assets", None):
                assets = Path(args.commerce_assets)
                if (assets.is_symlink() or not assets.is_dir() or
                        any(c in str(assets.resolve()) for c in ',\r\n"') or
                        any((assets/name).is_symlink() or not (assets/name).is_file()
                            for name in ("payment.json", "ca.pem"))):
                    raise ValueError("invalid disposable commerce fixture")
                extra = ["--mount", "type=bind,source="+str(assets.resolve())+",target=/commerce-qa,readonly",
                         "--env", "HOPAXIS_PAYMENT_FILE=/commerce-qa/payment.json",
                         "--env", "SSL_CERT_FILE=/commerce-qa/ca.pem"]
            if dual:
                extra.extend(["--ip6", args.block6+str(number)])
            if number == 2 and getattr(args, "internal_names", False):
                for host, address in (("a.customer.test", block+"3"), ("b.customer.test",block+"4"),
                                      ("mixed.customer.test",block+"3"),("mixed.customer.test","127.0.0.1")):
                    extra.extend(["--add-host",host+":"+address])
            item = docker("run", "--pull", "never", "--rm", "-d", "--network", network, "--ip", block + str(number),
                          "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--read-only",
                          "--user", "65532:65532", "--log-driver", "none", "--pids-limit", "160", "--memory", "1024m",
                          "--env", "GOMAXPROCS=2", "--tmpfs", "/tmp:rw,nosuid,nodev,noexec,size=250m,mode=1777",
                          "--mount", "type=bind,source=" + str(payload) + ",target=/fixture,readonly",
                          *extra, "--entrypoint", entry, image, *command)
            instances.append(item)
            routes = docker("exec", item, "cat", "/proc/net/route")
            assert not any(line.split()[1] == "00000000" for line in routes.splitlines()[1:])
            if dual:
                routes6=docker("exec",item,"cat","/proc/net/ipv6_route")
                assert not any(line.startswith("0"*32+" 00") and line.split()[-1]!="lo" for line in routes6.splitlines())
            return item

        try:
            assert docker("network", "inspect", network, "--format", "{{.Internal}}") == "true"
            args.echo_a = start(3, "/usr/local/bin/node", "-e", ECHO, "A", "dual" if dual else "v4")
            args.echo_b = start(4, "/usr/local/bin/node", "-e", ECHO, "B", "dual" if dual else "v4")
            controller_args = ["controller", "--profile", "full", "--data", "/tmp/controller",
                               "--listen", "127.0.0.1:9810", "--advertise", "https://127.0.0.1:9810"]
            if previous or getattr(args, "restartable", False):
                # Restartable fixtures keep the temporary data alive across
                # graceful controller shutdowns, without a host data mount.
                ctl = start(2, "/usr/local/bin/node", "-e", "setInterval(()=>{},30000)")
                if previous:
                    assert docker("exec",ctl,"/fixture/previous","version")=="v2.2.0"
                docker("exec","-d",ctl,"/fixture/previous" if previous else "/fixture/hopaxis",*controller_args)
            else:
                ctl = start(2, "/fixture/hopaxis", *controller_args)
            wait(lambda: docker("exec", ctl, "sh", "-c", "if test -s /tmp/controller/admin-password && test -s /tmp/controller/controller-ca.pem; then echo ready; fi"),
                 "controller ready")
            pem = docker("exec", ctl, "cat", "/tmp/controller/controller-ca.pem") + "\n"
            password = docker("exec", ctl, "cat", "/tmp/controller/admin-password")
            with controller_adapter(ctl) as port:
                def client():
                    item = API(port, pem)
                    sessions.append(item)
                    return item.call
                admin = client()
                admin("login", {"password": password})
                if not previous:
                    password = finish_installation(admin, password)
                yield ctl, block, admin, client, port, password
        finally:
            for api in sessions:
                api.conn.close()
            for item in instances[::-1]:
                sp.run(["docker", "rm", "-f", item], capture_output=True, timeout=25)
            docker("network", "rm", network)


def prepare(ctl, admin, client, *, health_trust=False):
    catalog = {"nodes": [{"id": "front", "name": "安全前置", "address": "127.0.0.1", "bind": "127.0.0.1",
                          "pool": "20000-20099", "excluded": [20000]}],
               "templates": [{"id": "private-template", "name": "内部模板", "driver": "native",
                              "protocol": "both", "allow": ["127.0.0.1"], "meter": True,
                              "paths": [{"entry": "front"}]},
                             {"id": "headers", "name": "首部模板", "driver": "native", "protocol": "tcp",
                              "allow": ["127.0.0.1"], "meter": True, "transport":{"proxy_send":"v1"},
                              "paths":[{"entry":"front"}]}]}
    state = admin("state")
    job = admin("plans", {"revision": state["revision"], "catalog": catalog})
    assert admin("plans/" + job["id"] + "/apply", {})["job"]["status"] == "succeeded"
    enrollment = admin("nodes/front/enroll", {})
    docker("exec", "-i", ctl, "sh", "-c", "umask 077; cat >/tmp/credential", stdin=enrollment["token"].encode())
    trust = ["--env", "SSL_CERT_FILE=/tmp/checks-ca.pem"] if health_trust else []
    docker("exec", "-d", *trust, ctl, "/fixture/hopaxis", "node", "--controller", "https://127.0.0.1:9810",
           "--fingerprint", state["fingerprint"], "--data", "/tmp/front", "--id", "front", "--token-file", "/tmp/credential")
    wait(lambda: admin("state")["nodes"][0]["online"], "authenticated node")
    users = []
    for name in ("alice", "bob"):
        creds = {"email": name + "@selfservice.test", "password": secrets.token_urlsafe(22)}
        uid = admin("commerce/accounts", creds)["id"]
        call = client()
        call("portal/login", creds)
        users.append((uid, call, creds))
    return users


def echo(ctl, port, proto, expected):
    value = secrets.token_hex(16)
    reply = docker("exec", ctl, "node", "-e", TRAFFIC, str(port), proto, value)
    assert reply == expected + (":" if proto == "udp" else "::") + value, (proto, expected, reply[:32])
    return {"entry_port": port, "protocol": proto, "target_label": expected, "nonce_matched": True}


def browser_rules(args, ctl, block, admin, origin, password, uid, creds, evidence):
    from playwright.sync_api import sync_playwright, expect
    from test_ui import launch
    import re
    import socket

    failures = []
    capture = args.work / ("browser-" + args.browser)
    capture.mkdir(exist_ok=True)
    def layout(page, name):
        overflow = page.evaluate("""Array.from(document.querySelectorAll(
            'html,main,.sheet-body,.self-editor,.self-rule,#selfservice-portal,#self-admin'))
            .filter(el=>el.scrollWidth>el.clientWidth+1).map(el=>el.className||el.id||el.tagName)""")
        assert not overflow, (name, overflow)
        assert not page.locator("input[type=password]:visible, #join-token, #discover-key").count()
        page.screenshot(path=capture/(name+".png"), caret="initial")

    with sync_playwright() as pw:
        browser = launch(pw, args.browser)
        try:
            def fresh():
                page=browser.new_page(ignore_https_errors=True,locale="zh-CN",reduced_motion="reduce",
                                      viewport={"width":1380,"height":930})
                page.set_default_timeout(18000)
                page.route("**/*",lambda route:route.continue_() if route.request.url.startswith(origin+"/") else route.abort())
                page.on("pageerror",lambda e: failures.append(str(e)[:80]))
                return page
            def click(page,op,index=0):
                page.locator(f'[data-do="{op}"]:visible').nth(index).click()
            def submit(page):
                page.locator('#sheet button[type=submit]').click()
                page.wait_for_selector("body:not(.busy)", state="attached")
                if page.locator("#sheet-error:visible").count():
                    raise AssertionError(page.inner_text("#sheet-error"))
                expect(page.locator("#sheet")).to_be_hidden()
            def user_rules():
                return admin("selfservice?account="+uid)
            def acknowledged():
                r=user_rules()
                assert r["status"] not in ("failed","rolling_back")
                return r if r["status"]=="succeeded" else None
            panel=fresh()
            panel.goto(origin+"/admin#selfservice",wait_until="networkidle")
            panel.locator("#password").fill(password)
            panel.locator("#login [type=submit]").click()
            expect(panel.locator("#self-admin [name=self-account]")).to_be_visible()
            if panel.locator("[name=self-account]").input_value()!=uid:
                panel.locator("[name=self-account]").select_option(uid)
            click(panel,"self-admin-edit")
            form=panel.locator("#sheet")
            form.locator("[name=destination_mode]").select_option("custom")
            for name,value in (("first",20000),("last",20099),("limit",5),("max_targets",4)):
                form.locator(f"[name={name}]").fill(str(value))
            form.locator("[name=auto]").check()
            form.locator("[name=addresses]").fill(block+"3,"+block+"4")
            form.locator("[name=target_ports]").fill("443,8443-8446")
            form.locator("[name=templates]").nth(1).check()
            form.locator("[name=templates1]").fill("演示入口")
            form.locator(".self-permissions summary").click()
            form.locator("[name=allow_proxy]").check()
            form.locator(".self-permissions summary").click()
            form.locator(".sheet-body").evaluate("el=>el.scrollTop=0")
            layout(panel,"grant")
            submit(panel)
            expect(panel.locator("#self-admin")).to_contain_text("已授权")
            portal=fresh()
            portal.goto(origin+"/portal",wait_until="networkidle")
            if not portal.locator("#portal-login").count():
                assert not failures, failures
                portal.reload(wait_until="networkidle")
            portal.locator("#portal-login [name=email]").fill(creds["email"])
            portal.locator("#portal-login [name=password]").fill(creds["password"])
            portal.locator("#portal-login [type=submit]").click()
            portal.locator('[data-do=tab][data-id=selfservice]').click()
            expect(portal.locator("#selfservice-portal")).to_contain_text("演示入口")
            assert "private-template" not in portal.locator("#selfservice-portal").inner_text()
            click(portal,"self-create")
            modal=portal.locator("#sheet")
            modal.locator("[name=name]").fill("字幕服务")
            modal.locator("[name=target_host]:visible").fill("127.0.0.1")
            modal.locator("[name=target_port]:visible").fill("8443")
            modal.locator("[name=proxy]").select_option("off")
            modal.locator("button[type=submit]").click()
            expect(portal.locator("#sheet-error")).to_be_visible()
            assert not user_rules()["rules"]
            layout(portal,"protection")
            modal.locator("[name=target_host]:visible").fill(block+"3")
            expect(portal.locator("#sheet-error")).to_be_hidden()
            layout(portal,"new-rule")
            submit(portal)
            state=wait(acknowledged,"first web rule applied")
            original=state["rules"][0]
            expect(portal.locator(".self-rule")).to_have_count(1)
            assert original["proxy_effective"]=="off" and original["port"]==20002
            evidence["events"].append(echo(ctl,20002,"tcp","A:8443"))
            click(portal,"self-copy")
            modal.locator("[name=name]").fill("图片服务")
            modal.locator("[name=proxy]").select_option("v2")
            submit(portal)
            state=wait(acknowledged,"copy applied")
            expect(portal.locator(".self-rule")).to_have_count(2)
            def header(port,version):
                nonce=secrets.token_hex(16)
                result=docker("exec",ctl,"node","-e",TRAFFIC,str(port),"tcp",nonce)
                label,remote,head,check=result.split(":")
                assert check==nonce and label=="A" and remote=="8443"
                raw=bytes.fromhex(head)
                if version==1:
                    assert re.fullmatch(b"PROXY TCP4 127\\.0\\.0\\.1 127\\.0\\.0\\.1 [0-9]+ "+str(port).encode()+b"\r\n",raw)
                else:
                    assert raw.startswith(b"\r\n\r\n\0\r\nQUIT\n\x21\x11\x00\x0c")
                    assert socket.inet_ntoa(raw[16:20])==socket.inet_ntoa(raw[20:24])=="127.0.0.1"
                    assert int.from_bytes(raw[26:28],"big")==port
                evidence["events"].append({"entry_port":port,"proxy":version,"source":"127.0.0.1","nonce_matched":True})
            header(20003,2)
            evidence["events"].append(echo(ctl,20002,"tcp","A:8443"))
            layout(portal,"customer")
            click(portal,"self-edit",1)
            modal.locator("[name=proxy]").select_option("v1")
            submit(portal)
            wait(acknowledged,"v1 applied")
            header(20003,1)
            for title in ("家庭","笔记本"):
                click(portal,"self-folders")
                modal.locator("[name=name]").fill(title)
                submit(portal)
                expect(portal.locator("[name=self_filter_group]")).to_contain_text(title)
            portal.locator("[name=self_page]").check()
            click(portal,"self-assign")
            # The selected rules are fetched before the sheet is opened.
            expect(modal.locator('[name=groups]')).to_have_count(2)
            for check in modal.locator('[name=groups]').all():
                check.check()
            submit(portal)
            expect(portal.locator(".self-folder")).to_have_count(4)
            click(portal,"self-export")
            modal.locator("button[type=submit]").click()
            download=modal.locator("#self-download [data-piece]").first
            expect(download).to_be_visible()
            with portal.expect_download() as saved:
                download.click()
            exported=json.loads(saved.value.path().read_text())
            assert len(exported["rows"])==2 and exported["rows"][0]["groups"]==["家庭","笔记本"]
            assert all(k not in exported["rows"][0] for k in ("owner","id","usage","managed","account"))
            click(portal,"close")
            click(portal,"self-folders")
            modal.locator("[name=op]").select_option("delete")
            submit(portal)
            expect(portal.locator(".self-folder")).to_have_count(2)
            click(portal,"self-layout")
            modal.locator("[name=mode]").select_option("list")
            modal.locator("[name=sort]").select_option("port")
            modal.locator("[name=width_target]").fill("260")
            submit(portal)
            expect(portal.locator(".self-table tbody tr")).to_have_count(2)
            layout(portal,"list")
            click(portal,"self-layout")
            modal.locator("[name=mode]").select_option("cards")
            submit(portal)
            expect(portal.locator(".self-rule")).to_have_count(2)
            click(portal,"self-import")
            modal.locator("[name=import_text]").fill("20002:"+block+"3:443\n20004:"+block+"4:443")
            modal.locator("button[type=submit]").click()
            expect(modal.locator(".self-result")).to_have_count(2)
            expect(modal.locator(".self-result").first).to_contain_text("失败")
            expect(modal.locator(".self-result").last).to_contain_text("可以提交")
            layout(portal,"import-review")
            submit(portal)
            state=wait(acknowledged,"partial import applied")
            expect(portal.locator(".self-rule")).to_have_count(3)
            click(portal,"self-results")
            modal.locator("button[type=submit]").click()
            failed=modal.locator("[name=failed_rows]")
            corrections=json.loads(failed.input_value())
            assert len(corrections)==1 and corrections[0]["line"]==1 and corrections[0]["rule"]["port"]==20002
            corrections[0]["rule"]["port"]=20005
            failed.fill(json.dumps(corrections))
            modal.locator("button[type=submit]").click()
            expect(modal.locator(".self-result")).to_have_count(1)
            submit(portal)
            state=wait(acknowledged,"failed row retried")
            expect(portal.locator(".self-rule")).to_have_count(4)
            assert sorted(r["port"] for r in state["rules"])==[20002,20003,20004,20005]
            evidence["groups_and_import"]={"multi_group":True,"exported":2,"conflict":20002,"retry":20005,"created":2}
            portal.set_viewport_size({"width":375,"height":825})
            portal.emulate_media(color_scheme="dark")
            expect(portal.locator('[data-do=self-copy]:visible').first).to_be_visible()
            portal.locator(".self-rule").first.evaluate("e=>e.scrollIntoView({block:'center'})")
            layout(portal,"mobile")
            click(panel,"self-admin-refresh")
            expect(panel.locator("#self-admin .self-rule")).to_have_count(4)
            layout(panel,"admin")
            click(panel,"self-admin-edit")
            form.locator(".self-permissions summary").click()
            form.locator("[name=allow_proxy]").uncheck()
            submit(panel)
            state=wait(acknowledged,"proxy override revoked")
            assert len(state["rules"])==4 and all(r["proxy"]=="inherit" and r["proxy_effective"]=="v1" for r in state["rules"])
            header(20002,1)
            header(20003,1)
            expect(panel.locator('[data-do=self-admin-revoke]')).to_be_visible()
            click(panel,"self-admin-revoke")
            layout(panel,"withdraw-approval")
            submit(panel)
            state=wait(acknowledged,"grant withdrawn")
            assert all(r["disabled"] and "revoked" in r["reasons"] for r in state["rules"])
            click(portal,"self-refresh")
            expect(portal.locator("[data-do=self-start]")).to_have_count(0)
            expect(portal.locator("#selfservice-portal")).to_contain_text("授权已撤回")
            layout(portal,"withdrawn-mobile")
            admin("commerce/action",{"action":"adjust","account":uid,"text":"lab credit",
                                     "key":secrets.token_hex(14),"amount":500})
            click(panel,"self-offer")
            form.locator("[name=product_name]").fill("独立用量授权")
            form.locator("[name=unit_enabled]").check()
            form.locator("[name=unit_stock]").fill("1")
            form.locator("[name=unit_reserve]").fill("2")
            form.locator("[name=unit_price]").fill("1000000")
            protected = getattr(args, "offline_credit", False)
            if protected:
                form.locator("[name=offline_reserve_cents]").fill("200")
            form.locator("[name=unit_scale]").fill("1000")
            form.locator("[name=pay_destination_mode]").select_option("custom")
            form.locator("[name=pay_first]").fill("20020")
            form.locator("[name=pay_last]").fill("20029")
            form.locator("[name=pay_limit]").fill("2")
            form.locator("[name=pay_auto]").check()
            form.locator("[name=pay_addresses]").fill(block+"4")
            form.locator("[name=pay_target_ports]").fill("443")
            form.locator("[name=pay_templates]").nth(0).check()
            form.locator("[name=pay_templates0]").fill("按量 A")
            submit(panel)
            click(portal,"self-refresh")
            click(portal,"self-claim")
            if protected:
                expect(modal.locator(".meter-credit")).to_contain_text("¥2.00")
            modal.locator("[name=approve_meter]").check()
            layout(portal,"metered-claim")
            submit(portal)
            click(portal,"self-create")
            modal.locator("[name=name]").fill("按量实测")
            modal.locator("[name=target_host]:visible").fill(block+"4")
            modal.locator("[name=target_port]:visible").fill("443")
            modal.locator("[name=protocol]").select_option("both")
            submit(portal)
            state=wait(acknowledged,"metered rule applied")
            assert len(state["rules"])==5 and any(r["port"]==20020 and r["phase"]=="confirmed" for r in state["rules"])
            if protected:
                def funding():
                    return any(s.get("billing",{}).get("offline_credit",{}).get("unreported",0)>0
                               for s in user_rules()["sources"])
                wait(funding,"private meter lease issued")
            for proto in ("tcp","udp"):
                evidence["events"].append(echo(ctl,20020,proto,"B:443"))
            def billed():
                current=user_rules()
                for src in current["sources"]:
                    bill=src.get("billing")
                    if bill and bill["paid"]>0:return bill
            bill=wait(billed,"metered charge",80)
            assert bill["paid"]==bill["cost"]==(bill["rx"]+bill["tx"])*1000000//2**30
            evidence["billing"]={key:bill[key] for key in ("paid","cost","rx","tx","due")}
            if protected:
                credit = bill["offline_credit"]
                assert credit["held_cents"] == 200 and not credit["gap"] and not credit["released"]
                assert bill["due"] == 0
                evidence["billing"]["protected"] = credit["held_cents"]
            click(portal,"self-refresh")
            expect(portal.locator(".self-bill")).to_contain_text("已付")
            portal.locator(".self-bill").first.evaluate("el=>el.scrollIntoView({block:'center'})")
            layout(portal,"metered-paid")
            portal.evaluate("localStorage.setItem('hopaxis-language','en')")
            portal.reload(wait_until="networkidle")
            portal.locator('[data-do=tab][data-id=selfservice]').click()
            expect(portal.locator("#selfservice-portal")).to_contain_text("Metered self-service")
            portal.locator(".self-bill").first.evaluate("el=>el.scrollIntoView({block:'center'})")
            layout(portal,"metered-mobile-en")
            click(portal,"self-create")
            modal.locator("[name=name]").fill("Blocked destination")
            modal.locator("[name=target_host]:visible").fill("127.0.0.1")
            modal.locator("[name=target_port]:visible").fill("443")
            modal.locator("button[type=submit]").click()
            expect(portal.locator("#sheet-error")).to_contain_text("violates the grant or security policy")
            assert len(user_rules()["rules"]) == 5
            layout(portal,"protection-en")
            panel.evaluate("localStorage.setItem('hopaxis-language','en')")
            panel.reload(wait_until="networkidle")
            expect(panel.locator("#self-admin [name=self-account]")).to_be_visible()
            if panel.locator("[name=self-account]").input_value()!=uid:
                panel.locator("[name=self-account]").select_option(uid)
            click(panel,"self-admin-edit")
            expect(form.locator("[name=destination_mode]")).to_contain_text("Custom destinations only")
            expect(form.locator("[name=templates1]")).to_have_value("演示入口")
            layout(panel,"grant-en")
            print("PASS actual metered seat, both protocols, verified integer charge", bill["paid"], flush=True)
            assert not failures, failures
            evidence["browser"]=args.browser
            evidence["ui_verified"]=["administrator grant","invalid target refused","creation","copy","v1/v2","inherit on revocation","forced stop"]
            print("PASS",args.browser,"admin grant, portal create/edit/copy, raw PROXY v1/v2, permission withdrawal",flush=True)
        finally:
            browser.close()


def execute(args):
    evidence = {"passed": False, "controller_sha256": hashlib.sha256(args.binary.read_bytes()).hexdigest(),
                "events": []}
    with isolated(args) as (ctl, block, admin, client, port, password):
        (uid, alice, credentials), (bob_id, bob, bob_credentials) = prepare(ctl, admin, client)
        print("PASS fresh Controller and Node, mTLS enrollment, two portal sessions", flush=True)
        grant = {"first": 20000, "last": 20099, "limit": 3, "destination_mode": "custom",
                 "manual": True, "auto": True, "protocols": ["tcp", "udp", "both"], "address_mode": "allow",
                 "addresses": [block + "3", block + "4"], "target_ports": "443,8443-8446", "limits":{"quota_bytes":2**27, "direction":"total", "reset":"never"},
                 "max_targets": 11, "allow_proxy": True, "templates": [{"id": "private-template", "label": "入口 A"}]}
        base = "portal/selfservice"
        def state():
            row = alice(base)
            assert "private-template" not in str(row) and row["account"] == uid
            return row
        def wait_ready():
            def done():
                view = state()
                assert view["status"] != "failed"
                return view if view["status"] == "succeeded" else None
            return wait(done, "Node acknowledgement")
        s = state()
        admin("selfservice", dict(action="grant", account=uid, version=s["version"], revision=s["revision"], grant=grant))
        s = state()
        assert not s["grant"].get("destinations")
        new = dict(action="create", account=uid, version=s["version"], revision=s["revision"], name="端口切换",
                   source="manual", template=s["grant"]["templates"][0]["id"], destination_mode="custom",
                   target_host=block+"3", target_port=8443, protocol="both", auto=True, key=secrets.token_hex(12))
        bob(base, new, 401)
        for proto in ("udp", "both"):
            for override in ("off", "v1", "v2"):
                denied = dict(new, protocol=proto, proxy=override, key=secrets.token_hex(12))
                alice(base, dict(denied, preview=True), 403)
                alice(base, denied, 403)
        assert not state()["rules"]
        evidence["non_tcp_proxy_denied"] = True
        for forbidden in ("127.0.0.1", "169.254.169.254", "10.0.0.1", "::ffff:127.0.0.1", block + "2"):
            alice(base, dict(new, target_host=forbidden), 422)
        alice(base, dict(new, destination="bad"), 400)
        alice(base, dict(new, target_port=1), 422)
        preview = alice(base, dict(new, preview=True))
        assert preview["port"] == 20001
        created = alice(base, new)
        assert alice(base, new)["id"] == created["id"]
        s = wait_ready()
        rule, = s["rules"]
        assert rule["port"] == 20001 and rule["target_port"] == 8443
        assert not bob(base)["rules"]
        def traffic(label):
            for proto in ("tcp", "udp"):
                evidence["events"].append(echo(ctl, 20001, proto, label))
        wait(lambda: any(x.get("held",0) for x in admin("shared-quotas?service="+created["id"])), "shared spend lease")
        traffic("A:8443")
        print("PASS no fixed destinations, automatic port, TCP + UDP A:8443", flush=True)
        def recorded():
            entry = state()["rules"][0]
            return entry["usage"]["rx"] + entry["usage"]["tx"]
        before = wait(recorded, "first billing sample", timeout=75)
        evidence["measured_before"] = before
        for host, target_port, label in ((block+"3", 443, "A:443"), (block+"4", 443, "B:443")):
            s = state()
            update = dict(new, id=created["id"], action="update", auto=False, port=20001,
                          target_host=host, target_port=target_port, version=s["version"], revision=s["revision"],
                          key=secrets.token_hex(12))
            alice(base, update)
            s = wait_ready()
            rule, = s["rules"]
            assert rule["id"] == created["id"] and rule["port"] == 20001
            assert rule["target_host"] == host and rule["target_port"] == target_port
            traffic(label)
            assert recorded() >= before
            print("PASS same rule, same entry, history preserved, TCP + UDP", label, flush=True)
        evidence["measured_after"] = wait(lambda: recorded() if recorded()>before else False,"new listener usage",75)
        quota=admin("shared-quotas?service="+created["id"])[0]
        # "held" is the issued cumulative ceiling, including consumption.
        assert quota["scope"]=="grant" and quota["quota"]==2**27
        assert 0<quota["consumed"]<=quota["held"]<=quota["quota"]
        assert quota["remaining"]==quota["quota"]-quota["consumed"]
        evidence["quota"]={k:quota[k] for k in ("quota","held","consumed","remaining")}
        def pool(strategy,items,probes,denied=False):
            s=state()
            payload=dict(action="update",account=uid,id=created["id"],name="多目标测试",source="manual",
                         version=s["version"],revision=s["revision"],template=new["template"],port=20001,protocol="both",
                         destination_mode="multi",targets=dict(version=1,strategy=strategy,items=items),
                         key=secrets.token_hex(12))
            if denied:
                alice(base,payload,422)
                return
            alice(base,payload)
            wait_ready()
            values=[]
            for _ in range(probes):
                nonce=secrets.token_hex(16)
                result=docker("exec",ctl,"node","-e",TRAFFIC,"20001","tcp",nonce)
                label,target_port,head,test=result.split(":")
                assert test==nonce and label in ("A","B") and target_port=="8443" and not head
                values.append(label)
                if strategy=="random" and len(set(values))==2:
                    break
            evidence["events"].append({"strategy":strategy,"echoes":values})
            if strategy=="failover": assert set(values)=={"B"}
            if strategy=="ip_hash": assert len(set(values))==1
            if strategy=="round_robin": assert all(x!=y for x,y in zip(values,values[1:]))
            if strategy=="random": assert len(set(values))==2
        a,b=dict(host=block+"3",port=8443),dict(host=block+"4",port=8443)
        pool("round_robin",[a,dict(host="::ffff:127.0.0.1",port=8443)],0,True)
        pool("failover",[dict(host=block+"3",port=8446),b],2)
        pool("round_robin",[a,b],4)
        pool("random",[a,b],24)
        pool("ip_hash",[a,b],5)
        print("PASS protected dual-stack input, shared lease and four actual final-target policies",flush=True)
        if args.browser:
            browser_rules(args,ctl,block,admin,f"https://127.0.0.1:{port}",password,bob_id,bob_credentials,evidence)
        current=admin("management-traffic")
        assert current["nodes"][0]["stream"],"active SSE expected before fallback"
        admin("management-traffic",{"revision":current["config"]["revision"],"action":"override","nodes":["front"],
                                    "policy":{"mode":"realtime","poll_only":True}})
        wait(lambda:not admin("management-traffic")["nodes"][0]["stream"],"switch from SSE to polling")
        s=state()
        change=dict(new,id=created["id"],action="update",auto=False,port=20001,version=s["version"],revision=s["revision"],
                    target_host=block+"4",target_port=443,key=secrets.token_hex(12))
        updated=alice(base,change)
        assert alice(base,change)["id"]==updated["id"]
        wait_ready()
        traffic("B:443")
        evidence["poll_only_replay"]="one rule, confirmed, B:443"
        evidence["passed"] = True
        print("PASS polling-only update, replay and data plane", flush=True)
    (args.work / "selfservice-e2e.json").write_text(json.dumps(evidence, indent=2) + "\n")


if __name__ == "__main__":
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browser", choices=["chromium","webkit"])
    parser.add_argument("--offline-credit", action="store_true", help="Exercise the optional rolling meter hold")
    parser.add_argument("--binary", required=True, type=Path, help="local Linux HopAxis binary for Docker daemon architecture")
    parser.add_argument("--work", type=Path, default=ROOT / "bin/next-release/self")
    options = parser.parse_args()
    options.binary = options.binary.resolve()
    options.work = options.work.resolve()
    options.work.mkdir(parents=True, exist_ok=True)
    execute(options)
