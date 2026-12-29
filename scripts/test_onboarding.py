#!/usr/bin/env python3
"""Offline WebKit onboarding regression. All browser requests are intercepted."""
import hashlib
from pathlib import Path
import re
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
PAGE = """<!doctype html><html><head><meta charset="utf-8"><link rel="stylesheet" href="/style.css"></head><body><dialog id="sheet"></dialog><div id="toast"></div>
<script type=module>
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
        self.reported = VERSION
        self.calls = []
        self.serial = 0
        self.errors = []
        self.installers = ["install.sh", "load-image.sh"]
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
        self.assertEqual(url.netloc, "127.0.0.1:19443")
        self.assertNotIn(TOKEN, req.url + (req.post_data or ""))
        if url.path == "/":
            return route.fulfill(body=PAGE, content_type="text/html")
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
        for text in (TOKEN, "setup-updates", "--apply", "docker.sock", "ALLOW_UPDATES"):
            self.assertNotIn(text, command)
        subprocess.run(["/bin/sh", "-n"], input=command, text=True, check=True)
        return command

    def check_download(self, command):
        # Run only the public download wrapper. curl and the inner sh are stubs.
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for name in "mktemp rm sha256sum awk cp".split():
                (root / name).symlink_to(shutil.which(name))
            curl = root / "curl"
            curl.write_text("""#!/bin/sh
set -eu
case "$*" in
    *"--max-redirs 0 "*"https://127.0.0.1:19443/releases/v2.2.0/"*) ;;
    *) exit 9 ;;
esac
while [ "$1" != -o ]; do shift; done
cp "$TMPDIR/$2" "$2"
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

    def test_installer_selection(self):
        self.installers = ["install.sh"]
        self.pg.evaluate("demo.enroll('a')")
        loc = self.pg.locator
        expect(loc("#join-command")).to_contain_text("缺少")
        expect(loc("#join-recipe")).to_have_count(0)
        loc("[name=deploy]").select_option("native")
        self.assertIn("join-node.sh native", self.recipe())
        self.assertFalse(self.errors)

    def test_dev_no_update_authorization(self):
        self.pg.evaluate("demo.enroll('a')")
        loc = self.pg.locator
        loc("[name=source]").select_option("offline")
        loc("[name=releaseVersion]").fill("dev")
        self.assertIn("join-node.sh docker --compose", self.recipe())
        self.reported = "dev"
        self.phase = "online"
        self.serial += 1
        expect(loc("#join-updates")).to_contain_text("开发版仅用于测试", timeout=6500)
        expect(loc("#join-update-check")).to_have_count(0)
        expect(loc("#join-token")).to_have_count(0)
        self.assertFalse(self.errors)

    def test_install_replace_revoke(self):
        pg = self.pg
        loc = pg.locator
        pg.evaluate("demo.enroll('a')")
        expect(loc("#join-token")).to_have_value(TOKEN)
        self.assertTrue(loc("#join-linux").input_value().startswith("hopaxis node"))
        self.assertTrue(loc("#join-docker").input_value().startswith("docker run"))
        expect(loc("[name=deploy]")).to_have_value("compose")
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
        command = self.recipe()
        self.assertIn("--offline .", command)
        self.assertNotIn("curl", command)
        expect(loc("#join-update-check")).to_have_count(0)
        self.phase = "registered"
        self.serial += 1
        expect(loc("#join-progress")).to_contain_text("等待首次上报", timeout=6500)
        expect(loc("#join-token")).to_have_count(0)
        expect(loc("#join-install")).to_have_count(0)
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
