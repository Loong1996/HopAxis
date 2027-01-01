#!/usr/bin/env python3
"""Verify temporary offline builds or a supplied development APK against the current project."""
import argparse
import hashlib
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import sys
import tempfile
import zipfile
from unittest.mock import patch

mobile = Path(__file__).resolve().parents[1]
sys.dont_write_bytecode = True
sys.path.insert(0, str(mobile / "android"))
import build


def rejected(command, error):
    result = subprocess.run(command, capture_output=True)
    assert result.returncode and error in result.stderr, result.stderr


def release_fixture(work, cache, offline, version, unsigned, debug):
    tool = build.signing_tool(cache, offline)
    first, second = work / "first.apk", work / "second.apk"
    wrong_package = work / "wrong-package.apk"
    with tempfile.TemporaryDirectory(dir=work) as scratch:
        key = Path(scratch) / "test.p12"
        env = dict(os.environ, HOPAXIS_TEST_PASSWORD=secrets.token_hex(32))
        subprocess.run(["keytool", "-genkeypair", "-storetype", "PKCS12", "-keystore", key,
                        "-storepass:env", "HOPAXIS_TEST_PASSWORD", "-alias", "fixture",
                        "-keyalg", "RSA", "-keysize", "3072", "-validity", "1",
                        "-dname", "CN=HopAxis Temporary Fixture"], env=env, check=True)
        with key.open("rb") as stream:
            pin = subprocess.check_output(["java", "-cp", tool, mobile / "tests/AndroidSigning.java",
                                           unsigned, first, unsigned, second, debug, wrong_package],
                                          stdin=stream, env=env, text=True).strip()
    assert first.read_bytes() == second.read_bytes()
    verify = ["java", "-cp", tool, mobile / "android/ReleaseCheck.java"]
    rejected([*verify, wrong_package, pin], b"Expected non-debuggable HopAxis release package")
    rejected([*verify, first, "0" * 64], b"Unexpected signing certificate")
    rejected([*verify, first, "bad"], b"Expected APK")
    repeated = work / "repeat"
    repeated.mkdir()
    build.build(repeated, cache, output=repeated, offline=offline, version=version,
                signed_apk=first, cert_sha256=pin.upper())
    assert (repeated / "app.apk").read_bytes() == unsigned.read_bytes()
    assert (repeated / "HopAxis-android.apk").read_bytes() == first.read_bytes()
    # A legitimate signature for a different build must not be accepted for this one.
    with zipfile.ZipFile(unsigned) as original, zipfile.ZipFile(repeated / "app.apk", "w") as changed:
        for entry in original.infolist():
            data = bytearray(original.read(entry))
            if entry.filename == "classes.dex":
                data[64] ^= 1  # identical archive layout and sizes, different compiled client
            changed.writestr(entry, data)
    try:
        build.verify_release(repeated, cache, offline, first, pin)
        raise AssertionError("Different build accepted")
    except ValueError as error:
        assert "differs from this build: classes.dex" in str(error)
    print("Android repeat build, external signing, certificate, package and payload checks passed")


def panel_check(work):
    # Break a throwaway copy so a damaged checkout can never turn into a
    # browser with a blank sign-in document or a missing deferred renderer.
    copy = work.resolve() / "panel-test"
    shutil.copytree(build.DASHBOARD / "assets", copy / "assets", symlinks=True)
    shell = build.DASHBOARD / "index.html"
    with patch.object(build, "DASHBOARD", copy):
        for path in ("index.html", "assets/react-dom.js", "assets/app.js"):
            target = copy / path
            if path == "index.html":
                target.write_bytes(b"<html></html>")
                expected = "sign-in"
            else:
                target.unlink()
                expected = Path(path).name
            try:
                build.dashboard()
                raise AssertionError("Damaged panel accepted: " + path)
            except ValueError as error:
                assert expected in str(error), error
            shutil.copyfile(shell.parent / path, target)
        build.dashboard()
    print("Android bundled sign-in and renderer checks passed")


def check(work, cache, offline, debug, version, unsigned_only):
    panel_check(work)
    assert build.version_code("v2.9.9999") + 1 == build.version_code("v2.10.0")
    for bad in ("2.1.2", "v2.1.01", "v2.0.10000", "v2.1.2-beta", "v2.1.2\n", "v3.0.0"):
        try:
            build.version_code(bad)
            raise AssertionError(bad)
        except ValueError:
            pass
    if not unsigned_only and debug is None:
        dev = work / "dev"
        dev.mkdir()
        build.build(dev, cache, debug=True, output=dev, offline=offline, version=version)
        debug = dev / "HopAxis-debug.apk"
    build.build(work, cache, output=work, offline=offline, version=version)
    unsigned = work / "HopAxis-unsigned.apk"
    build.run("javac", "--release", "8", "-Xlint:-options", "-encoding", "UTF-8",
              "-classpath", os.pathsep.join(map(str, [work / "classes", cache / "android.jar"])),
              "-d", work / "classes", mobile / "tests/AndroidFlow.java", mobile / "tests/androidSecurity.java",
              mobile / "tests/AndroidUpdates.java", mobile / "tests/AndroidIcons.java", mobile / "tests/AndroidPortal.java")
    build.run("java", "-ea", "-cp", work / "classes", "io.hopaxis.mobile.AndroidFlow")
    build.run("java", "-ea", "-cp", work / "classes", "io.hopaxis.mobile.androidSecurity", unsigned)
    build.run("java", "-ea", "-cp", work / "classes", "io.hopaxis.mobile.AndroidUpdates")
    build.run("java", "-ea", "-cp", work / "classes", "io.hopaxis.mobile.AndroidIcons")
    if unsigned_only:
        build.run("java", "-ea", "-cp", work / "classes", "io.hopaxis.mobile.AndroidPortal", work)
        build.run("node", mobile / "tests/portal_probe.mjs", work)
        subprocess.run([sys.executable, mobile / "tests/package.py", "android"], check=True,
                       env=dict(os.environ, HOPAXIS_ANDROID_OUT=str(work)))
        return
    info = subprocess.check_output([work / "aapt2", "dump", "badging", debug], text=True)
    assert "package: name='io.hopaxis.mobile.debug'" in info
    assert f"versionCode='{build.version_code(version)}' versionName='{version[1:]}'" in info
    assert "minSdkVersion:'28'" in info and "targetSdkVersion:'35'" in info
    assert set(re.findall("uses-permission: name='([^']+)'", info)) == {
        "android.permission.INTERNET", "android.permission.POST_NOTIFICATIONS"}
    xml = subprocess.check_output([work / "aapt2", "dump", "xmltree", debug,
                                   "--file", "AndroidManifest.xml"], text=True)
    for name in ("allowBackup", "usesCleartextTraffic"):
        assert re.search(r":" + name + r"\(0x\w+\)=false", xml)
    assert "io.hopaxis.mobile.Reminder" in xml and ":debuggable" not in xml
    # AAPT badging does not enumerate activity-alias launchers. Check both
    # compiled manifests, including the debug build's rewritten package.
    for apk_file in (debug, unsigned):
        contents = subprocess.check_output([work / "aapt2", "dump", "xmltree", apk_file,
                                            "--file", "AndroidManifest.xml"], text=True)
        aliases = contents.split("E: activity-alias")[1:]
        assert len(aliases) == 8
        enabled = [alias for alias in aliases if re.search(r":enabled\(0x\w+\)=true", alias)]
        assert len(enabled) == 1 and re.search(r':name\(0x\w+\)="(?:io.hopaxis.mobile)?\.MainActivity"', enabled[0])
        assert contents.count("android.intent.category.LAUNCHER") == 16
        for alias in aliases:
            assert re.search(r':targetActivity\(0x\w+\)="io.hopaxis.mobile.PanelActivity"', alias)
            assert re.search(r":exported\(0x\w+\)=true", alias)
            assert "android.intent.action.MAIN" in alias and "android.intent.category.LAUNCHER" in alias
    resources = subprocess.check_output([work / "aapt2", "dump", "resources", debug], text=True)
    assert "style/HopAxis" in resources and "(night) (style)" in resources
    assert "drawable/axis_mark" in resources
    for theme in ["tide", "iris", "copper", "blue_night", "tide_night", "iris_night", "copper_night"]:
        assert "drawable/axis_launcher_" + theme in resources
    for folder in ["drawable", "drawable-v33"]:
        icon = subprocess.check_output([work / "aapt2", "dump", "xmltree", debug,
                                        "--file", f"res/{folder}/axis_launcher.xml"], text=True)
        assert "adaptive-icon" in icon and ("monochrome" in icon) == (folder == "drawable-v33")
    with zipfile.ZipFile(debug) as apk, zipfile.ZipFile(unsigned) as other:
        assert apk.testzip() is None and other.testzip() is None
        assert set(apk.namelist()) == set(other.namelist())
        dex = apk.read("classes.dex")
        assert b"Lio/hopaxis/mobile/Controllers;" in dex
        assert b"Lio/hopaxis/mobile/Controllers;" in other.read("classes.dex")
        assert b"DebugApk" not in dex
        for package in (apk, other):
            assert b"Lio/hopaxis/mobile/MobileUpdate;" in package.read("classes.dex")
            assert b"/api/v2/public/mobile" in package.read("classes.dex")
            assert version.encode("ascii") in package.read("classes.dex")
            names = sorted(n for n in package.namelist() if n.startswith("assets/panel/"))
            assert "assets/panel/index.html" in names and "assets/panel/assets/apps.js" in names
            manifest = "".join(hashlib.sha256(package.read(n)).hexdigest() + "  "
                               + n.removeprefix("assets/panel/") + "\n" for n in names)
            assert hashlib.sha256(manifest.encode()).hexdigest().encode() in package.read("classes.dex")
            assert all(n.endswith((".css", ".svg", ".js", "/index.html")) for n in names)
            assert b"Lio/hopaxis/mobile/DeviceLock;" in package.read("classes.dex")
        resources = apk.getinfo("resources.arsc")
        assert resources.compress_type == zipfile.ZIP_STORED
        assert (resources.header_offset + 30 + len(resources.filename) + len(resources.extra)) % 4 == 0
    verify = ["java", "-cp", build.signing_tool(cache, offline), mobile / "android/DebugApk.java"]
    verified = subprocess.check_output([*verify, debug], text=True)
    print(verified.strip())
    pin = re.search(r"Test certificate SHA-256 ([a-f0-9]{64})", verified)[1]
    release = [*verify[:-1], mobile / "android/ReleaseCheck.java", debug]
    rejected([*release, pin], b"Development certificate forbidden")
    data = bytearray(debug.read_bytes())
    data[data.index(dex) + 64] ^= 1
    damaged = work / "tampered.apk"
    damaged.write_bytes(data)
    for invalid in (unsigned, damaged):
        rejected([*verify, invalid], b"Invalid APK signature")
        rejected([*release[:-1], invalid, pin], b"Invalid APK signature")
    print("Android debug manifest, package, v2/v3 and unsigned/tamper/wrong certificate rejection passed")
    release_fixture(work, cache, offline, version, unsigned, debug)


parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--offline", action="store_true")
parser.add_argument("--version", default=build.DEFAULT_TAG)
parser.add_argument("--unsigned-only", action="store_true", help="run JVM, offline JS and package checks without signing")
parser.add_argument("--debug-apk", type=Path, help="check this APK instead of building a temporary one")
args = parser.parse_args()
with tempfile.TemporaryDirectory(prefix="hopaxis-test-") as directory:
    check(Path(directory), Path(os.environ.get("HOPAXIS_ANDROID_CACHE", directory)),
          args.offline, args.debug_apk, args.version, args.unsigned_only)
