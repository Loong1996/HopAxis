#!/usr/bin/env python3
"""Validate unsigned application packages and platform security defaults."""
from pathlib import Path
import os
import plistlib
import sys
import xml.etree.ElementTree as ET
import zipfile

mobile = Path(__file__).resolve().parents[1]
out = mobile.parent / "bin/mobile"
which = sys.argv[1] if len(sys.argv) > 1 else "all"
assert which in ("android", "ios", "all")

if which != "ios":
    with zipfile.ZipFile(Path(os.environ.get("HOPAXIS_ANDROID_OUT", out)) / "HopAxis-unsigned.apk") as apk:
        assert apk.testzip() is None
        assert apk.read("classes.dex").startswith(b"dex\n")
        assert b"Lio/hopaxis/mobile/MainActivity;" in apk.read("classes.dex")
        assert b"Lio/hopaxis/mobile/Reminder;" in apk.read("classes.dex")
        assert apk.read("AndroidManifest.xml")[:2] == b"\x03\0"
        resources = apk.getinfo("resources.arsc")
        assert resources.compress_type == zipfile.ZIP_STORED
        assert (resources.header_offset + 30 + len(resources.filename) + len(resources.extra)) % 4 == 0
    manifest = ET.parse(mobile / "android/src/main/AndroidManifest.xml")
    app = manifest.find("application")
    ns = "{http://schemas.android.com/apk/res/android}"
    for name in ["allowBackup", "usesCleartextTraffic"]:
        assert app.attrib[ns + name] == "false"
    assert app.find("receiver").attrib[ns + "exported"] == "false"
    assert {item.attrib[ns + "name"] for item in manifest.findall("uses-permission")} == {
        "android.permission.INTERNET", "android.permission.POST_NOTIFICATIONS"}
    print("Android package passed")

if which != "android":
    with zipfile.ZipFile(Path(os.environ.get("HOPAXIS_IOS_OUT", out)) / "HopAxis-unsigned.ipa") as ipa:
        assert ipa.testzip() is None
        prefix = "Payload/HopAxis.app/"
        info = plistlib.loads(ipa.read(prefix + "Info.plist"))
        assert info["CFBundleIdentifier"] == "io.hopaxis.mobile"
        assert "NSAppTransportSecurity" not in info
        assert info["DTPlatformName"] == "iphoneos"
        assert ipa.read(prefix + info["CFBundleExecutable"])[:4] == b"\xcf\xfa\xed\xfe"
        assert not any("_CodeSignature" in path or "mobileprovision" in path for path in ipa.namelist())
        assert not plistlib.loads(ipa.read(prefix + "PrivacyInfo.xcprivacy"))["NSPrivacyTracking"]
    print("iOS package passed")
