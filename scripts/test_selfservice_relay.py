#!/usr/bin/env python3
"""U06. An active self-service address must not become a management relay.

Everything, including the fixed NAT translation, lives in an isolated Docker
network with no default route. The relay never sees a customer's target.
"""
import hashlib
import json
import secrets
from playwright.sync_api import expect
from test_health_probes import browsers, click, submit, parse_options
import test_selfservice_next as lab
from test_selfservice_upgrade import BASE, completed, snapshot, uid, users

# A fixed mapping, never a caller-selectable destination.
ALIAS = r"""
const [local,front]=process.argv.slice(1), net=require('node:net')
if(!/^45\.244\.\d+\.3$/.test(local)||front!==local.slice(0,-1)+'2')throw Error()
net.createServer(s=>{
 const target=net.createConnection(19181,front)
 target.on('error',()=>s.destroy());s.on('error',()=>target.destroy())
 s.pipe(target);target.pipe(s)
}).listen(19181,local)
"""
# Success means that a connection was rejected or closed with no replies.
NO_RESPONSE = r"""
const c=require('node:net').createConnection(+process.argv[1],'127.0.0.1',()=>{
 const b=Buffer.alloc(32768);b.write('CHECK:0123456789abcdef0123456789abcdef');c.write(b)
})
function blocked(){console.log('blocked');process.exit(0)}
setTimeout(()=>process.exit(4),6000)
c.on('data',()=>process.exit(3));c.on('error',blocked);c.on('end',blocked)
"""


def run(args):
    proof = {"pass":False, "browser":args.browser, "binary":hashlib.sha256(args.binary.read_bytes()).hexdigest(),
             "echoes":[], "refused":[]}
    args.internal_names = True
    args.capture = "relay-self-"
    with lab.isolated(args) as (ctl, block, admin, client, port, password):
        origin = f"https://127.0.0.1:{port}"
        alias, front, independent = block+"3", block+"2", block+"4"
        relay_endpoint = f"https://{alias}:19181"
        catalog = dict(nodes=[dict(id="front",name="前置",address="127.0.0.1",bind="127.0.0.1",pool="20001-20099"),
                              dict(id="ix",name="IX",address="127.0.0.2",bind="127.0.0.2",pool="20201-20299")],
                       templates=[dict(id="incoming",name="Forward",driver="native",protocol="tcp",
                                       meter=True,allow=["127.0.0.1"],paths=[dict(entry="front")])])
        first = admin("plans", dict(catalog=catalog, revision=admin("state")["revision"]))
        assert admin("plans/"+first["id"]+"/apply", {})["job"]["status"] == "succeeded"

        def enroll(node, endpoint):
            data = admin("nodes/"+node+"/enroll", {})
            file = "/tmp/"+node+".credential"
            lab.docker("exec","-i",ctl,"sh","-c","umask 077; cat > "+file,stdin=data["token"].encode())
            flags = ["--allow-management-relays"] if node == "front" else []
            lab.docker("exec","-d",ctl,"/fixture/hopaxis","node","--data","/tmp/"+node,"--id",node,
                       "--controller",endpoint,"--fingerprint",data["fingerprint"],"--token-file",file,*flags)
            lab.wait(lambda: any(n["id"]==node and n["online"] for n in admin("state")["nodes"]),
                     node+" authenticated",50)

        enroll("front", "https://127.0.0.1:9810")
        lab.docker("exec","-d",args.echo_a,"node","-e",ALIAS,alias,front)
        (alice, own, _), (bob, other, _) = users(admin, client)
        for api, allowed in ((own,[alias,independent]),(other,[independent])):
            grant = dict(first=20001,last=20099,limit=5,templates=[dict(id="incoming",label="授权入口")],
                         manual=True,protocols=["tcp"],destination_mode="custom",address_mode="allow",
                         addresses=allowed,domains=["customer.test"],target_ports="443,8443",max_targets=3)
            admin("selfservice",snapshot(api,"grant",grant=grant))

        def create(api, port, host, backup=None):
            fields = dict(name="受控服务 "+str(port), template=api(BASE)["grant"]["templates"][0]["id"],
                          source="manual",protocol="tcp",port=port)
            if backup:
                fields.update(destination_mode="multi",targets=dict(version=1,strategy="failover",
                              items=[dict(host=host,port=443),dict(host=backup,port=443)]))
            else:
                fields.update(destination_mode="custom",target_host=host,target_port=443)
            request = snapshot(api,"create",key=uid(),**fields)
            rule = api(BASE,request)["id"]
            lab.wait(lambda:completed(api),"customer route confirmed")
            return rule

        def change(api, op, rule):
            request = snapshot(api,op,key=uid(),id=rule)
            assert api(BASE,request)["id"] == rule
            lab.wait(lambda:completed(api),op+" confirmed")

        def echo(port, expected):
            proof["echoes"].append(lab.echo(ctl,port,"tcp",expected))
        always = create(other,20004,"b.customer.test")
        literal = create(own,20001,alias)
        pool = create(own,20002,independent,alias)
        hostname = create(own,20003,"a.customer.test")
        echo(20001,"A:443")
        echo(20002,"B:443")
        echo(20003,"A:443")
        echo(20004,"B:443")
        print("PASS initial primary, alternate, DNS and independent account",flush=True)

        def route():
            return dict(action="create",review=admin("management-relays")["review"],
                        route=dict(node="ix",front="front",mode="listen",source=alias,
                                   listen=front+":19181",endpoint=relay_endpoint))
        def deny(kind):
            failure = admin("management-relays/preview", route(),want=409)
            assert "自助目标" in failure["error"] and alias not in failure["error"] and alice not in failure["error"]
            proof["refused"].append(kind)

        deny("literal")
        change(own,"stop",literal)
        deny("alternate")
        change(own,"stop",pool)
        deny("permitted DNS answer")
        with browsers(args,origin,password) as (panel,_,picture):
            panel.evaluate("localStorage.setItem('hopaxis-language','en')")
            panel.goto(origin+"/admin#management-relays",wait_until="networkidle")
            panel.reload(wait_until="networkidle")
            click(panel,"relay-create")
            modal = panel.locator("#sheet")
            for field, value in (("relayNode","ix"),("relayFront","front")):
                modal.locator(f"[name={field}]").select_option(value)
            for field, value in (("relayListen",front+":19181"),("relaySource",alias),("relayEndpoint",relay_endpoint)):
                modal.locator(f"[name={field}]").fill(value)
            modal.locator("[type=submit]").click()
            expect(modal.locator("#sheet-error")).to_contain_text("conflicts with an active or pending customer destination")
            picture(panel,"refused")
            change(own,"stop",hostname)
            echo(20004,"B:443")
            click(panel,"close")
            click(panel,"relay-create")
            for field, value in (("relayNode","ix"),("relayFront","front")):
                modal.locator(f"[name={field}]").select_option(value)
            for field, value in (("relayListen",front+":19181"),("relaySource",alias),("relayEndpoint",relay_endpoint)):
                modal.locator(f"[name={field}]").fill(value)
            modal.locator("[type=submit]").click()
            modal.locator("[name=confirm]").check()
            submit(panel)
            lab.wait(lambda:admin("management-relays")["routes"][0]["ready"],"relay endpoint ready",55)
            enroll("ix",relay_endpoint)
            def confirmed():
                view=admin("management-relays")
                path=next(v for v in view["paths"] if v["node"]=="ix")
                return path.get("active")==view["routes"][0]["id"]
            lab.wait(confirmed,"IX endpoint pin and mTLS",65)
            proof["ix_connected"] = True
            print("PASS protected management alias, approval after stop, real IX enrollment over the fixed bridge")
            own(BASE,snapshot(own,"start",id=literal,key=uid()),want=409)
            own(BASE,snapshot(own,"start",id=pool,key=uid()),want=409)
            change(own,"start",hostname)
            assert lab.docker("exec",ctl,"node","-e",NO_RESPONSE,"20003") == "blocked"
            # The authorized echo process is still healthy, ruling out a
            # fixture shutdown as the cause of the blocked egress.
            marker=secrets.token_hex(16)
            direct=lab.docker("exec",ctl,"node","-e",lab.TRAFFIC.replace("127.0.0.1",alias),"443","tcp",marker)
            assert direct=="A:443::"+marker
            echo(20004,"B:443")
            assert other(BASE)["rules"][0]["id"] == always
            assert confirmed()
            panel.reload(wait_until="networkidle")
            picture(panel,"active")
            proof.update(pass_dns_egress=True, no_alias_disclosure=True, other_unchanged=True)
            print("PASS restored hostname blocked at egress, literal and pool refused, independent customer unchanged")
            proof["pass"]=True
        (args.work/(args.capture+args.browser)/"results.json").write_text(json.dumps(proof,indent=2)+"\n")


if __name__=="__main__":
    run(parse_options())
