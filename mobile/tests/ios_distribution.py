#!/usr/bin/env python3
"""Exercise local-only export with fake metadata. No keychain, profile or Apple account access."""
import contextlib
from datetime import datetime, timedelta, timezone
import hashlib
import io
from pathlib import Path
import plistlib
import sys
import tempfile
from unittest.mock import patch

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "ios"))
import distribute


team = "EXAMPLE123"
bundle = "io.hopaxis.test"
profile = "11111111-2222-3333-4444-555555555555"
certificate = hashlib.sha1(b"synthetic").hexdigest().upper()
base = ["distribute.py", "--team", team, "--bundle", bundle, "--profile", profile,
        "--certificate", certificate, "--version", "v2.10.8", "--build", "42", "--method"]
rights = {"application-identifier": team + "." + bundle, "com.apple.developer.team-identifier": team}
provision = dict(UUID=profile, ProvisionedDevices=["test-device"], TeamIdentifier=[team],
                 DeveloperCertificates=[b"synthetic"], Entitlements=dict(rights),
                 ExpirationDate=datetime.now(timezone.utc).replace(tzinfo=None) + timedelta(days=2))


def command(argv, **kwargs):
    assert kwargs.get("check") and "-allowProvisioningUpdates" not in argv
    if argv[0] == "xcodebuild" and argv[-1] == "archive":
        assert "CODE_SIGN_STYLE=Manual" in argv and "CODE_SIGN_IDENTITY=" + certificate in argv
        assert "MARKETING_VERSION=2.10.8" in argv and "CURRENT_PROJECT_VERSION=42" in argv
        argv[argv.index("-archivePath") + 1].mkdir()
    elif argv[:2] == ["xcodebuild", "-exportArchive"]:
        target = argv[-1]
        target.mkdir()
        (target / "HopAxis.ipa").write_bytes(b"test archive")
    elif argv[0] == "ditto":
        app = argv[-1] / "Payload/HopAxis.app"
        app.mkdir(parents=True)
        (app / "Info.plist").write_bytes(plistlib.dumps(dict(
            CFBundleIdentifier=bundle, CFBundleVersion="42", CFBundleShortVersionString="2.10.8",
            DTPlatformName="iphoneos")))
    elif "--extract-certificates" in argv:
        (kwargs["cwd"] / "codesign0").write_bytes(b"synthetic")
    else:
        assert argv[:4] == ["codesign", "--verify", "--deep", "--strict"]


def metadata(argv):
    if argv[0] == "codesign":
        return plistlib.dumps(rights)
    assert argv[:3] == ["security", "cms", "-D"]
    return plistlib.dumps(provision)


with tempfile.TemporaryDirectory() as tmp, patch.object(distribute.subprocess, "run", side_effect=command) as run, \
        patch.object(distribute.subprocess, "check_output", side_effect=metadata) as inspect:
    for method in ["release-testing", "app-store-connect"]:
        with patch.object(sys, "argv", base + [method]), contextlib.redirect_stdout(io.StringIO()) as out:
            distribute.main()
        options = plistlib.loads(out.getvalue().encode())
        assert options["destination"] == "export" and options["method"] == method
        assert options["signingStyle"] == "manual" and options["uploadSymbols"] is False
        assert options["provisioningProfiles"] == {bundle: profile}
    run.assert_not_called()
    inspect.assert_not_called()
    dest = Path(tmp) / "export"
    argv = base + ["release-testing", "--export-to", str(dest)]
    with patch.object(sys, "argv", argv):
        for invalid in [dict(ExpirationDate=datetime(2000, 1, 1)), dict(DeveloperCertificates=[b"wrong"]),
                        dict(ProvisionedDevices=[]), dict(TeamIdentifier=["OTHER12345"]),
                        dict(ProvisionsAllDevices=True), dict(Entitlements={"get-task-allow": True}),
                        dict(UUID="wrong")]:
            with patch.dict(provision, invalid):
                try:
                    distribute.main()
                    raise AssertionError("accepted mismatched profile")
                except SystemExit:
                    assert not dest.exists()
        rights["get-task-allow"] = True
        try:
            distribute.main()
            raise AssertionError("debug signing accepted")
        except SystemExit:
            assert not dest.exists()
        rights["get-task-allow"] = False
        distribute.main()
        assert (dest / "SHA256SUMS").read_text().startswith(hashlib.sha256(b"test archive").hexdigest())
        try:
            distribute.main()
            raise AssertionError("overwrote existing output")
        except SystemExit:
            pass
    store = Path(tmp) / "store"
    with patch.object(sys, "argv", base + ["app-store-connect", "--export-to", str(store)]), \
            patch.dict(provision, {"ProvisionedDevices": []}):
        distribute.main()
        assert (store / "HopAxis.ipa").is_file()
print("iOS signing plan, simulated exports, profile/identity checks and overwrite protection passed")
