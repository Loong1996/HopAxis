#!/usr/bin/env python3
"""Check GitHub node onboarding in an isolated release-mode build.

No outbound requests in the default run. Pass --download explicitly to
prepare actual amd64 release files on the disposable controller.
"""
import argparse
from pathlib import Path
import re
import subprocess

from playwright.sync_api import expect, sync_playwright
from isolated_next import Lab, LOOP, eventually, launch, port

ROOT = Path(__file__).resolve().parents[1]
MANAGER = "https://panel.example.org:9800"


def exercise(lab, real_download):
    page, loc = lab.page, lab.loc
    lab.commit(dict(nodes=[dict(id="edge", name="节点一", address=LOOP, bind=LOOP, pool=str(port()))]))
    view = lab.call("node-packages")
    version = view["settings"]["version"]
    assert view["capabilities"]["official"] and not view["settings"]["digest"], view
    assert view["settings"]["allow_official"] and not view["settings"]["mirror_only"]
    assert not view.get("job") and not view["releases"]
    assert re.fullmatch(r"v2\.\d+\.\d+", version)

    def width():
        assert page.evaluate("""() => [...document.querySelectorAll('html,main,dialog[open],.sheet-body,#join-install')]
          .every(el=>el.scrollWidth<=el.clientWidth+1)""")

    def dismiss():
        page.keyboard.press("Escape")
        expect(loc("#sheet")).to_be_hidden()

    def wizard():
        lab.visit("maintenance")
        lab.button("enroll", "edge")
        expect(loc("#sheet button[data-id=join-recipe]")).to_be_enabled()
        expect(lab.field("manager")).to_have_value(MANAGER)
        expect(lab.field("releaseVersion")).to_have_value(version)
        expect(lab.field("releaseVersion")).to_be_hidden()

    for size in (1360, 360):
        page.set_viewport_size(dict(width=size, height=820))
        wizard()
        expect(loc("#join-command")).to_contain_text("节点直连 GitHub")
        primary = loc('[data-paste="copy"]')
        if int(version.split(".")[1]) >= 7:
            expect(primary).to_be_in_viewport()
            expect(loc("#join-steps")).not_to_have_attribute("open", "")
            assert lab.call("onboarding/edge")["phase"] == "new"
        else:
            expect(loc("#sheet button[data-id=join-recipe]")).to_be_in_viewport()
        lab.shot(f"github-{size}")
        for deploy, args in (("native", "native"), ("compose", "docker --compose"), ("docker", "docker")):
            lab.field("deploy").select_option(deploy)
            command = loc("#join-recipe").input_value()
            assert "sh ./join-node.sh " + args + " --controller '" + MANAGER + "'" in command
            assert " --id 'edge'" in command and "--token" not in command
            embedded = view.get("known_pins", {}).get(version)
            if embedded:
                assert "HOPAXIS_SUMS_SHA256='" + embedded + "'" in command
            else:
                assert "/scripts/release-pins/" + version + ".sha256" in command
            assert "HOPAXIS_MIRROR_ONLY=0" in command and "sha256sum -c" in command
            assert "archs='amd64,arm64,armv7'" in command and not loc("#join-token").count()
            subprocess.run(["sh", "-n"], input=command, text=True, check=True)
            width()
        loc("#join-files summary").click()
        lab.field("source").select_option("offline")
        expect(loc("#join-recipe")).to_have_count(0)
        lab.field("joinOffline").fill("/opt/offline")
        lab.field("manifest").fill("a" * 64)
        assert "github" not in loc("#join-recipe").input_value()
        dismiss()
        lab.visit("node-packages")
        expect(loc("#node-packages")).to_contain_text("可直接接入")
        expect(loc("#pkg-prepare")).to_contain_text("从 GitHub 准备")
        width()
        lab.shot(f"packages-{size}")
        lab.button("pkg-action", "prepare")
        expect(loc("#sheet-title")).to_have_text("从 GitHub 准备")
        expect(lab.field("amd64")).to_be_checked()
        expect(lab.field("native")).to_be_checked()
        expect(lab.field("docker")).to_be_checked()
        expect(loc("#sheet [name=version],#sheet [name=digest]")).to_have_count(0)
        width()
        lab.shot(f"prepare-{size}")
        assert not lab.call("node-packages").get("job")
        if not real_download or size != 360:
            dismiss()
    if real_download:
        pin = (ROOT / "scripts/release-pins" / (version + ".sha256")).read_text().strip()
        lab.submit()
        expect(loc("#sheet")).to_be_hidden()
        progress = [""]
        def finished():
            state = lab.call("node-packages")
            j = state["job"]
            name = j["progress"].get("file", "")
            if name != progress[-1]:
                print("Downloading", name, flush=True)
                progress.append(name)
            if j["status"] in ("queued", "running", "publishing"):
                return False
            assert j["status"] == "succeeded", (j["status"], j.get("error"), j.get("failures"))
            assert j["digest"] == state["settings"]["digest"] == pin
            assert any(r["kind"] == "cache" and "amd64" in r["native"] and "amd64" in r["docker"]
                       for r in state["releases"])
            return True
        eventually(finished, "GitHub download", 600)
        expect(loc("#pkg-job")).to_contain_text("已完成")
        lab.shot("cache-ready")
        wizard()
        for deploy in ("native", "compose", "docker"):
            lab.field("deploy").select_option(deploy)
            command = loc("#join-recipe").input_value()
            assert MANAGER + "/node-packages/" + pin in command
            assert "HOPAXIS_MIRROR_ONLY=1" in command and "other_arch_source='https://github.com/" in command
        loc("#join-files summary").click()
        lab.field("joinArch").select_option("amd64")
        assert "github" not in loc("#join-recipe").input_value()
        lab.field("joinArch").select_option("arm64")
        expect(loc("#join-command")).to_contain_text("节点直连 GitHub")
        dismiss()
    if not real_download:
        # Saving a policy is local. No cache job or third-party request is needed.
        source, versions = loc('[name=pkgSource]'), loc('[name=pkgVersion]')
        expect(versions).to_have_value("panel")
        expect(source).to_have_value("github")
        pick = "v2.6.0" if version != "v2.6.0" else "v2.6.1"
        versions.select_option("manual")
        loc('[name=pkgManual]').fill(pick[1:])
        expect(loc("#pkg-choice-actions")).to_be_hidden()
        lab.button("pkg-save")
        expect(versions).to_have_value(pick)
        current = lab.call("node-packages")
        known = current["known_pins"][pick]
        assert not current["following"] and current["settings"]["digest"] == known
        assert not current.get("job") and not current["settings"]["public_url"]
        source.select_option("offline")
        lab.button("pkg-save")
        expect(loc("#pkg-prepare")).to_have_count(0)
        lab.button("pkg-action", "import")
        expect(lab.field("importDigest")).to_have_count(0)
        expect(loc("#sheet")).to_contain_text("核验并导入")
        width()
        dismiss()
        source.select_option("github")
        versions.select_option("panel")
        lab.button("pkg-save")
        expect(versions).to_have_value("panel")
        expect(source).to_have_value("github")
        assert lab.call("node-packages")["following"]
        lab.button("pkg-settings")
        expect(lab.field("digest")).to_be_hidden()
        expect(lab.field("public_url")).to_have_value("")
        dismiss()
        wizard()
        loc("#join-files summary").click()
        lab.field("source").select_option("official")
        lab.field("releaseVersion").fill(pick)
        expect(lab.field("manifest")).to_be_hidden()
        assert known in loc("#join-recipe").input_value()
        lab.field("releaseVersion").fill("v2.9999.9001")
        command = loc("#join-recipe").input_value()
        assert known not in command and "release-pins/v2.9999.9001.sha256" in command
        width()
        dismiss()
    assert not lab.errors, lab.errors
    print(lab.engine, version, "direct + cache" if real_download else "direct", "OK")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="both")
    parser.add_argument("--download", action="store_true")
    parser.add_argument("--out", type=Path)
    args = parser.parse_args()
    with sync_playwright() as pw:
        for engine in (["chromium", "webkit"] if args.browser == "both" else [args.browser]):
            browser = launch(pw, engine)
            try:
                with Lab(browser, args.binary.resolve(), engine, args.out,
                         {"HOPAXIS_ADVERTISE": MANAGER}) as lab:
                    exercise(lab, args.download)
            finally:
                browser.close()
