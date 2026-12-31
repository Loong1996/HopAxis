#!/usr/bin/env python3
"""只在临时目录演练制品合并和镜像发布重试。需 PyYAML，不读取签名身份、不访问 GitHub。"""
import hashlib
import os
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


def push_images(failure, attempts, publish):
    # Stub the entire Docker client. Never use a registry or real credentials.
    stub = r'''
    export GH_TOKEN=temporary GITHUB_ACTOR=fixture GITHUB_REF_NAME=v2.10.0 RUNNER_TEMP="$PWD"
    function docker() {
      case "$1" in
        login|load) cat >/dev/null ;;
        tag) ;;
        push)
          echo "$2" >> pushes
          if [[ "$2" == *-amd64 && $(wc -l < pushes) -le $FAIL_COUNT ]]; then
            echo "$ERROR" >&2
            return 1
          fi
          ;;
        buildx)
          if [[ "$3" == create ]]; then echo "$*" >> published; fi
          ;;
        *) exit 1 ;;
      esac
    }
    function sleep() { echo "$1" >> delays; }
    function jq() { cat >/dev/null; }
'''
    with tempfile.TemporaryDirectory() as work:
        tmp = Path(work)
        files = [f"hopaxis-docker-linux-{a}.tar.gz" for a in ("amd64", "arm64", "armv7")]
        for name in files:
            (tmp / name).write_bytes(b"example")
        (tmp / "SHA256SUMS").write_text("".join(
            f"{hashlib.sha256(b'example').hexdigest()}  {name}\n" for name in files))
        p = subprocess.run(["bash", "-ec", stub + payload("publish", "Publish multi-architecture")],
                           cwd=tmp, env={"ERROR": failure, "FAIL_COUNT": str(attempts), "PATH": os.environ["PATH"]},
                           capture_output=True, text=True)
        assert (p.returncode == 0) == publish, (p.stdout, p.stderr)
        pushes = (tmp / "pushes").read_text().splitlines()
        tag = "ghcr.io/loong1996/hopaxis:2.10.0-"
        count = min(attempts + 1, 3) if "blob unknown" in failure else 1
        assert pushes == [tag + "amd64"] * count + ([tag + "arm64", tag + "armv7"] if publish else [])
        assert (tmp / "published").exists() == publish
        delays = tmp / "delays"
        assert (delays.read_text().splitlines() if delays.exists() else []) == ["5", "10"][:count - 1]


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
    for n in (0, 1, 2, 3):
        push_images("error from registry: blob unknown to registry - sha256:fixture", n, n < 3)
    push_images("denied: permission error", 1, False)
    print("PASS GHCR 临时缺层重试、重试上限与权限拒绝")
    print("PASS 并行构建依赖、Shell、两种制品清单及四种异常拒绝")


if __name__ == "__main__":
    main()
