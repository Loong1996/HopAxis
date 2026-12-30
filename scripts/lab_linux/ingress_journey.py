#!/usr/bin/env python3
"""Two live Nodes, two independent Linux network namespaces and a browser.

Every firewall command runs inside a new private namespace in the disposable
offline ARM64 Debian guest created by ingress.py. This file is never a host
network configuration tool. No external routes, host devices or host sudo.
"""
import argparse
from contextlib import ExitStack
import json
import os
from pathlib import Path
import socket
import sys
import time

from ingress import guest,OUT,ROOT
sys.path.insert(0,str(ROOT/"scripts/bench_management"))
from cluster import Cluster,wait
from plugin_actions import button,confirm,open_browser
from playwright.sync_api import expect

PLUGIN="regional-ingress"
TOOLS=Path(__file__).resolve().parent

NETWORK="""set -eu
test -f /run/ingress-lab-only
test -z "$(ip route show default)"
ip addr add 198.19.0.1/32 dev lo
for i in 1 2; do
 if [ "$i" = 1 ]; then n=ingress-a; else n=ingress-b; fi
 ip link add peer$i type veth peer name eth$i netns "$n"
 ip link set peer$i up
 ip -n "$n" link set eth$i up
 ip addr add 198.18.$i.1/24 dev peer$i
 ip addr add 198.18.$i.3/24 dev peer$i
 ip -6 addr add 2001:db8:$i::1/64 dev peer$i nodad
 ip -6 addr add 2001:db8:$i::3/64 dev peer$i nodad
 ip -n "$n" addr add 198.18.$i.2/24 dev eth$i
 ip -n "$n" -6 addr add 2001:db8:$i::2/64 dev eth$i nodad
 ip -n "$n" route add 198.19.0.1/32 via 198.18.$i.1 dev eth$i
 test -z "$(ip -n "$n" route show default)"
done
chmod 700 /root/hopaxis
systemd-run --quiet -p Environment=GOMAXPROCS=2 --unit=lab-control /root/hopaxis controller \
 --data /root/control --listen 0.0.0.0:19443 --profile full --advertise https://198.19.0.1:19443
systemd-run --quiet --unit=lab-echo /usr/bin/python3 /root/echo.py
timeout 15 bash -c 'until test -s /root/control/controller-ca.pem && test -s /root/control/admin-password; do sleep .2; done'
"""

ECHO="""import socket,socketserver,threading
class Echo(socketserver.BaseRequestHandler):
 def handle(self):
  if isinstance(self.request,tuple):
   body,s=self.request
   s.sendto(body,self.client_address)
   return
  while body:=self.request.recv(2048):self.request.sendall(body)
for family,host in [(socket.AF_INET,'198.18.1.1'),(socket.AF_INET6,'2001:db8:2::1')]:
 for base in [socketserver.ThreadingTCPServer,socketserver.ThreadingUDPServer]:
  class Service(base):
   address_family=family
  s=Service((host,30770),Echo)
  threading.Thread(target=s.serve_forever,daemon=True).start()
threading.Event().wait()
"""
PROBE="""import socket,json
def check(node,source,port,protocol,handshake):
 addr='198.18.1.2' if node=='a' else '2001:db8:2::2'
 src='198.18.1.'+str(source) if node=='a' else '2001:db8:2::'+str(source)
 typ=socket.SOCK_STREAM if protocol=='tcp' else socket.SOCK_DGRAM
 with socket.socket(socket.AF_INET if node=='a' else socket.AF_INET6,typ) as s:
  s.settimeout(.6)
  s.bind((src,0))
  try:
   s.connect((addr,port))
   if handshake:return True
   s.sendall(b'region-lab-echo')
   return s.recv(128)==b'region-lab-echo'
  except TimeoutError:return False
"""
OLD="""import socket,time,pathlib
s=socket.create_connection(('198.18.1.2',30001),timeout=4,source_address=('198.18.1.3',0))
ticket=pathlib.Path('/run/old-ok')
i=0
while True:
 s.sendall(b'keep')
 assert s.recv(4)==b'keep'
 i+=1
 ticket.write_text(str(i))
 time.sleep(.3)
"""


class Panel:
    api=Cluster.api
    apply=Cluster.apply
    login=Cluster.login

    def __init__(self,vm,origin,binary):
        self.vm=vm
        self.origin=origin
        vm.send(binary,"/root/hopaxis")
        vm.run("cat >/root/echo.py",ECHO.encode())
        vm.run("cat >/root/old.py",OLD.encode())
        vm.run(NETWORK)
        self.admin=vm.run("cat /root/control/admin-password",capture=True).decode().strip()
        self.ca=vm.run("cat /root/control/controller-ca.pem",capture=True).decode()
        self.login()
        self.pin=self.api("state")["fingerprint"]
        records=[("a","198.18.1.2","198.18.1.0/24","198.18.1.1:30770"),
                 ("b","2001:db8:2::2","2001:db8:2::/64","[2001:db8:2::1]:30770")]
        self.catalog={"nodes":[dict(id=n,name="Edge "+n,address=ip,bind=ip,pool="19443,30001-30012") for n,ip,_,_ in records]}
        self.apply(self.catalog)
        for n,_,_,_ in records:
            token=self.api(f"nodes/{n}/enroll",{})["token"]
            vm.run(f"umask 077; cat >/root/token-{n}",token.encode())
            vm.run(f"""systemd-run --quiet --unit=lab-node-{n} -p Environment=GOMAXPROCS=2 \
            -p Environment=HOPAXIS_ALLOW_INGRESS=1 \
            -p Environment=HOPAXIS_INGRESS_PORTS=tcp/30001,udp/30001,tcp/30002,tcp/19443 \
            /usr/sbin/ip netns exec ingress-{n} /root/hopaxis node \
            --controller https://198.19.0.1:19443 --id {n} --fingerprint {self.pin} \
            --data /root/edge-{n} --token-file /root/token-{n}""")
        wait(lambda:all(v["online"] for v in self.api("state")["nodes"]),why="two new nodes")
        self.catalog.update(templates=[dict(id="tpl-"+n,protocol="both",driver="native",allow=[mask],paths=[dict(entry=n)],meter=True)
                                       for n,_,mask,_ in records],
                            services=[dict(id=f"{n}-{p}",template_id="tpl-"+n,port=p,target=target)
                                      for n,_,_,target in records for p in [19443,30001,30002]])
        self.apply(self.catalog)
        print("PASS both Node identities online; dual-stack business listeners ready",flush=True)

    def packets(self,name,cases,handshake=False):
        code=PROBE+"\nprint(json.dumps([check(*args,"+str(handshake)+") for args in "+repr([x[:4] for x in cases])+"]))\n"
        actual=json.loads(self.vm.run("python3 -",code.encode(),capture=True))
        for c,got in zip(cases,actual,strict=True):
            if c[-1]!=got:raise AssertionError((name,c,got))
        print("PASS",name,len(cases),flush=True)
        return {"phase":name,"samples":cases,"handshake_only":handshake}


def journey(opts):
    path=opts.out
    path.mkdir(parents=True,exist_ok=False)
    with socket.socket() as sock:
        sock.bind(("127.0.0.1",0))
        port=sock.getsockname()[1]
    with ExitStack() as stack:
        vm=stack.enter_context(guest(port))
        panel=Panel(vm,"https://127.0.0.1:"+str(port),opts.bin)
        page=open_browser(stack,panel)
        sheet=page.locator("#sheet")
        errors=[]
        page.on("pageerror",lambda err:errors.append(str(err)[:140]))
        evidence=[]
        def snap(name):
            page.screenshot(path=str(path/(name+".png")))
        def check(name,cases,handshake=False):
            evidence.append(panel.packets(name,cases,handshake))
            (path/"evidence.json").write_text(json.dumps(evidence,indent=2)+"\n")
        def row(n):
            return page.locator(f"[data-ingress-node='{n}']")
        def apply():
            confirm(page)
            expect(sheet.locator("#sheet-title")).to_contain_text("预览入站策略")
            snap("preview")
            confirm(page)
            page.locator("#ingress-queue").wait_for()
        def edit(n):
            button(page,"ingress-edit",n).click()
            return sheet.locator(f"[data-configure-host='{n}']")
        def mode(section,port,proto,policy):
            section.locator("label.field").filter(has_text=proto.upper()+" ").filter(has_text=":"+str(port)+" ").locator("select").select_option(policy)
        def action(n,op):
            button(page,"ingress-"+op,n).click()
            expect(sheet.locator("#sheet-title")).to_contain_text("预览入站策略")
            confirm(page)
            page.locator("#ingress-queue").wait_for()
        def settled(n,condition):
            expect(row(n)).to_contain_text(condition,timeout=26000)
        def data():
            return panel.api("plugins/ingress/status",target)["nodes"]
        allowed=[(n,src,30001,p,True) for n in ("a","b") for src in [1,3] for p in ["tcp","udp"]]
        filtered=[(n,src,30001,p,src==1) for n in ("a","b") for src in [1,3] for p in ["tcp","udp"]]
        try:
            check("baseline",allowed)
            vm.run("systemd-run --quiet --unit=lab-established /usr/bin/python3 /root/old.py; timeout 5 bash -c 'until test -s /run/old-ok; do sleep .2; done'")
            button(page,"plugin-market").click()
            button(page,"plugin-acquire",PLUGIN).click()
            button(page,"plugin-manage",PLUGIN+"/install").click()
            confirm(page)
            button(page,"plugin-permissions",PLUGIN).click()
            item=next(x for x in panel.api("plugins")["items"] if x["id"]==PLUGIN)
            target={k:item[k] for k in ["id","source","sha256"]}
            assert not data()
            for n in ["a","b"]:
                sheet.locator("[name=boundNode]").select_option(n)
                grant=button(page,"plugin-trust")
                expect(grant).to_have_text("授权此项")
                grant.click()
                confirm(page)
                expect(button(page,"plugin-trust")).to_have_text("撤销此项")
            button(page,"ingress-open").click()
            section=edit("a")
            section.locator("select").first.select_option("nft")
            sheet.locator("[name=regionArea]").select_option("all")
            sheet.locator("[name=ingressASN]").fill("AS15169")
            sheet.locator("[name=ingressAdd]").fill("198.18.1.0/24, 2001:db8:2::/64")
            sheet.locator("[name=ingressExclude]").fill("198.18.1.3/32, 2001:db8:2::3/128")
            second=sheet.locator("[data-configure-host=b]")
            second.locator('input[type=checkbox]').check()
            second.locator("select").first.select_option("iptables")
            for host in [section,second]:
                for proto in ["tcp","udp"]:mode(host,30001,proto,"filter")
            mode(section,30002,"tcp","deny")
            # Controller management port is locally protected even when an
            # administrator deliberately selected it in the local port list.
            mode(second,19443,"tcp","deny")
            snap("batch")
            apply()
            settled("a","已生效")
            settled("b","任务失败")
            snap("partial")
            check("partial-success-independent",filtered[:4]+allowed[4:]+[("a",1,30002,"tcp",False),("a",1,30002,"udp",True),("b",1,19443,"tcp",True)])
            assert int(vm.run("cat /run/old-ok",capture=True))>4
            second=edit("b")
            second.locator("select").first.select_option("iptables")
            sheet.locator("#ingress-provinces summary").click()
            sheet.locator("[name=province-GD]").check()
            sheet.locator("[name=ingressAdd]").fill("2001:db8:2::1/128")
            for proto in ["tcp","udp"]:mode(second,30001,proto,"filter")
            apply()
            settled("b","已生效")
            snap("two-nodes")
            page.set_viewport_size({"width":390,"height":844})
            snap("mobile")
            assert page.locator(".sheet-body").evaluate("el => el.scrollWidth<=el.clientWidth+1")
            page.set_viewport_size({"width":1440,"height":980})
            check("dual-stack-two-policies",filtered)
            initial=data()
            assert [r["active"]["backend"] for r in initial]==["nft","iptables"]
            assert initial[0]["active"]["mainland"] and initial[1]["active"]["provinces"]==["GD"]
            (path/"confirmed.json").write_text(json.dumps(initial,indent=2,ensure_ascii=False)+"\n")
            second=edit("b")
            mode(second,30001,"tcp","deny")
            apply()
            settled("b","已生效")
            check("changed-only-b",[("a",1,30001,"tcp",True),("b",1,30001,"tcp",False),("b",1,30001,"udp",True)])
            action("b","rollback")
            settled("b","已生效")
            check("rollback",filtered)
            if not opts.short:
                start=time.monotonic()
                vm.run("systemctl kill --signal=STOP lab-node-a; systemctl kill --signal=STOP lab-control")
                check("before-kernel-expiry",[("a",3,30001,"tcp",False),("b",3,30001,"tcp",False)],True)
                time.sleep(max(0,64-(time.monotonic()-start)))
                check("after-kernel-expiry-process-frozen",[("a",3,30001,"tcp",True)],True)
                check("after-lease-expiry-running",[("b",3,30001,"tcp",True),("b",3,30001,"udp",True)])
                vm.run("systemctl kill --signal=CONT lab-node-a; systemctl kill --signal=CONT lab-control")
                wait(lambda:all(v["online"] for v in panel.api("state")["nodes"]),timeout=70,why="reconnected")
                with page.expect_response(lambda response:response.url.endswith("/plugins/ingress/status")):
                    button(page,"ingress-refresh").click()
                page.wait_for_function("!document.body.classList.contains('busy')")
                snap("resumed")
            button(page,"back").click()
            sheet.wait_for(state="hidden")
            button(page,"plugin-manage",PLUGIN+"/uninstall").click()
            confirm(page)
            button(page,"plugin-manage",PLUGIN+"/install").wait_for()
            def cleaned():
                return not vm.run("for n in ingress-a ingress-b; do ip netns exec \"$n\" sh -c '(nft list tables; ipset list -n; iptables -S; ip6tables -S) | grep HXG || true'; done",capture=True).strip()
            wait(cleaned,timeout=65,interval=.8,why="plugin rules removed")
            vm.check()
            check("uninstalled",allowed)
            assert not errors,errors
            print("PASS confirmed receipts, rollback, cleanup and unrelated policies",flush=True)
        except Exception:
            snap("failure")
            for text in sheet.locator("#sheet-error:visible").all_text_contents():print("UI",text[:150])
            raise


if __name__=="__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bin",type=Path,default=OUT/"next")
    parser.add_argument("--out",type=Path,required=True)
    parser.add_argument("--short",action="store_true",help="Skip the 64-second expiry experiment")
    os.umask(0o077)
    journey(parser.parse_args())
