#!/usr/bin/env python3
"""Verify temporary offline builds or a supplied development APK against the current project."""
import argparse
import hashlib
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import zipfile

mobile = Path(__file__).resolve().parents[1]
sys.dont_write_bytecode = True
sys.path.insert(0, str(mobile / "android"))
import build


def check(work, cache, offline, debug):
    if debug is None:
        dev = work / "dev"
        dev.mkdir()
        build.build(dev, cache, debug=True, output=dev, offline=offline)
        debug = dev / "HopAxis-debug.apk"
    build.build(work, cache, output=work, offline=offline)
    unsigned = work / "HopAxis-unsigned.apk"
    build.run("javac", "--release", "8", "-Xlint:-options", "-encoding", "UTF-8",
              "-classpath", os.pathsep.join(map(str, [work / "classes", cache / "android.jar"])),
              "-d", work / "classes", mobile / "tests/AndroidFlow.java", mobile / "tests/androidSecurity.java")
    build.run("java", "-ea", "-cp", work / "classes", "io.hopaxis.mobile.AndroidFlow")
    build.run("java", "-ea", "-cp", work / "classes", "io.hopaxis.mobile.androidSecurity")
    info = subprocess.check_output([work / "aapt2", "dump", "badging", debug], text=True)
    assert "package: name='io.hopaxis.mobile.debug'" in info
    assert "launchable-activity: name='io.hopaxis.mobile.MainActivity'" in info
    assert "minSdkVersion:'28'" in info and "targetSdkVersion:'35'" in info
    assert set(re.findall("uses-permission: name='([^']+)'", info)) == {
        "android.permission.INTERNET", "android.permission.POST_NOTIFICATIONS"}
    xml = subprocess.check_output([work / "aapt2", "dump", "xmltree", debug,
                                   "--file", "AndroidManifest.xml"], text=True)
    for name in ("allowBackup", "usesCleartextTraffic"):
        assert re.search(r":" + name + r"\(0x\w+\)=false", xml)
    assert "io.hopaxis.mobile.Reminder" in xml and ":debuggable" not in xml
    with zipfile.ZipFile(debug) as apk, zipfile.ZipFile(unsigned) as other:
        assert apk.testzip() is None and other.testzip() is None
        assert set(apk.namelist()) == set(other.namelist())
        dex = apk.read("classes.dex")
        assert b"Lio/hopaxis/mobile/Controllers;" in dex
        assert b"Lio/hopaxis/mobile/Controllers;" in other.read("classes.dex")
        assert b"DebugApk" not in dex
        for package in (apk, other):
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
    build.run(*release, pin)
    wrong_pin = subprocess.run([*release, "0" * 64], capture_output=True)
    assert wrong_pin.returncode and b"Unexpected signing certificate" in wrong_pin.stderr
    data = bytearray(debug.read_bytes())
    data[data.index(dex) + 64] ^= 1
    damaged = work / "tampered.apk"
    damaged.write_bytes(data)
    for invalid in (unsigned, damaged):
        result = subprocess.run([*verify, invalid], capture_output=True)
        assert result.returncode and b"Invalid APK signature" in result.stderr, result.stderr
    print("Android debug manifest, package, v2/v3 and unsigned/tamper/wrong certificate rejection passed")


parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--offline", action="store_true")
parser.add_argument("--debug-apk", type=Path, help="check this APK instead of building a temporary one")
args = parser.parse_args()
with tempfile.TemporaryDirectory(prefix="hopaxis-test-") as directory:
    check(Path(directory), Path(os.environ.get("HOPAXIS_ANDROID_CACHE", directory)),
          args.offline, args.debug_apk)
