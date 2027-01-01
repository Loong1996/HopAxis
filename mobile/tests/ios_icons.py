#!/usr/bin/env python3
"""Build an icon test bundle and create and delete an isolated iOS Simulator."""
import argparse
from contextlib import ExitStack
import http.server
import os
from pathlib import Path
import platform
import plistlib
import shutil
import ssl
import subprocess
import tempfile
import threading
import time
import uuid

SOURCE = Path(__file__).resolve().parents[1] / "ios"


def call(*cmd, timeout=140, **opts):
    return subprocess.run(cmd, timeout=timeout, check=True, text=True, **opts)


def sim(*cmd, **opts):
    return call("xcrun", "simctl", *cmd, **opts)


def bundle(root, app, identity):
    built = root / "IconProbe.app"
    shutil.copytree(app, built)
    (built / "HopAxis").unlink()
    info = plistlib.loads((built / "Info.plist").read_bytes())
    info.update(CFBundleIdentifier=identity, CFBundleExecutable="IconProbe", CFBundleName="IconProbe")
    scene = info["UIApplicationSceneManifest"]["UISceneConfigurations"]["UIWindowSceneSessionRoleApplication"][0]
    scene["UISceneDelegateClassName"] = "AxisIconTest.IconProbe"
    (built / "Info.plist").write_bytes(plistlib.dumps(info))
    sdk = call("xcrun","--sdk","iphonesimulator","--show-sdk-path", capture_output=True).stdout.strip()
    call("xcrun","--sdk","iphonesimulator","swiftc","-sdk",sdk,"-target",
         platform.machine()+"-apple-ios15.4-simulator","-module-name","AxisIconTest","-module-cache-path",
         root/"modules",SOURCE/"App.swift",SOURCE/"Controller.swift",SOURCE/"Mobile.swift",
         Path(__file__).with_suffix(".swift"),"-o",built/"IconProbe")
    return built


def tls(root):
    def openssl(*cmd):
        call("openssl",*cmd,cwd=root,capture_output=True)
    pair = ["-newkey","ec","-pkeyopt","ec_paramgen_curve:prime256v1","-nodes"]
    openssl("req","-x509",*pair,"-days","1","-subj","/CN=Icon Simulator CA","-keyout","root.key",
            "-out","root.pem","-addext","basicConstraints=critical,CA:TRUE","-addext","keyUsage=critical,keyCertSign")
    openssl("x509","-in","root.pem","-outform","DER","-out","root.cer")
    (root/"cert.ext").write_text("subjectAltName=IP:127.0.0.1\nextendedKeyUsage=serverAuth\nkeyUsage=digitalSignature\nbasicConstraints=critical,CA:FALSE\n")
    openssl("req","-new",*pair,"-subj","/CN=localhost","-keyout","site.key","-out","site.csr")
    openssl("x509","-req","-in","site.csr","-CA","root.pem","-CAkey","root.key","-CAcreateserial",
            "-days","1","-extfile","cert.ext","-out","site.pem")
    config = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    config.load_cert_chain(root/"site.pem",root/"site.key")
    return config


class Site(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path != "/admin":
            self.send_error(404)
            return
        if "HopAxisMobile/1" not in self.headers.get("User-Agent", "").split():
            self.send_error(403)
            return
        self.server.console_requests += 1
        html = ('<!doctype html><html data-dark="'+self.server.dark+'" data-brand-color="'+self.server.color+
                '" style="--custom-light:#123456"><body>HopAxis · Theme '+self.server.color+"</body></html>").encode()
        self.send_response(200)
        self.send_header("Content-Type","text/html; charset=utf-8")
        self.send_header("Content-Length",str(len(html)))
        self.send_header("Cache-Control","no-store")
        self.end_headers()
        self.wfile.write(html)

    def log_message(self,*_):
        pass


def main():
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--app",type=Path,required=True)
    p.add_argument("--runtime",choices=["17-4","27-2"],default="27-2")
    p.add_argument("--ipad",action="store_true")
    p.add_argument("--artifacts",type=Path)
    args=p.parse_args()
    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix="hopaxis-icon-") as tmp, ExitStack() as stack:
        root=Path(tmp)
        identity="io.hopaxis.test.icons."+uuid.uuid4().hex
        app=bundle(root,args.app,identity)
        secure=tls(root)
        def serve(color,dark):
            site=stack.enter_context(http.server.ThreadingHTTPServer(("127.0.0.1",0),Site))
            site.socket=secure.wrap_socket(site.socket,server_side=True)
            site.color,site.dark=color,dark
            site.console_requests=0
            threading.Thread(target=site.serve_forever,daemon=True).start()
            stack.callback(site.shutdown)
            return site,"https://127.0.0.1:"+str(site.server_port)
        first,a=serve("teal","true")
        second,b=serve("violet","false")
        hw=("iPad-A16" if args.ipad else "iPhone-16") if args.runtime=="27-2" else ("iPad-10th-generation" if args.ipad else "iPhone-15")
        identifier=sim("create","HopAxis-Icons-"+uuid.uuid4().hex[:8],"com.apple.CoreSimulator.SimDeviceType."+hw,
                       "com.apple.CoreSimulator.SimRuntime.iOS-"+args.runtime,capture_output=True)
        device=str(uuid.UUID(identifier.stdout.strip())).upper()
        print("Temporary simulator",hw,args.runtime,device,flush=True)
        try:
            sim("bootstatus",device,"-b",stdout=subprocess.DEVNULL,timeout=240)
            sim("keychain",device,"add-root-cert",root/"root.cer")
            sim("install",device,app)
            def test(mode,hint,previous=None,expect_alert=False):
                env=dict(os.environ,SIMCTL_CHILD_HOPAXIS_ICON_A=a,SIMCTL_CHILD_HOPAXIS_ICON_B=b,
                         SIMCTL_CHILD_HOPAXIS_ICON_MODE=mode,SIMCTL_CHILD_HOPAXIS_ICON_EXPECTED=hint)
                if previous:
                    env["SIMCTL_CHILD_HOPAXIS_ICON_PREVIOUS"]=previous
                if expect_alert:
                    # UIKit can suspend the app while its informational icon
                    # alert is visible. Capture that state, then test the new
                    # system icon on a separate launch of the same install.
                    sim("launch","--terminate-running-process",device,identity,env=env,capture_output=True)
                    if mode=="foreground":
                        # Launch an unmodified system screen, then reactivate
                        # the same scene. No user or simulator setting changes.
                        time.sleep(5)
                        sim("launch",device,"com.apple.Preferences",capture_output=True)
                        time.sleep(2)
                        sim("launch",device,identity,env=env,capture_output=True)
                    time.sleep(12)
                    if args.artifacts:
                        args.artifacts.mkdir(parents=True,exist_ok=True)
                        sim("io",device,"screenshot",args.artifacts/(mode+"-alert.png"),capture_output=True)
                    return
                with subprocess.Popen(["xcrun","simctl","launch","--console","--terminate-running-process",device,identity],
                        env=env,stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True) as p:
                    try:
                        if args.artifacts:
                            args.artifacts.mkdir(parents=True,exist_ok=True)
                            time.sleep(3.8)
                            sim("io",device,"screenshot",args.artifacts/(mode+".png"),capture_output=True)
                        output,_=p.communicate(timeout=26)
                    except subprocess.TimeoutExpired:
                        if args.artifacts:
                            sim("io",device,"screenshot",args.artifacts/(mode+"-timeout.png"),capture_output=True)
                        p.kill()
                        output,_=p.communicate()
                        print("Timeout",output[-1200:],flush=True)
                        raise
                text="\n".join(x for x in output.splitlines() if x.startswith(("PASS ","UNSUPPORTED ","FAIL ")))
                print(text or output[-1400:],flush=True)
                if "PASS " not in text:
                    raise AssertionError(mode)
            test("first","dark/teal",expect_alert=True)
            test("restart","dark/teal","TideNight")
            test("switch","light/violet","TideNight",True)
            test("switched","light/violet","Iris")
            test("foreground","dark/blue","Iris",True)
            second.color="custom"
            test("unknown","light/#123456","GlacierNight")
            second.shutdown()
            second.server_close()
            test("offline","","GlacierNight")
            test("off","dark/teal","GlacierNight")
            assert first.console_requests and second.console_requests
            print("PASS Native console product on both authorized roots",flush=True)
        finally:
            try:
                sim("shutdown",device,timeout=80)
            finally:
                sim("delete",device)
                print("Deleted temporary simulator",device,flush=True)


if __name__=="__main__":
    main()
