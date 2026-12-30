#!/usr/bin/env python3
"""Compile a disposable simulator bundle with the actual Panel and a test scene delegate."""
import pathlib
import platform
import plistlib
import socket
import subprocess
import sys
import tempfile
import uuid


device = str(uuid.UUID(sys.argv[1])).upper()
ios = pathlib.Path(__file__).resolve().parents[1] / "ios"
bundle = "io.hopaxis.test.sessions." + uuid.uuid4().hex
module = "HopAxisSessionTest"


def listen(server):
    # Keep the socket open without completing TLS. The test never needs a trusted server.
    server.bind(("127.0.0.1", 0))
    server.listen()
    return f"https://127.0.0.1:{server.getsockname()[1]}"


with tempfile.TemporaryDirectory() as tmp, socket.socket() as a, socket.socket() as b:
    app = pathlib.Path(tmp) / (module + ".app")
    app.mkdir()
    (app / "portal-summary.js").write_bytes((ios.parent / "portal-summary.js").read_bytes())
    info = plistlib.loads((ios / "Info.plist").read_bytes())
    info.update(CFBundleIdentifier=bundle, CFBundleExecutable=module, CFBundleName=module,
                CFBundleVersion="1", CFBundleShortVersionString="1.0")
    scenes = info["UIApplicationSceneManifest"]["UISceneConfigurations"]
    scenes["UIWindowSceneSessionRoleApplication"][0]["UISceneDelegateClassName"] = module + ".SessionTest"
    (app / "Info.plist").write_bytes(plistlib.dumps(info))
    sdk = subprocess.check_output(["xcrun", "--sdk", "iphonesimulator", "--show-sdk-path"], text=True).strip()
    subprocess.run(["xcrun", "--sdk", "iphonesimulator", "swiftc", "-sdk", sdk,
                    "-target", platform.machine() + "-apple-ios15.4-simulator",
                    "-module-name", module, "-module-cache-path", tmp + "/modules", ios / "App.swift",
                    ios / "Controller.swift", ios / "Mobile.swift", pathlib.Path(__file__).with_suffix(".swift"),
                    "-o", app / module], check=True)
    subprocess.run(["xcrun", "simctl", "install", device, app], check=True, timeout=60)
    try:
        result = subprocess.run(["xcrun", "simctl", "launch", "--console", device, bundle,
                                 listen(a), listen(b)], check=True, timeout=75, stdout=subprocess.PIPE, text=True)
        print(result.stdout)
        assert "PASS: isolated A-B-A" in result.stdout
    finally:
        subprocess.run(["xcrun", "simctl", "uninstall", device, bundle], check=True, timeout=60)
