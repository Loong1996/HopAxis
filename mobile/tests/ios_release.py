#!/usr/bin/env python3
"""Check iOS-only release policy and metadata of an existing unsigned build."""
import argparse
import os
from pathlib import Path
import plistlib
import subprocess
import tempfile
import zipfile

mobile = Path(__file__).resolve().parents[1]
out = Path(os.environ.get("HOPAXIS_IOS_OUT", mobile.parent / "bin/mobile"))
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--version", required=True, type=lambda value: value.removeprefix("v"))
parser.add_argument("--build", required=True)
args = parser.parse_args()

with tempfile.TemporaryDirectory() as tmp:
    check = Path(tmp) / "check"
    subprocess.run(["swiftc", mobile / "ios/Mobile.swift", mobile / "tests/ios_mobile.swift",
                    "-o", check], check=True)
    subprocess.run([check], check=True)
    for flags in [["--version", "v2.10"], ["--version", "2.01.0"], ["--version", "v2.1.1\nbad"],
                  ["--version", "v2.1.0-rc1"], ["--version", "v2.1.0", "--version", "v2.2.0"],
                  ["--build", "0"], ["--build", "-1"], ["--build", "1 CODE_SIGNING_ALLOWED=YES"],
                  ["--build"], ["--sign"]]:
        result = subprocess.run([mobile / "ios/build.sh", "device", *flags], capture_output=True,
                                env=dict(os.environ, HOPAXIS_IOS_OUT=tmp))
        assert result.returncode == 2 and b"usage:" in result.stderr, flags

with zipfile.ZipFile(out / "HopAxis-unsigned.ipa") as ipa:
    assert ipa.testzip() is None
    app = "Payload/HopAxis.app/"
    info = plistlib.loads(ipa.read(app + "Info.plist"))
    assert info["CFBundleShortVersionString"] == args.version and info["CFBundleVersion"] == args.build
    assert info["MinimumOSVersion"] == "15.4" and info["DTPlatformName"] == "iphoneos"
    assert not any("_CodeSignature" in name or "mobileprovision" in name for name in ipa.namelist())
    assert "NSAppTransportSecurity" not in info and ipa.getinfo(app + "Assets.car").file_size > 0
    for key in ["CFBundleIcons", "CFBundleIcons~ipad"]:
        icons = info[key]
        assert icons["CFBundlePrimaryIcon"]["CFBundleIconName"] == "AppIcon"
        assert set(icons["CFBundleAlternateIcons"]) == {"Tide", "Iris", "Copper", "GlacierNight", "TideNight", "IrisNight", "CopperNight"}
print(f"iOS unsigned release {args.version} ({args.build}), iOS 15.4 and iPhone/iPad icon declarations passed")
