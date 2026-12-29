#!/usr/bin/env python3
"""Run with python3 -B scripts/openwrt_test.py. No router or privileges required."""
import io
import json
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest
from openwrt import FILES, build, check_elf


def unpack(data):
    with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as tar:
        for m in tar:
            assert m.uid == 0 and m.gid == 0 and m.mtime == 0
            assert m.name.startswith("./") and ".." not in Path(m.name).parts
        return {m.name[2:]: (tar.extractfile(m).read(), m.mode) for m in tar if m.isfile()}


class OpenWrtTests(unittest.TestCase):
    def test_package(self):
        for kind, arch in [("node", "x86_64"), ("luci", "all")]:
            args = kind, "2.1.0-1", arch, 0, b"mock"
            name, raw = build(*args)
            self.assertEqual(build(*args)[1], raw)
            package = unpack(raw)
            self.assertEqual(package["debian-binary"][0], b"2.0\n")
            ctrl = unpack(package["control.tar.gz"][0])
            files = unpack(package["data.tar.gz"][0])
            self.assertIn(("Architecture: " + arch).encode(), ctrl["control"][0])
            for path, (body, mode) in {**files, **ctrl}.items():
                if body.startswith(b"#!/bin/sh"):
                    self.assertEqual(mode, 0o755)
                    subprocess.run(["sh", "-n"], input=body, check=True)
                if path.endswith(".js"):
                    subprocess.run(["node", "--check"], input=body, check=True)
                if path.endswith(".json"):
                    json.loads(body)
            if kind == "node":
                self.assertNotIn(b"/etc/init.d/hopaxis", ctrl["postinst"][0])
                self.assertNotIn(b"token", files["etc/config/hopaxis"][0])
                self.assertEqual(files["usr/bin/hopaxis"], (b"mock",0o755))
            else:
                acl = json.loads(files["usr/share/rpcd/acl.d/luci-app-hopaxis.json"][0])["luci-app-hopaxis"]
                self.assertEqual(acl["read"]["ubus"], {"hopaxis": ["status"]})
                self.assertNotIn("file", json.dumps(acl))
                plugin = files["usr/libexec/rpcd/hopaxis"][0]
                methods = json.loads(subprocess.check_output(["sh", "-c", plugin, "rpc", "list"]))
                self.assertEqual(set(methods), {"status", "start", "stop", "restart", "enable", "disable"})
                p = subprocess.run(["sh", "-c", plugin, "rpc", "call", "other"])
                self.assertNotEqual(p.returncode, 0)
        self.assertRaises(ValueError, check_elf, b"invalid", "arm64", "x86_64")

    def test_service(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "node").mkdir()
            token = root / "enrollment-token"
            script = (FILES / "node/etc/init.d/hopaxis").read_text().replace("/etc/hopaxis", tmp)
            harness = """
extra_command() { :; }
config_load() { :; }
config_get() {
  case "$1" in
    controller) controller="$ctl";;
    node_id) node_id="$nid";;
    fingerprint) fingerprint="$pin";;
  esac
}
logger() { :; }
procd_open_instance() { :; }
procd_set_param() { echo "$@"; }
procd_close_instance() { :; }
"""
            def simulate(ctl="https://[::1]:9810", nid="test-01", pin="a"*64):
                return subprocess.run(["sh", "-c", harness+script+"\nstart_service"],
                    env={"ctl":ctl, "nid":nid, "pin":pin,"PATH":"/usr/bin:/bin"}, capture_output=True)
            self.assertNotEqual(simulate().returncode, 0)
            token.write_text("demo-private-token")
            r = simulate()
            self.assertEqual(r.returncode, 0)
            self.assertIn(b"/usr/bin/hopaxis node --data", r.stdout)
            self.assertIn(b"user hopaxis", r.stdout)
            self.assertNotIn(b"demo-private-token", r.stdout)
            for bad in ["http://example.org:9810","https://u:p@example.org:9810","https://example.org:0"]:
                self.assertNotEqual(simulate(ctl=bad).returncode,0)
            self.assertNotEqual(simulate(nid="bad id").returncode,0)
            self.assertNotEqual(simulate(pin="abcd").returncode,0)
            token.unlink()
            (root / "node/node.db").write_bytes(b"mock")
            self.assertEqual(simulate().returncode,0)


if __name__ == "__main__":
    unittest.main()

