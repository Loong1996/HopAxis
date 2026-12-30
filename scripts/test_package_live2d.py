#!/usr/bin/env python3
"""Offline v2.4.0 package tests. Standard library only, no downloaded assets."""
import json
from pathlib import Path
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory
import unittest
import zlib

import package_live2d as builder


class LocalArt(unittest.TestCase):
    def setUp(self):
        directory = TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        self.source = self.root/"library.json"
        self.output = self.root/"out.json"

        def chunk(kind, data):
            return (struct.pack(">I", len(data)) + kind + data
                    + struct.pack(">I", zlib.crc32(kind+data)))

        self.image = self.root/"test.png"
        self.image.write_bytes(b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", 1, 1, 8, 6, 0, 0, 0))
                               + chunk(b"IDAT", zlib.compress(b"\0\x01\x02\x03\xff")) + chunk(b"IEND", b""))
        self.entries = [{"character": "灯", "costume": color, "file": "test.png"} for color in ("蓝", "绿")]
        self.source.write_text(json.dumps({"looks": self.entries}))

    def cli(self, *extra, ok=True):
        args = [sys.executable, "-B", builder.__file__, "--library", str(self.source),
                "--out", str(self.output), "--attribution", "Local test"]
        r = subprocess.run(args + list(extra), capture_output=True, text=True, timeout=8)
        self.assertEqual(r.returncode == 0, ok, r.stderr)
        if ok:
            self.assertIn("SHA-256", r.stdout)

    def test_reproducible(self):
        self.cli()
        data = self.output.read_bytes()
        self.assertEqual(self.output.stat().st_mode & 0o077, 0)
        self.assertEqual(data, builder.pack(self.source, "Local test", library=True))
        self.assertNotIn("runtime", json.loads(data))
        self.cli(ok=False)
        self.cli("--check")
        self.output.write_bytes(data+b" ")
        self.cli("--check", ok=False)
        self.cli("--runtime", "script.js", ok=False)

    def test_reject_untrusted_files(self):
        (self.root/"link.png").symlink_to(self.image)
        (self.root/"bad.png").write_bytes(b"<svg><script/></svg>")
        for path in ["../test.png", "/test.png", ".a/b.png", "https://example.invalid/x.png",
                     "link.png", "a.js", "bad.png", "x//y.png", "data:image/png,x"]:
            with self.subTest(path=path):
                self.entries[0]["file"] = path
                self.source.write_text(json.dumps({"looks": self.entries}))
                with self.assertRaises(ValueError):
                    builder.pack(self.source, "test", library=True)
        self.source.write_text('{"looks":[],"looks":[]}')
        with self.assertRaises(ValueError):
            builder.pack(self.source, "test", library=True)

    def test_separate_sdk(self):
        model = self.root/"test.model3.json"
        (self.root/"x.moc3").write_bytes(b"MOC3 mock only")
        refs = {"Moc": "x.moc3", "Textures": ["test.png"]}
        model.write_text(json.dumps({"Version": 3, "FileReferences": refs}))
        self.entries[1]["file"] = model.name
        self.source.write_text(json.dumps({"looks": self.entries}))
        sdk = self.root/"stub.js"
        sdk.write_text("// offline simulation")
        flags = ["--cubism-core", str(sdk), "--pixi", str(sdk), "--display", str(sdk)]
        self.cli(*flags)
        self.cli(*flags, "--check")
        sidecar = self.root/"out.json.runtime.js"
        self.assertTrue(sidecar.read_bytes().startswith(builder.PREFIX))
        self.assertNotIn("runtime", json.loads(self.output.read_bytes()))
        sidecar.write_bytes(sidecar.read_bytes()+b"// changed")
        self.cli(*flags, "--check", ok=False)
        for extra in [{"Motions": {"Tap": [{"File": "x.json", "Sound": "s.wav"}]}},
                      {"Physics": "../x.json"}, {"Moc": "bad.js"}, {"Script": "x.js"}]:
            model.write_text(json.dumps({"Version": 3, "FileReferences": {**refs, **extra}}))
            with self.assertRaises(ValueError):
                builder.pack(model, "test")


if __name__ == "__main__":
    unittest.main()
