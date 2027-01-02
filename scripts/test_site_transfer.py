"""Move an isolated panel between two local directories through the real browser."""
import argparse
import contextlib
from pathlib import Path
import secrets
import socket
import tempfile

from playwright.sync_api import expect, sync_playwright
from test_ui import launch, running, spare_port
from test_channel_listeners import wait, reachable


def exercise(binary, engine):
    with tempfile.TemporaryDirectory(prefix="site-import-") as tmp, sync_playwright() as pw, \
            contextlib.closing(launch(pw, engine)) as browser:
        work = Path(tmp)
        errors = []
        secret, passphrase = secrets.token_urlsafe(22), secrets.token_urlsafe(30)

        @contextlib.contextmanager
        def panel(name, password):
            port = spare_port(socket.AF_INET)
            addr = "127.0.0.1:" + str(port)
            origin = "https://" + addr
            initial = work / (name + ".secret")
            initial.write_text(password)
            initial.chmod(0o600)
            args = ["controller", "--data", work / name, "--listen", addr, "--password-file", initial]
            if name == "source":
                args.append("--unattended-setup")
            with running(binary, args):
                wait(lambda: reachable(port), "controller")
                page = browser.new_page(ignore_https_errors=True, locale="zh-CN",
                                        reduced_motion="reduce", service_workers="block")
                page.set_default_timeout(15000)
                page.on("pageerror", lambda exc: errors.append(str(exc)))
                page.route("**/*", lambda r: r.continue_() if r.request.url.startswith(origin + "/") else r.abort())
                page.goto(origin + "/admin#database")
                page.locator("#password").fill(password)
                page.locator("#login [type=submit]").click()
                try:
                    yield page
                finally:
                    page.close()

        with panel("source", secret) as page:
            loc = page.locator
            loc('[data-id=package][data-do=database-action]').click()
            pin = loc("#database-pin").input_value()
            loc('#sheet [name=passphrase]').fill(passphrase)
            loc('#sheet [name=repeat]').fill(passphrase)
            loc('#sheet [name=confirm]').check()
            assert not loc('#sheet [name=password]').count()
            loc('#sheet [type=submit]').click()
            digest = loc('#database-sha').input_value()
            with page.expect_download() as download:
                loc('#database-job a[download]').click()
            package = work / "panel.age"
            download.value.save_as(package)
            assert package.read_bytes().startswith(b"age-encryption.org/") and len(pin) == len(digest) == 64

        with panel("destination", secrets.token_urlsafe(20)) as page:
            loc = page.locator
            loc('.ps-source input[value=import]').check()
            loc('.ps-source [type=submit]').click()
            loc('#sheet [name=backup]').set_input_files(package)
            loc('#sheet [name=pin]').fill(pin)
            loc('#sheet [name=sha256]').fill(digest)
            loc('#sheet [name=passphrase]').fill(passphrase)
            loc('#sheet [type=submit]').click()
            loc('#sheet [name=confirm]').check()
            loc('#sheet [type=submit]').click()
            expect(loc("#password")).to_be_visible(timeout=40000)
            loc("#password").fill(secret)
            loc("#login [type=submit]").click()
            expect(loc(".console")).to_be_visible()
            health = page.request.get(page.url.split("/admin")[0] + "/api/v2/database/health").json()
            assert health['fingerprint'] == pin and not health['can_import'] and health['receipt']['action'] == 'import'
            assert not errors, errors
        print("PASS", engine, "site package, isolated import, original login and controller pin")


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--binary", type=Path, required=True)
    ap.add_argument("--browser", choices=["chromium", "webkit"], default="chromium")
    options = ap.parse_args()
    exercise(options.binary.resolve(), options.browser)
