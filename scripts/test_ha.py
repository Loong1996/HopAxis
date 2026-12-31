"""Isolated active/standby controllers. Uses only newly created Docker databases."""
import argparse
from contextlib import ExitStack, contextmanager
import json
import os
from pathlib import Path
import secrets
import select
import socket
import socketserver
import subprocess
import tempfile
import threading
import time

from playwright.sync_api import sync_playwright, expect
from isolated_next import Lab, LOOP, eventually, port, roundtrip
from test_ui import launch, running


def docker(*args, extra=None, allow_failure=False):
    p = subprocess.run(["docker", *args], env={**os.environ, **(extra or {})}, capture_output=True,
                       text=True, timeout=40)
    if p.returncode:
        if allow_failure:
            return None
        raise AssertionError("local Docker operation failed: "+args[0])
    return p.stdout.strip()


class Database:
    def __init__(self, engine):
        self.mysql = engine == "mysql"
        self.engine = engine
        self.secret = secrets.token_hex(18)

    def execute(self, sql, warmup=False):
        if self.mysql:
            return docker("exec", "-e", "MYSQL_PWD", self.cid, "mysql", "-h127.0.0.1", "-uroot",
                          "-BN", "hopaxis_ha", "-e", sql, extra={"MYSQL_PWD":self.secret}, allow_failure=warmup)
        return docker("exec", self.cid, "psql", "-U", "postgres", "-h", "127.0.0.1", "-d", "hopaxis_ha",
                      "-qAtc", sql, allow_failure=warmup)

    def kill_writer(self):
        if self.mysql:
            writer = self.execute("SELECT IS_USED_LOCK(CONCAT('hopaxis:',LEFT(SHA2(DATABASE(),256),48)))")
            assert writer.isdigit()
            self.execute("KILL CONNECTION " + writer)
        else:
            result = self.execute("SELECT pg_terminate_backend(pid) FROM pg_locks WHERE "
                                  "locktype='advisory' AND classid=1213157441 AND objid=1481200385 AND granted")
            assert result=="t", result

    @contextmanager
    def start(self, root):
        password = "MYSQL_ROOT_PASSWORD" if self.mysql else "POSTGRES_PASSWORD"
        env = {password:self.secret}
        image, target, database = ("mysql:8.4", "3306", "MYSQL_DATABASE") if self.mysql else (
            "postgres:17-alpine", "5432", "POSTGRES_DB")
        self.cid = docker("run", "-d", "--rm", "--pull=never", "-p", LOOP+"::"+target, "-e",
                          password, "-e", database+"=hopaxis_ha", image, extra=env)
        try:
            listener = docker("port", self.cid, target+"/tcp")
            assert listener.startswith(LOOP+":")
            eventually(lambda: self.execute("SELECT 1", True)=="1", self.engine+" local database", 75)
            file = root/"private.dsn"
            with file.open("x") as f:
                os.fchmod(f.fileno(), 0o600)
                if self.mysql:
                    f.write(f"root:{self.secret}@tcp({listener})/hopaxis_ha?timeout=3s&readTimeout=20s&writeTimeout=20s")
                else:
                    f.write(f"postgres://postgres:{self.secret}@{listener}/hopaxis_ha?sslmode=disable&connect_timeout=3")
            yield {"HOPAXIS_DB_DSN_FILE":str(file), "HOPAXIS_DB_DRIVER":self.engine, "HOPAXIS_MIRROR_ONLY":"1"}
        finally:
            docker("rm", "-vf", self.cid)


class Endpoint(socketserver.ThreadingTCPServer):
    """Stable, loopback TCP endpoint. Never terminate the Node's TLS session."""
    allow_reuse_address = True
    daemon_threads = True


class Relay(socketserver.BaseRequestHandler):
    def handle(self):
        for addr in self.server.origins:
            try:
                target = socket.create_connection(addr, timeout=1)
            except OSError:
                continue
            with target:
                target.settimeout(6)
                streams = [target, self.request]
                try:
                    while True:
                        for source in select.select(streams, [], [], 30)[0]:
                            data = source.recv(65536)
                            if not data:
                                return
                            streams[streams.index(source)^1].sendall(data)
                except OSError:
                    return


def role(folder):
    try:
        return json.loads((folder/"controller-ha.json").read_bytes())["role"]
    except FileNotFoundError:
        return None


def accepting(address):
    try:
        with socket.create_connection(address, timeout=.25):
            return True
    except OSError:
        return False


def member(lab, root, i, pin, env, addr):
    return lab.enter_context(running(lab.binary, ["controller", "--data", root/i, "--listen",
        LOOP+":"+str(addr[1]), "--ha-id", i, "--ha-pin", pin], **env))


def linux_controllers(linux, db, origin, pin):
    # No Docker socket, external port, host data directory or privileged
    # capability is visible to these controllers. Only the test executable
    # is mounted. Loopback refers to the disposable database namespace.
    dsn = (f"root:{db.secret}@tcp(127.0.0.1:3306)/hopaxis_ha?timeout=3s" if db.mysql else
           f"postgres://postgres:{db.secret}@127.0.0.1:5432/hopaxis_ha?sslmode=disable&connect_timeout=3")
    def observed(cid, wanted):
        raw=docker("exec",cid,"/hopaxis","ha-status","--data","/tmp/ha",allow_failure=True)
        return bool(raw) and json.loads(raw)["role"]==wanted
    with ExitStack() as containers:
        def start(name,listen):
            cmd='umask 077; echo "$FIXTURE_DSN" >/tmp/ha.dsn; unset FIXTURE_DSN; exec /hopaxis controller --data /tmp/ha --listen 127.0.0.1:'+str(listen)
            cid=docker("run","--pull=never","--read-only","--tmpfs","/tmp:rw,nosuid,noexec,size=96m,mode=1777",
                 "--user","65532:65532","--cap-drop","ALL","--security-opt","no-new-privileges:true",
                 "--network","container:"+db.cid,"--mount","type=bind,src="+str(linux.resolve())+",dst=/hopaxis,readonly",
                 "-e","HOPAXIS_DB_DSN_FILE=/tmp/ha.dsn","-e","HOPAXIS_DB_DRIVER="+db.engine,
                 "-e","HOPAXIS_ADVERTISE="+origin,"-e","HOPAXIS_HA_ID="+name,"-e","HOPAXIS_HA_PIN="+pin,
                 "-e","HOPAXIS_MIRROR_ONLY=1","-e","FIXTURE_DSN","-d","alpine:3.24","sh","-ec",cmd,
                 extra={"FIXTURE_DSN":dsn})
            containers.callback(docker,"rm","-fv",cid)
            return cid
        first=start("docker-a",19811)
        eventually(lambda:observed(first,"active"),"Linux primary")
        second=start("docker-b",19812)
        eventually(lambda:observed(second,"standby"),"Linux standby")
        start_time=time.monotonic()
        docker("kill",first)
        eventually(lambda:observed(second,"active"),"Linux standby took over")
        result=docker("exec",second,"wget","--no-check-certificate","-q","-O-","https://127.0.0.1:19812/healthz")
        print(db.engine,"Linux Docker active / standby / failover / health passed",round(time.monotonic()-start_time,3))


def exercise(lab, root, db, env, endpoint, linux):
    lab.commit({"nodes":[dict(id="entry", address=LOOP, bind=LOOP, pool="23001-45000")]})
    health = lab.call("database/health")
    assert health["health"]["code"]=="ok" and health["driver"]==db.engine
    ha = health["ha"]
    pin = ha["pin"]
    assert not ha["active"] and len(pin)==64
    # A wrong identity must not be reported as a healthy standby.
    bad = member(lab, root, "bad", "0"*64, env, (LOOP,port()))
    assert bad.wait(15)!=0
    assert not (root/"bad"/"controller.db.external").exists()
    lab.controller.terminate()
    lab.controller.wait(15)
    if linux:
        linux_controllers(linux, db, env["HOPAXIS_ADVERTISE"], pin)
    a, b = endpoint.origins
    first = member(lab, root, "alpha", pin, env, a)
    eventually(lambda: role(root/"alpha")=="active" and accepting(a), "first primary")
    second = member(lab, root, "beta", pin, env, b)
    eventually(lambda: role(root/"beta")=="standby", "standby")
    assert second.poll() is None and not accepting(b)
    lab.origin = env["HOPAXIS_ADVERTISE"]
    lab.api = lab.origin+"/api/v2/"
    lab.call("login", {"password":lab.secret})
    info = lab.call("database/health")
    assert info["ha"]["member"]=="alpha" and info["ha"]["checked"] > 0
    lab.call("database/test", {"action":"copy","target":"sqlite"}, 409)
    lab.call("database/test", {"action":"restore"}, 409)
    lab.call("handoff/pair", {}, 409)
    lab.call("panel/preview", {}, 409)
    lab.visit("database")
    expect(lab.loc("#database-ha")).to_contain_text("alpha")
    expect(lab.loc('[data-do="database-action"][data-id="copy"]')).to_be_disabled()
    expect(lab.loc('[data-do="database-action"][data-id="export"]')).to_be_enabled()
    lab.loc("#database-ha summary").click()
    lab.page.set_viewport_size(dict(width=360, height=780))
    assert lab.loc("body").evaluate("e=>e.scrollWidth-e.clientWidth")<=2
    lab.shot("ha-"+db.engine)
    lab.page.goto("about:blank")
    lab.node("entry")
    lab.ready("continuity-v1")
    p = port()
    cat = dict(nodes=[dict(id="entry",address=LOOP,bind=LOOP,pool=str(p))],
               templates=[dict(id="via",name="HA",driver="native",protocol="both",paths=[dict(entry="entry")],meter=True,allow=[LOOP])],
               services=[dict(id="line",name="连续连接",template_id="via",port=p,target=lab.echo())])
    final = lab.commit(cat)
    with socket.create_connection((LOOP,p),timeout=3) as connection:
        def check_echo():
            connection.sendall(b"original")
            assert connection.recv(8)==b"original"
        check_echo()
        start = time.monotonic()
        first.kill()
        first.wait(10)
        check_echo()
        eventually(lambda: accepting(b) and role(root/"beta")=="active", "second primary")
        switched = round(time.monotonic()-start,3)
        check_echo()
        assert not accepting(a)
        lab.call("login", {"password":lab.secret})
        health2 = lab.call("database/health")
        assert health2["ha"]["member"]=="beta" and health2["ha"]["pin"]==pin
        assert health["fingerprint"]==health2["fingerprint"]
        assert lab.call()["revision"]==final["revision"]
        lab.ready("continuity-v1")
        first = member(lab, root, "alpha", pin, env, a)
        eventually(lambda: role(root/"alpha")=="standby", "recovered standby")
        assert not accepting(a) and accepting(b)
        # Interrupt only the fixture's locked physical session, leave the
        # controller process alive. Old workers may never reconnect in place.
        start = time.monotonic()
        db.kill_writer()
        check_echo()
        eventually(lambda: not accepting(b) and role(root/"beta") in ("fenced","standby"),"writer fenced")
        eventually(lambda: accepting(a) and role(root/"alpha")=="active","re-election")
        session_s = round(time.monotonic()-start,3)
        eventually(lambda: role(root/"beta")=="standby" and not accepting(b), "old primary stepped down")
        assert first.poll() is None and second.poll() is None
        check_echo()
        lab.call("login", {"password":lab.secret})
        lab.ready("continuity-v1")
        health3 = lab.call("database/health")
        assert health3["ha"]["member"]=="alpha" and health3["ha"]["pin"]==pin
    roundtrip((LOOP,p),socket.SOCK_DGRAM,1234)
    expected=2*(5*8+1234)
    def usage():
        return sum(x["rx"]+x["tx"] for x in lab.call()["usage"] or [] if x["role"]=="entry")
    eventually(lambda:usage()==expected, "no lost or double-billed bytes", 45)
    for key, state in (("alpha","active"),("beta","standby")):
        raw = subprocess.check_output([lab.binary,"ha-status","--data",root/key])
        assert db.secret.encode() not in raw and json.loads(raw)["role"]==state
    lab.evidence("ha-"+db.engine, dict(engine=db.engine,process_failover_s=switched,
        session_failover_s=session_s,bytes=usage(),writer="alpha",standby="beta"))


def main():
    parser=argparse.ArgumentParser()
    parser.add_argument("--binary",type=Path,default=Path("bin/hopaxis"))
    parser.add_argument("--linux-binary",type=Path, help="Also run two Linux containers on the local Docker architecture")
    parser.add_argument("--browser",choices=("chromium","webkit"),default="chromium")
    parser.add_argument("--db",choices=("mysql","postgres","both"),default="both")
    parser.add_argument("--out",type=Path)
    args=parser.parse_args()
    assert docker("context","inspect","--format","{{.Endpoints.docker.Host}}").startswith("unix://"),"local Docker required"
    assert not os.environ.get("DOCKER_HOST") or os.environ["DOCKER_HOST"].startswith("unix://")
    with sync_playwright() as pw, ExitStack() as stack:
        browser=launch(pw,args.browser)
        stack.callback(browser.close)
        for engine in (("postgres","mysql") if args.db=="both" else (args.db,)):
            with ExitStack() as fixtures:
                root=Path(fixtures.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-ha-")))
                db=Database(engine)
                env=fixtures.enter_context(db.start(root))
                proxy=fixtures.enter_context(Endpoint((LOOP,0),Relay))
                env["HOPAXIS_ADVERTISE"]="https://"+LOOP+":"+str(proxy.server_address[1])
                proxy.origins=[(LOOP,port()),(LOOP,port())]
                assert len(set(proxy.origins))==2
                threading.Thread(target=proxy.serve_forever,daemon=True).start()
                fixtures.callback(proxy.shutdown)
                # Verify that an HA instance cannot initialize a blank primary.
                with running(args.binary.resolve(),["controller","--data",root/"blank","--ha-id","blank",
                     "--ha-pin","0"*64,"--listen",LOOP+":0"],**env) as blank:
                    assert blank.wait(20)!=0
                schema="DATABASE()" if db.mysql else "'public'"
                assert db.execute("SELECT count(*) FROM information_schema.tables WHERE table_schema="+schema)=="0"
                with Lab(browser,args.binary.resolve(),args.browser,args.out,env) as lab:
                    exercise(lab,root,db,env,proxy,args.linux_binary)
                    assert not lab.errors,lab.errors


if __name__=="__main__":
    main()
