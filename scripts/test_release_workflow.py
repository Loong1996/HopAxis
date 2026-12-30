#!/usr/bin/env python3
"""只在临时目录演练本地制品合并。需 PyYAML，不读取签名身份、不访问 GitHub。"""
import hashlib
from pathlib import Path
import subprocess
import tempfile

import yaml

ROOT = Path(__file__).resolve().parents[1]
JOBS = yaml.safe_load((ROOT / ".github/workflows/release.yml").read_text())["jobs"]


def payload(job, prefix):
    matching = [s["run"] for s in JOBS[job]["steps"] if s.get("name", "").startswith(prefix)]
    assert len(matching) == 1
    return matching[0]


def stage(signed=False, damage=None):
    with tempfile.TemporaryDirectory() as work:
        tmp = Path(work)
        dist, mobile = tmp / "dist", tmp / "mobile"
        dist.mkdir()
        mobile.mkdir()
        for name in ["HopAxis-unsigned.apk", "HopAxis-unsigned.ipa"] + (["HopAxis-android.apk"] if signed else []):
            (mobile / name).write_bytes(name.encode())
        (dist / "hopaxis-linux-arm64").write_bytes(b"fixture")
        (dist / "SHA256SUMS").write_text(hashlib.sha256(b"fixture").hexdigest() + "  hopaxis-linux-arm64\n")
        subprocess.run(["bash", "-ec", 'export SIGNED=' + ("success" if signed else "skipped") + '\n'
                        + payload("verify-mobile", "Prepare a manifest")], check=True, cwd=mobile)
        if damage == "mobile":
            (mobile / "HopAxis-unsigned.apk").write_bytes(b"replaced")
        if damage == "extra":
            (mobile / "HopAxis-android.apk").write_bytes(b"unexpected")
        if damage == "collision":
            (dist / "HopAxis-unsigned.ipa").write_bytes(b"collision")
        if damage == "server":
            (dist / "hopaxis-linux-arm64").write_bytes(b"replaced")
        p = subprocess.run(["bash", "-ec", payload("publish", "Check independent")],
                           cwd=tmp, capture_output=True, text=True)
        if damage:
            assert p.returncode, damage
            return
        assert p.returncode == 0, (p.stdout, p.stderr)
        table = dict(line.split("  ")[::-1] for line in (dist / "SHA256SUMS").read_text().splitlines())
        assert table == {f.name: hashlib.sha256(f.read_bytes()).hexdigest()
                         for f in dist.iterdir() if f.name != "SHA256SUMS"}
        assert ("HopAxis-android.apk" in table) == signed


def main():
    assert set(JOBS["publish"]["needs"]) == {"verify", "verify-mobile", "package"}
    assert all(not JOBS[name].get("needs") for name in ("verify", "package", "mobile"))
    assert JOBS["sign-android"]["if"] == "vars.HOPAXIS_ANDROID_CERT_SHA256 != ''"
    for job in JOBS.values():
        for step in job.get("steps", []):
            if "run" in step:
                subprocess.run(["bash", "-n"], input=step["run"], text=True, check=True)
    stage()
    stage(signed=True)
    for attack in ("mobile", "server", "extra", "collision"):
        stage(damage=attack)
    print("PASS 并行构建依赖、Shell、两种制品清单及四种异常拒绝")


if __name__ == "__main__":
    main()
