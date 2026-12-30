#!/usr/bin/env python3
"""U05/U06. Exercise two authenticated Nodes, real TCP/UDP, partial outages
and competing customers in one disposable network without a default route.
NAT and the fixed vendor destination are one-to-one local test bridges.
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
import os
from pathlib import Path
import secrets
from threading import Barrier

import test_selfservice_next as lab
from test_selfservice_next import docker, wait
from test_selfservice_egress import enroll
from test_selfservice_upgrade import BASE, NEW, completed, monitor, snapshot, stop, uid, usage, users

# Every port translation is fixed before startup and is local to the test.
BRIDGES = r"""
const fs=require('node:fs'), tcp=require('node:net'), udp=require('node:dgram'), end=process.argv[1]
if(!/^45\.244\.\d+\.3$/.test(end))throw Error()
let n=0
function started(){if(++n===6)fs.writeFileSync('/tmp/local-bridges','ready')}
for(const [addr,p,d,q] of [['127.0.0.2',20018,'127.0.0.2',20003],['127.0.0.3',20019,'127.0.0.3',20003],
                            ['127.0.0.7',22026,end,8443]]){
  tcp.createServer(c=>{
    const e=tcp.createConnection(q,d)
    c.on('error',()=>e.destroy());e.on('error',()=>c.destroy())
    c.pipe(e);e.pipe(c)
  }).listen(p,addr,started)
  const s=udp.createSocket('udp4')
  s.on('message',(b,r)=>{
    const dest=udp.createSocket('udp4')
    const timer=setTimeout(()=>dest.close(),3000)
    dest.on('error',()=>{clearTimeout(timer);dest.close()})
    dest.once('message',reply=>{clearTimeout(timer);s.send(reply,r.port,r.address);dest.close()})
    dest.send(b,q,d)
  })
  s.bind(p,addr,started)
}
"""


def run(args):
    proof = {"pass": False, "binary": hashlib.sha256(args.binary.read_bytes()).hexdigest(), "echoes": []}
    with lab.isolated(args) as (ctl, block, admin, client, _, _):
        docker('exec', '-d', ctl, 'node', '-e', BRIDGES, block+"3")
        wait(lambda: docker("exec", ctl, "sh", "-c", "test ! -f /tmp/local-bridges || echo ready"), "local bridge")
        def node(name, suffix, excluded, external):
            host = "127.0.0." + suffix
            return dict(id=name, name=name, address=host, bind=host, pool="20000-20029", excluded=excluded,
                        nat=[dict(port=20002, external=20031), dict(port=20003, external=external)])
        nodes = [node("entry-a","2",[20000],20018), node("entry-b","3",[20001],20019)]
        auth = dict(driver="native", protocol="both", meter=True, allow=["127.0.0.1"])
        vendor = dict(id="mapping", name="映射", endpoint="127.0.0.7:22026", target=block+"3:8443",
                      protocol="both", confirmed=True, sources=["entry-a"])
        catalog = dict(nodes=nodes, mappings=[vendor],
                       destinations=[dict(id="fixed", name="固定",target=vendor["target"])],
                       templates=[dict(id="both", name="两入口", paths=[dict(entry=n["id"]) for n in nodes], **auth),
                                  dict(id="merchant", name="映射模板", paths=[dict(entry="entry-a", mapping="mapping")], **auth)])
        review = admin("plans", dict(catalog=catalog, revision=admin("state")["revision"]))
        assert admin("plans/"+review["id"]+"/apply", {})["job"]["status"] == "succeeded"
        for n in nodes:
            enroll(ctl, admin, n["id"], False)
        def ready():
            return all(n["online"] for n in admin("state")["nodes"])
        wait(ready, "two authenticated Nodes")
        (alice, own, _), (bob, other, _) = users(admin, client)
        grant = dict(limit=5, first=20000, last=20029, destination_mode="custom", manual=True, auto=True,
                     templates=[dict(id="both", label="双入口")], protocols=["tcp", "udp", "both"],
                     address_mode="allow", addresses=[block+"3", block+"4"], target_ports="443,8443")
        for api in (own, other):
            admin("selfservice", snapshot(api, "grant", grant=grant))
        def ask(api, port=0, action="create", **fields):
            payload = dict(name="第一条" if api is own else "第二条", template=api(BASE)["grant"]["templates"][0]["id"],
                           source="manual", protocol="both", destination_mode="custom",
                           target_host=block+("3" if api is own else "4"), target_port=443, key=uid())
            payload.update(port=port, auto=not port, **fields)
            return snapshot(api, action, **payload)
        def echo(address, port, expected, protocols=("tcp","udp")):
            assert address in ("127.0.0.2","127.0.0.3")
            for proto in protocols:
                value = uid()+"0"*8
                reply = docker("exec", ctl, "node", "-e", lab.TRAFFIC.replace("127.0.0.1", address), str(port), proto, value)
                assert reply == expected + (":" if proto == "udp" else "::") + value, (proto, expected, reply[:24])
                proof["echoes"].append(dict(entry=address, port=port, protocol=proto, target=expected, matched=True))
        # The vendor alias stays fixed and is never shared with either customer.
        fixed_creds = dict(email="fixed@multi.test", password=secrets.token_urlsafe(24))
        admin("commerce/accounts", fixed_creds)
        fixed = client()
        fixed("portal/login", fixed_creds)
        fixed_grant = dict(limit=1, first=20000, last=20029, templates=[dict(id="merchant", label="中继")],
                           destinations=[dict(id="fixed", label="固定资源")])
        admin("selfservice", snapshot(fixed, "grant", grant=fixed_grant))
        merchant = fixed(BASE)["grant"]
        keep = snapshot(fixed, "create", name="固定映射", template=merchant["templates"][0]["id"],
                        destination=merchant["destinations"][0]["id"], port=20004, key=uid())
        keeper = fixed(BASE, keep)["id"]
        wait(lambda: completed(fixed), "merchant route online")
        assert vendor["target"] not in json.dumps(fixed(BASE)) and vendor["endpoint"] not in json.dumps(fixed(BASE))
        fixed(BASE, snapshot(fixed, "update", id=keeper, name="固定映射", template=keep["template"],
                             destination_mode="custom", target_host=block+"4", target_port=443, port=20004,
                             key=uid()), want=403)
        widened = dict(grant, templates=fixed_grant["templates"])
        admin("selfservice", snapshot(fixed, "grant", grant=widened), want=422)
        echo("127.0.0.2", 20004, "A:8443")
        print("PASS fixed vendor map denies reassignment and custom authorization, alias-only portal")
        for forbidden in (20000,20001,20002,20004,20018,20019):
            cmd = ask(own, forbidden)
            own(BASE, dict(cmd, preview=True), want=409)
            own(BASE, cmd, want=409)
        automatic = ask(own)
        preview = own(BASE, dict(automatic, preview=True))
        assert preview["port"] == 20003
        service = own(BASE, automatic)["id"]
        rule, = wait(lambda: completed(own), "multi-entry assignment")["rules"]
        endpoints = {"127.0.0.2:20018","127.0.0.3:20019"}
        assert rule["port"] == 20003 and set(rule["endpoints"]) == endpoints
        for host, port in (("127.0.0.2",20018),("127.0.0.3",20019)):
            echo(host, port, "A:443")
        baseline = wait(lambda: usage(admin, service) if usage(admin, service) >= 65536 else None, "two sets of bytes", 70)
        proof["nat"] = {"local": 20003, "visible": sorted(endpoints), "denied": [20000,20001,20002,20004,20018,20019],
                        "accounted": baseline}
        print("PASS common pool intersection with exclusions, held listener and translated endpoint authorization", baseline)
        # Both sessions get the same revision. Each uses its own TLS connection.
        first, second = ask(own, 20005), ask(other, 20005)
        for user, body in ((own, first), (other, second)):
            assert user(BASE, dict(body, preview=True))["port"] == 20005
        barrier = Barrier(2)
        def compete(user, body):
            barrier.wait(timeout=5)
            try:
                return user(BASE, body)["id"]
            except AssertionError as e:
                if not e.args or not isinstance(e.args[0],tuple) or e.args[0][:3] != (BASE,409,200):
                    raise
                return None
        with ThreadPoolExecutor(max_workers=2) as executor:
            futures = [executor.submit(compete, user, body) for user, body in ((own, first), (other, second))]
            result = [f.result() for f in futures]
        assert result.count(None) == 1
        winner, loser, winner_id = (own, other, result[0]) if result[0] else (other, own, result[1])
        wait(lambda: completed(winner), "winning assignment")
        loser(BASE, ask(loser, 20005), want=409)
        loser(BASE, snapshot(loser, "delete", id=winner_id, key=uid()), want=404)
        loser("portal/service-live", dict(services=[winner_id]), want=404)
        assert winner_id not in json.dumps(loser(BASE))
        assert not any(row["id"] == keeper for row in own(BASE)["rules"]+other(BASE)["rules"])
        for host in ("127.0.0.2","127.0.0.3"):
            echo(host, 20005, "A:443" if winner is own else "B:443")
        proof["competition"] = {"statuses": [200, 409], "foreign_delete": 404, "foreign_live": 404}
        print("PASS competing accounts, no cross-account service ID, control or live usage")
        # Ports can be shared only by non-overlapping protocols. A later
        # dual-protocol request must not dislodge either listener.
        udp = own(BASE, ask(own, 20006, protocol="udp"))["id"]
        wait(lambda: completed(own), "datagram-only listener")
        check = docker("exec", ctl, "node", "-e", """
          const c=require('node:net').createConnection(20006,'127.0.0.2')
          c.on('error',e=>{if(e.code==='ECONNREFUSED')console.log('closed')})
          c.on('connect',()=>process.exit(5))
        """)
        assert check == "closed"
        tcp = other(BASE, ask(other, 20006, protocol="tcp"))["id"]
        wait(lambda: completed(other), "TCP-only listener")
        clash = ask(own, 20006, action="update", id=udp)
        own(BASE, dict(clash, preview=True), want=409)
        own(BASE, clash, want=409)
        assert udp != tcp
        for host in ("127.0.0.2","127.0.0.3"):
            echo(host, 20006, "A:443", ("udp",))
            echo(host, 20006, "B:443", ("tcp",))
        proof["separate_protocols"] = {"port": 20006, "udp_only_then_tcp": True, "both_rejected": True}
        print("PASS UDP alone and TCP for a different account on the same tuple, dual-protocol conflict rejected atomically")
        # Create a real port conflict only at the second of the two Nodes.
        docker("exec", "-d", ctl, "node", "-e", """
          const fs=require('node:fs'), server=require('node:net').createServer(c=>c.destroy())
          server.listen(20008,'127.0.0.3',()=>fs.writeFileSync('/tmp/second-busy','ready'))
          setTimeout(()=>server.close(),60000)
        """)
        wait(lambda:docker("exec",ctl,"sh","-c","test ! -f /tmp/second-busy || echo ready"), "second busy")
        clash = ask(own, 20008)
        rejected = own(BASE, clash)
        assert rejected["status"] == "pending"
        wait(lambda: own(BASE)["status"] == "failed", "multi-entry denial rollback", 60)
        assert own(BASE, clash)["status"] == "failed"
        assert not [s for s in admin("state")["catalog"]["services"] if s["id"] == rejected["id"]]
        # The other endpoint must no longer accept traffic on the rolled back tuple.
        check = docker("exec", ctl, "node", "-e", """
          const c=require('node:net').createConnection(20008,'127.0.0.2')
          c.on('error',e=>{if(e.code==='ECONNREFUSED')console.log('closed')})
          c.on('connect',()=>process.exit(5))
        """)
        assert check == "closed"
        echo("127.0.0.2", 20018, "A:443")
        echo("127.0.0.3", 20019, "A:443")
        proof["partial_denial"] = {"one_port_occupied": True, "other_listener_gone": True, "retry_failed": True}
        print("PASS occupied port at second Node, rollback closes first and retains both previous endpoints")
        before = wait(lambda: monitor(own,service), "owner sample", 35)
        stop(ctl, NEW, "node", "/tmp/entry-b")
        def partial():
            row = next(r for r in own(BASE)["rules"] if r["id"] == service)
            if row["phase"] == "unknown" and row.get("endpoints") == ["127.0.0.2:20018"]:
                return row
        wait(partial, "only healthy endpoint remains", 65)
        echo("127.0.0.2", 20018, "A:443")
        update = ask(own, 20003, action="update", id=service)
        update["target_port"] = 8443
        own(BASE, update, want=409)
        assert partial()
        echo("127.0.0.2", 20018, "A:443")
        fingerprint = admin("state")["fingerprint"]
        docker("exec", "-d", ctl, NEW, "node", "--data", "/tmp/entry-b", "--id", "entry-b",
               "--controller", "https://127.0.0.1:9810", "--fingerprint", fingerprint)
        wait(ready, "persisted credentials and last valid assignment")
        def restored():
            row = next(r for r in own(BASE)["rules"] if r["id"] == service)
            return row["phase"] == "confirmed" and set(row["endpoints"]) == endpoints and row["target_port"] == 443
        wait(restored, "both published addresses recovered")
        echo("127.0.0.3", 20019, "A:443")
        change = ask(own, 20003, action="update", id=service)
        change["target_port"] = 8443
        assert own(BASE, change)["id"] == service
        wait(lambda: completed(own), "both updated")
        assert own(BASE, change)["id"] == service
        for host, port in (("127.0.0.2",20018),("127.0.0.3",20019)):
            echo(host, port, "A:8443")
        sample = wait(lambda: monitor(own, service), "fresh owner sample", 35)
        assert sample["at"] > before["at"]
        more = wait(lambda: usage(admin, service) if usage(admin,service) >= baseline+163840 else None, "recovered usage", 75)
        proof["recovered"] = {"offline_endpoints": 1, "offline_phase": "unknown", "modification_status": 409,
                               "online_endpoints": 2, "final_usage": more}
        print("PASS partial outage publishes healthy endpoint, rejects change and resumes monitoring after restart")
        assert admin("state")["catalog"]["mappings"][0]["target"] == vendor["target"]
        assert not admin("commerce/state")["ledger"]
        echo("127.0.0.2", 20004, "A:8443")
        proof["pass"] = True
        (args.work/"multiple-entries.json").write_text(json.dumps(proof, indent=2)+"\n")


if __name__ == "__main__":
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True, type=Path)
    parser.add_argument("--work", type=Path, default=lab.ROOT / "bin/next-release/self")
    options = parser.parse_args()
    options.work = options.work.resolve()
    options.work.mkdir(parents=True, exist_ok=True)
    run(options)
