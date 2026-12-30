#!/usr/bin/env python3
"""构建单独的 ForwardxWG 适配器与可离线还原的完整源码，默认不联网。"""
import argparse
import gzip
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parents[1]
REV = "379e6280278dbf686fe39f28cacbdb06767b091e"
UPSTREAM = f"https://raw.githubusercontent.com/poouo/Forwardx/{REV}/"
INPUTS = {
    "agent/forwardx_wireguard_bind.go": "e2bd8002dd3b00a932cf13346fb737ad4d0aefab51e7fabbbc4fc259890d21e2",
    "LICENSE": "0d96a4ff68ad6d4b6f1f30f713b18d5184912ba8dd389f86aa7710db079abcb0",
}
NAME = "hopaxis-forwardxwg-linux.tar.gz"
BUILD = """#!/bin/sh
set -eu
cd "$(dirname "$0")"
export GOWORK=off GOPROXY=off CGO_ENABLED=0 GOOS=linux GOFLAGS= GOTOOLCHAIN=local
mkdir -p ../bin
for arch in amd64 arm64 armv7; do
    export GOARCH="$arch" GOARM=7 GOAMD64=v1 GOARM64=v8.0
    if [ "$arch" = armv7 ]; then GOARCH=arm; fi
    go build -mod=vendor -buildvcs=false -trimpath -ldflags '-s -w -buildid=' -o "../bin/forwardxwg-$arch" .
done
"""
NOTICE = f"""HopAxis ForwardxWG companion · AGPL-3.0-only

This optional standalone executable is a separate program. It contains
the unmodified ForwardX network binding from commit {REV}
and the HopAxis adapter entry point. Its complete source, build script
and vendored Go dependencies with their notices are in source/.
The original work and its license are available at
https://github.com/poouo/Forwardx/tree/{REV}
See LICENSE for the full GNU Affero General Public License v3.
The Go runtime notice is included in source/LICENSE-Go.

独立适配组件。内含未改动的上游绑定实现和单独的 HopAxis 适配入口。
完整源码及依赖保存在 source/ 目录。使用 go.mod 指定的 Go 工具链，
运行 sh source/build.sh 可离线重建三种架构。分发时请保留许可和源码，
并向网络用户提供对应源码。此包不包含 FXP、用户密钥或任何主机配置。
"""


def digest(f):
    with f.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest() if hasattr(hashlib, "file_digest") else hashlib.sha256(stream.read()).hexdigest()


def stage(path, src, input_dir):
    dst = src / Path(path).name
    if input_dir is None:
        subprocess.run(["curl", "-q", "-fsS", "--proto", "=https", "--max-redirs", "0",
                        "--retry", "3", "--connect-timeout", "10", "--max-time", "60", "--max-filesize",
                        "131072", "-o", dst, UPSTREAM + path], check=True, stdin=subprocess.DEVNULL)
    else:
        original = input_dir / dst.name
        if original.is_symlink() or not original.is_file() or original.stat().st_size > 131072:
            raise SystemExit("需要可信的本地上游文件 " + dst.name)
        shutil.copyfile(original, dst)
    if digest(dst) != INPUTS[path]:
        raise SystemExit("上游文件摘要不匹配 " + dst.name)


def package(output, input_dir):
    with tempfile.TemporaryDirectory(prefix="hopaxis-fxwg-") as temp:
        root = Path(temp) / "forwardxwg"
        src = root / "source"
        src.mkdir(parents=True)
        for path in INPUTS:
            stage(path, src, input_dir)
        shutil.copyfile(src / "LICENSE", root / "LICENSE")
        shutil.copyfile(ROOT / "licenses/LICENSE-Go", src / "LICENSE-Go")
        shutil.copyfile(ROOT / "integrations/forwardxwg/adapter.go.in", src / "adapter.go")
        shutil.copyfile(ROOT / "go.sum", src / "go.sum")
        (src / "go.mod").write_text("module github.com/Loong1996/HopAxis/integrations/forwardxwg\n" +
                                    (ROOT / "go.mod").read_text().split("\n", 1)[1])
        (src / "build.sh").write_text(BUILD)
        (root / "README.txt").write_text(NOTICE)
        # Use only the module cache already verified for the host build.
        env = dict(os.environ, GOWORK="off", GOPROXY="off", GOFLAGS="", CGO_ENABLED="0")
        subprocess.run(["go", "mod", "vendor"], cwd=src, env=env, check=True)
        # Use the selected Go binary even when the caller relies on
        # GOTOOLCHAIN to select a version different from its launcher.
        goroot = subprocess.check_output(["go", "env", "GOROOT"], cwd=src, env=env, text=True).strip()
        env["PATH"] = str(Path(goroot) / "bin") + os.pathsep + env["PATH"]
        subprocess.run(["sh", "build.sh"], cwd=src, env=env, check=True)
        listing = []
        for f in sorted(root.rglob("*")):
            if f.is_symlink() or not (f.is_dir() or f.is_file()):
                raise SystemExit("打包目录含非常规文件")
            if f.is_file():
                listing.append(f"{digest(f)}  {f.relative_to(root)}\n")
        (root / "SHA256SUMS").write_text("".join(listing))
        output.mkdir(parents=True, exist_ok=True)
        dest = output / NAME
        with dest.open("xb") as raw, gzip.GzipFile(fileobj=raw, mode="wb", filename="", mtime=0) as gz:
            with tarfile.open(fileobj=gz, mode="w", format=tarfile.PAX_FORMAT) as archive:
                for f in sorted(root.rglob("*")):
                    if not f.is_file():
                        continue
                    info = tarfile.TarInfo(str(f.relative_to(root.parent)))
                    info.mode = 0o755 if f.parent.name == "bin" or f.name == "build.sh" else 0o644
                    info.size = f.stat().st_size
                    with f.open("rb") as stream:
                        archive.addfile(info, stream)
        print(digest(dest), dest)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", type=Path, required=True)
    source = parser.add_mutually_exclusive_group(required=True)
    source.add_argument("--input", type=Path, help="含已核验上游文件及 LICENSE 的目录")
    source.add_argument("--download", action="store_true", help="从固定提交获取并核对两份输入")
    args = parser.parse_args()
    package(args.out, args.input)
