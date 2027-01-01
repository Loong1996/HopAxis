#!/usr/bin/env python3
"""Offline WebKit onboarding regression. All browser requests are intercepted."""
import hashlib
from pathlib import Path
import re
import shlex
import shutil
import subprocess
import tempfile
import unittest
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

ASSETS = Path(__file__).resolve().parents[1] / "internal/dashboard/assets"
ORIGIN = "https://127.0.0.1:19443"
TOKEN = "SYNTHETICFAKETOKENFORTEST"
VERSION = "v2.2.0"
JOIN = b"test-only dummy installer\n"
SUMS = (hashlib.sha256(JOIN).hexdigest() + "  join-node.sh\n").encode()
DIGEST = hashlib.sha256(SUMS).hexdigest()
PAGE = """<!doctype html><html><head><meta charset="utf-8"><link rel="stylesheet" href="/style.css"><link rel="stylesheet" href="/install-wizard.css"></head><body><dialog id="sheet"></dialog><div id="toast"></div>
<script type=module>
import './renderer.js'
import {ui} from './state.js'
import {enroll,revoke} from './onboarding.js'
import {close, guarded} from './sheet.js'
ui.refresh=async()=>{}
ui.state={revision:1,version:'v2.2.0',controller:'https://127.0.0.1:19443',catalog:{nodes:[{id:'a',name:'临时节点',address:'192.0.2.1'}]},plan:{listeners:[]}}
window.demo={enroll,close,revoke}
document.addEventListener('click',ev=>{
 let e=ev.target.closest('[data-do]')
 if(!e)return
 if(e.dataset.do==='revoke') guarded(()=>revoke(e.dataset.id))
 if(e.dataset.do==='close') close()
})
</script></body></html>"""


class TestOnboarding(unittest.TestCase):
    def setUp(self):
        self.phase = "new"
        self.relays = []
        self.trace = ""
        self.reported = VERSION
        self.calls = []
        self.serial = 0
        self.errors = []
        self.installers = ["install.sh", "load-image.sh"]
        self.origin = ORIGIN
        self.settings = dict(allow_official=True)
        pw = sync_playwright().start()
        self.addCleanup(pw.stop)
        browser = pw.webkit.launch(headless=True)
        self.addCleanup(browser.close)
        pg = self.pg = browser.new_page(viewport={"width": 390, "height": 844})
        pg.route("**/*", self.route)
        pg.on("pageerror", lambda e: self.errors.append(str(e)))
        pg.set_default_timeout(6000)
        pg.goto(ORIGIN + "/", wait_until="domcontentloaded", timeout=20000)
        pg.wait_for_function("window.demo")

    def route(self, route):
        req = route.request
        url = urlsplit(req.url)
        self.assertEqual(url.netloc, urlsplit(self.origin).netloc)
        self.assertNotIn(TOKEN, req.url + (req.post_data or ""))
        if url.path == "/":
            return route.fulfill(body=PAGE, content_type="text/html")
        if url.path == "/api/v2/installation-config":
            return route.fulfill(json={"program":(ASSETS.parents[1]/"bootstrap/launch.sh").read_text(),
                                       "trace": self.trace, "relays": self.relays, "issued":1705000000})
        if url.path == "/api/v2/node-packages":
            return route.fulfill(json=dict(settings=self.settings,capabilities=dict(official=True),sources=[],
                releases=[dict(version=VERSION,kind="local",mirror_scripts=self.installers,digest=DIGEST,
                    native=["arm64"],drivers=["arm64"],docker=["arm64"],mirrors=[ORIGIN+"/releases"],
                    files={"join-node.sh":hashlib.sha256(JOIN).hexdigest()})]))
        if url.path == "/api/v2/releases":
            return route.fulfill(json=[dict(version=VERSION, mirror_scripts=self.installers,
                                            digest=DIGEST, files={"join-node.sh": hashlib.sha256(JOIN).hexdigest()})])
        if url.path == "/api/v2/onboarding/a":
            secret = {}
            if req.method == "POST":
                data = req.post_data_json
                self.assertEqual(data["review"], str(self.serial))
                self.serial += 1
                self.calls.append(data)
                if data["action"] == "revoke":
                    self.phase = "revoked"
                else:
                    self.phase = "pending"
                    secret["token"] = TOKEN
            enrolled = self.phase in ("registered", "online")
            return route.fulfill(json=dict(phase=self.phase, review=str(self.serial), catalog=1, id="a",
                                           online=self.phase == "online", node_key="b"*64 if enrolled else "",
                                           version=self.reported, fingerprint="a"*64, **secret))
        if re.fullmatch(r"/[a-zA-Z0-9_.-]+\.(js|css)", url.path):
            mime = "text/css" if url.path.endswith(".css") else "text/javascript"
            return route.fulfill(path=str(ASSETS / url.path[1:]), content_type=mime)
        return route.abort()

    def recipe(self):
        command = self.pg.locator("#join-recipe").input_value()
        for text in (TOKEN, "setup-updates", "--apply", "docker.sock:", "ALLOW_UPDATES"):
            self.assertNotIn(text, command)
        subprocess.run(["/bin/sh", "-n"], input=command, text=True, check=True)
        return command

    def check_download(self, command):
        # Run only the public download wrapper. curl and the inner sh are stubs.
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for name in "grep tr cut stat stty install sed wc df od date mv tar gzip mkdir mktemp rm rmdir sha256sum awk cp sleep".split():
                (root / name).symlink_to(shutil.which(name))
            for name, cmd in {"uname":'case "$1" in -m) echo aarch64;; -s) echo Linux;;esac',
                              "id":"echo 0","flock":"exit 0","docker":"exit 0"}.items():
                tool=root/name
                tool.write_text("#!/bin/sh\n"+cmd+"\n"); tool.chmod(0o700)
            command=command.replace("PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin",'PATH="$TMPDIR"')
            command=command.replace("[ -S /var/run/docker.sock ]", '[ -f "$TMPDIR/docker" ]')
            command=command.replace("/tmp/hopaxis-first.",'"$TMPDIR"/hopaxis-first.')
            (root/"trusted-ca").write_text("test only")
            command=command.replace("HOPAXIS_CA_FILE=''","HOPAXIS_CA_FILE="+shlex.quote(str(root/"trusted-ca")))
            curl = root / "curl"
            curl.write_text("""#!/bin/sh
set -eu
case "$*" in
    *"--max-redirs 0 "*"https://127.0.0.1:19443/releases/v2.2.0/"*) ;;
    *) exit 9 ;;
esac
while [ "$1" != -o ]; do case "$1" in https:*) src=${1##*/};; esac; shift; done
cp "$TMPDIR/$src" "$2"
""")
            shell = root / "sh"
            shell.write_text('#!/bin/sh\nprintf "%s\\n" "$*" > "$TMPDIR/invoked"\n')
            curl.chmod(0o700)
            shell.chmod(0o700)
            (root / "SHA256SUMS").write_bytes(SUMS)
            for data in (b"tampered", JOIN):
                (root / "join-node.sh").write_bytes(data)
                result = subprocess.run(["/bin/sh", "-c", command], cwd=root, timeout=10, capture_output=True,
                                        env=dict(PATH=tmp, TMPDIR=tmp))
                self.assertEqual(result.returncode == 0, data == JOIN, result.stderr)
                self.assertEqual((root / "invoked").exists(), data == JOIN)
            self.assertIn("join-node.sh docker --compose", (root / "invoked").read_text())

    def enter(self):
        self.pg.evaluate("demo.enroll('a')")
        loc=self.pg.locator
        expect(loc("[name=deploy]")).to_have_value("native")
        expect(loc("[name=source]")).to_have_value("auto")
        expect(loc("[name=manager]")).to_have_value("")
        expect(loc("#join-recipe")).to_have_count(0)
        expect(loc("button[data-id=join-recipe]")).to_be_disabled()
        expect(loc("#join-token")).to_have_count(0)
        loc("[name=manager]").fill(ORIGIN)
        expect(loc("#join-recipe")).to_have_count(0)
        loc("[name=localTunnel]").check()
        self.assertIn("join-node.sh native",self.recipe())
        self.assertIn("wget",self.recipe())
        self.assertIn("curl",self.recipe())
        self.assertEqual(self.calls,[])

    def test_default_permissions_and_optouts(self):
        self.enter()
        loc = self.pg.locator
        loc("[name=source]").select_option("offline")
        loc("[name=joinOffline]").fill("/opt/hopaxis")
        loc("[name=releaseVersion]").fill("v2.5.0")
        loc("[name=manifest]").fill(DIGEST)
        loc("#join-grants summary").click()
        for key in ("joinKernelInstall", "joinKernelUpgrade", "joinKernelRemove",
                    "joinRelayFront", "grant_ALLOW_SUPPORT", "grant_ALLOW_UPDATES",
                    "grant_ALLOW_BBR", "grant_ALLOW_MANAGED_WG", "grant_ENABLE_NFT"):
            expect(loc("[name="+key+"]")).to_be_checked()
        self.assertNotIn("HOPAXIS_ALLOW_KERNELS=0", self.recipe())
        loc("[name=joinKernelRemove]").uncheck()
        self.assertIn("--kernel-actions 'install,upgrade'",self.recipe())
        for key in ("joinKernelInstall", "joinKernelUpgrade", "joinRelayFront",
                    "grant_ALLOW_BBR", "grant_ALLOW_UPDATES", "grant_ENABLE_NFT"):
            loc("[name="+key+"]").uncheck()
        expect(loc("[name=grant_ALLOW_BBR_PERSIST]")).to_be_disabled()
        for mode in ["native", "compose", "docker"]:
            loc("[name=deploy]").select_option(mode)
            command = loc("#join-recipe").input_value()
            subprocess.run(["sh", "-n"], input=command, text=True, check=True)
            for flag in ("ALLOW_KERNELS", "ALLOW_MANAGEMENT_RELAYS", "ALLOW_BBR",
                         "ALLOW_BBR_PERSIST", "ALLOW_UPDATES", "ENABLE_NFT"):
                self.assertIn("HOPAXIS_"+flag+"=0 ", command)
            for forbidden in ("--kernel-actions", "--allow-management-relays", "POWER_OFF", "PLAINTEXT"):
                self.assertNotIn(forbidden, command)
        loc("[name=releaseVersion]").fill(VERSION)
        expect(loc("#join-default-grants")).to_be_hidden()
        expect(loc("[name=joinRelayFront]")).not_to_be_checked()
        self.assertNotIn("HOPAXIS_ENABLE_NFT=0", self.recipe())
        self.assertEqual(self.errors, [])

    def test_panel_base_action_and_stale_loopback(self):
        # No DNS requests: the panel URL and every asset are intercepted.
        self.origin = "https://admin.example.org:9800"
        self.settings = dict(version=VERSION, allow_official=False, mirror_only=True,
                             mirrors=[], public_url=ORIGIN, digest=DIGEST)
        self.pg.goto(self.origin + "/")
        self.pg.wait_for_function("window.demo")
        loc = self.pg.locator
        self.pg.evaluate("async () => (await import('./node-packages.js')).default.actions['pkg-settings']()")
        expect(loc("#pkg-loopback")).to_be_visible()
        loc("#pkg-here").click()
        expect(loc("[name=public_url]")).to_have_value(self.origin)
        expect(loc("#pkg-loopback")).to_be_hidden()
        self.pg.evaluate("demo.close()")
        self.pg.evaluate("demo.enroll('a')")
        expect(loc("[name=manager]")).to_have_value(self.origin)
        command = self.recipe()
        self.assertIn("HOPAXIS_MIRRORS='" + self.origin + "/releases'", command)
        self.assertNotIn(ORIGIN, command)
        self.assertNotIn("github.com", command)
        self.assertEqual(self.calls, [])
        self.assertFalse(self.errors)

    def test_relay_preference_does_not_trust_download_loopback(self):
        self.trace = "a"*32
        primary = {"id":"A"*26, "mode":"listen", "front":"front-a",
                   "endpoint":"https://10.0.0.7:19181", "ready": False}
        backup = {"id":"B"*26, "mode":"reverse_ssh", "front":"front-b",
                  "endpoint":"https://127.0.0.1:19183", "ready": True}
        self.relays = [primary, backup]
        self.pg.evaluate("demo.enroll('a')")
        loc = self.pg.locator
        expect(loc("[name=manager]")).to_have_value(backup["endpoint"])
        expect(loc("[name=viaProxy]")).to_be_disabled()
        expect(loc("#join-recipe")).to_have_count(0)
        expect(loc("[name=localTunnel]")).not_to_be_checked()
        expect(loc("#join-command")).to_contain_text("管理中继只转送管理通信")
        expect(loc("[data-join-source=manager]")).to_have_count(0)
        loc("[data-join-source=edit]").click()
        expect(loc("[name=joinDownload]")).to_be_focused()
        loc("[name=joinDownload]").fill("https://files.invalid/panel")
        self.assertIn("HOPAXIS_MIRRORS='https://files.invalid/panel/releases'", self.recipe())
        loc("[name=joinDownload]").fill("")
        expect(loc("#join-recipe")).to_have_count(0)
        loc("[data-join-source=official]").click()
        expect(loc("[name=source]")).to_have_value("official")
        self.assertIn("https://github.com/Loong1996/HopAxis/releases/download", self.recipe())
        loc("[name=source]").select_option("mirror")
        loc("[name=mirrorRoot]").fill("https://mirror.invalid/distribution")
        loc("[name=manifest]").fill(DIGEST)
        cmd = self.recipe()
        self.assertIn("--controller '" + backup["endpoint"] + "'", cmd)
        self.assertIn("HOPAXIS_INSTALL_TRACE=''", cmd)
        self.assertNotIn("--proxy", cmd)
        loc("[name=joinRelay]").select_option(primary["id"])
        expect(loc("[data-id=join-recipe]")).to_be_disabled()
        expect(loc("#join-command")).to_contain_text("中继尚未就绪")
        primary["ready"] = True
        expect(loc("[data-id=join-recipe]")).to_be_enabled(timeout=7000)
        self.assertIn("--controller '" + primary["endpoint"] + "'", self.recipe())
        loc("[name=joinRelay]").select_option(backup["id"])
        self.assertIn("--controller '" + backup["endpoint"] + "'", self.recipe())
        self.assertTrue(loc("#sheet .sheet-body").evaluate("el=>el.scrollWidth<=el.clientWidth+1"))
        self.assertFalse(self.errors)

    def test_default_management_proxy(self):
        self.pg.evaluate("demo.enroll('a', {proxy:true})")
        loc = self.pg.locator
        expect(loc("[name=viaProxy]")).to_be_checked()
        loc("[name=manager]").fill(ORIGIN)
        loc("[name=localTunnel]").check()
        self.assertIn("--proxy", self.recipe())
        loc("[name=viaProxy]").uncheck()
        self.assertNotIn("--proxy", self.recipe())
        self.assertFalse(self.errors)

    def test_installer_selection(self):
        self.installers = ["install.sh"]
        self.enter()
        loc = self.pg.locator
        loc("[name=deploy]").select_option("compose")
        expect(loc("#join-command")).to_contain_text("缺少")
        expect(loc("#join-recipe")).to_have_count(0)
        loc("[name=deploy]").select_option("native")
        self.assertIn("join-node.sh native", self.recipe())
        self.assertFalse(self.errors)

    def test_dev_no_update_authorization(self):
        self.enter()
        loc = self.pg.locator
        loc("[name=source]").select_option("offline")
        loc("[name=releaseVersion]").fill("dev")
        # A checksum for the previous release must not silently cross over.
        expect(loc("[name=manifest]")).to_have_value("")
        loc("[name=manifest]").fill(DIGEST)
        loc("[name=joinOffline]").fill("/srv/test packages")
        loc("[name=deploy]").select_option("compose")
        self.assertIn("join-node.sh docker --compose", self.recipe())
        self.reported = "dev"
        self.phase = "online"
        self.serial += 1
        expect(loc("#join-updates")).to_contain_text("开发版仅用于测试", timeout=6500)
        expect(loc("#join-update-check")).to_have_count(0)
        expect(loc("#join-token")).to_have_count(0)
        self.assertFalse(self.errors)

    def test_previous_sheet_close_cannot_cancel_new_enrollment(self):
        self.enter()
        self.pg.locator("[data-do=join-issue]").click()
        expect(self.pg.locator("#join-token")).to_have_value(TOKEN)
        # A dialog close event is queued by the previous editor. By the
        # time it fires the same dialog can host the installation form.
        self.pg.evaluate("document.querySelector('#sheet').dispatchEvent(new Event('close'))")
        self.phase = "online"
        self.serial += 1
        expect(self.pg.locator("#join-progress")).to_contain_text("已收到心跳", timeout=6500)
        expect(self.pg.locator("#join-token")).to_have_count(0)
        self.assertFalse(self.errors)

    def test_install_replace_revoke(self):
        pg = self.pg
        loc = pg.locator
        self.enter()
        expect(loc("button[data-do=revoke]")).to_be_hidden()
        loc("[data-do=join-issue]").click()
        expect(loc("#join-token")).to_have_value(TOKEN)
        expect(loc("button[data-do=revoke]")).to_be_visible()
        self.assertTrue(loc("#join-linux").input_value().startswith("hopaxis node"))
        self.assertTrue(loc("#join-docker").input_value().startswith("docker run"))
        loc("[name=deploy]").select_option("compose")
        expect(loc("[name=withDrivers]")).to_be_disabled()
        command = self.recipe()
        self.assertIn("join-node.sh docker --compose", command)
        self.assertIn("HOPAXIS_MIRROR_ONLY=1", command)
        self.assertIn("sha256sum -c", command)
        self.assertNotIn("github.com", command)
        self.check_download(command)
        self.assertTrue(loc("#sheet .sheet-body").evaluate("el=>el.scrollWidth<=el.clientWidth+1"))
        loc("[name=deploy]").select_option("native")
        loc("[name=withDrivers]").check()
        self.assertIn("--drivers", self.recipe())
        loc("[name=deploy]").select_option("docker")
        loc("[name=viaProxy]").check()
        command = self.recipe()
        self.assertIn("join-node.sh docker", command)
        self.assertIn("--proxy", command)
        self.assertNotIn("--compose", command)
        self.assertNotIn("--drivers", command)
        loc("[name=deploy]").select_option("compose")
        self.assertIn("--proxy", self.recipe())
        self.assertNotIn("--drivers", self.recipe())
        for invalid in ("https://host:0", "http://host:10", "https://u:pass@host",
                        "https://host/?token=fake", "https://host'; echo XX"):
            loc("[name=manager]").fill(invalid)
            expect(loc("#join-recipe")).to_have_count(0)
        loc("[name=manager]").fill("https://[::1]:9810")
        self.assertIn("https://[::1]:9810", self.recipe())
        loc("[name=source]").select_option("mirror")
        loc("[name=manifest]").fill("d"*64)
        for invalid in ("https://github.com", "https://mirror.example.com?token=demo",
                        "https://example.com/../d", "https://foo@mirror.example.com"):
            loc("[name=mirrorRoot]").fill(invalid)
            expect(loc("#join-recipe")).to_have_count(0)
        loc("[name=mirrorRoot]").fill("https://download.example.cn/releases")
        self.assertIn("--max-redirs 0", self.recipe())
        loc("[name=source]").select_option("official")
        loc("[name=releaseVersion]").fill("dev")
        expect(loc("#join-recipe")).to_have_count(0)
        loc("[name=releaseVersion]").fill(VERSION)
        self.assertIn("github.com", self.recipe())
        self.assertIn("sha256sum -c -", self.recipe())
        loc("[name=source]").select_option("offline")
        loc("[name=joinOffline]").fill("/srv/test packages")
        command = self.recipe()
        self.assertIn('--offline "$offline"',command)
        self.assertIn("offline='/srv/test packages'",command)
        expect(loc("#join-update-check")).to_have_count(0)
        self.phase = "registered"
        self.serial += 1
        expect(loc("#join-progress")).to_contain_text("等待首次上报", timeout=6500)
        expect(loc("#join-token")).to_have_count(0)
        expect(loc("#join-install")).to_be_hidden()
        self.phase = "online"
        expect(loc("#join-progress")).to_contain_text("已收到心跳", timeout=6500)
        expect(loc("#join-update-check")).to_have_value(
            "sh ./setup-updates.sh docker node --project hopaxis-node --file /etc/hopaxis/compose-node/compose.yaml")
        expect(loc("#join-updates")).to_contain_text("--apply")
        pg.evaluate("demo.close();demo.enroll('a')")
        loc("[name=confirmID]").fill("a")
        loc("[name=revoke]").check()
        loc('button[type="submit"]').click()
        expect(loc("#sheet-error")).to_be_visible()
        self.assertEqual(len(self.calls), 1)
        loc("[name=reuse]").check()
        loc('button[type="submit"]').click()
        expect(loc("#join-token")).to_be_visible()
        self.assertEqual(self.calls[-1], dict(action="replace", confirm_id="a", review="2", revoke=True, reuse=True))
        pg.evaluate("demo.close();demo.enroll('a')")
        expect(loc("#join-token")).to_have_count(0)
        self.assertEqual(len(self.calls), 2)
        loc('button[data-do="revoke"]').click()
        expect(loc("#sheet-title")).to_contain_text("撤销凭据")
        loc("[name=confirmID]").fill("a")
        loc("[name=revoke]").check()
        loc('button[type="submit"]').click()
        expect(loc("#sheet")).not_to_be_visible()
        self.assertEqual(self.calls[-1]["action"], "revoke")
        self.assertFalse(self.errors)


if __name__ == "__main__":
    unittest.main(verbosity=2)
