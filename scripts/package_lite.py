#!/usr/bin/env python3
"""独立构建精简 Linux 控制器及可按需安装的原生服务。使用已核验的本地依赖。"""
import argparse
import gzip
import hashlib
import io
import os
from pathlib import Path
import re
import shutil
import subprocess
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parents[1]
ARCHES = ("amd64", "arm64", "armv7")
COMPONENTS = ("dns", "notifications", "assistant")
PIN = "github.com/Loong1996/HopAxis/v2/internal/nativepack.Pins"


def digest(path):
    with path.open("rb") as f:
        h = hashlib.sha256()
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
        return h.hexdigest()


def package(output, version, architecture):
    env = dict(os.environ, GOWORK="off", GOFLAGS="", CGO_ENABLED="0", GOPROXY="off", GOOS="linux",
               GOARCH="arm" if architecture == "armv7" else architecture, GOARM="7",
               GOAMD64="v1", GOARM64="v8.0")
    flags = f"-s -w -buildid= -X main.version={version}"

    def build(dst, cmd, pins=""):
        args = ["go", "build", "-trimpath", "-buildvcs=false", "-mod=readonly"]
        ld = flags
        if pins:
            args += ["-tags", "hopaxis_lite"]
            ld += f" -X {PIN}={pins}"
        subprocess.run([*args, "-ldflags", ld, "-o", dst, "./cmd/" + cmd], cwd=ROOT, env=env, check=True)

    files = []
    with tempfile.TemporaryDirectory(prefix="hopaxis-pack-") as temp:
        base = Path(temp)
        parts = [version, architecture]
        for name in COMPONENTS:
            src = base / name
            build(src, "module-" + name)
            parts.append(digest(src))
            target = base / f"hopaxis-module-{name}-linux-{architecture}.gz"
            with src.open("rb") as r, target.open("xb") as raw:
                with gzip.GzipFile(fileobj=raw, mode="wb", filename="", mtime=0, compresslevel=6) as writer:
                    shutil.copyfileobj(r, writer)
            files.append(target)
        host = base / ("hopaxis-lite-linux-" + architecture)
        build(host, "hopaxis", ",".join(parts))
        files.append(host)
        sums = "".join(f"{digest(f)}  {f.name}\n" for f in files).encode()
        bundle = base / f"hopaxis-lite-bundle-linux-{architecture}.tar.gz"
        with bundle.open("xb") as raw, gzip.GzipFile(fileobj=raw, mode="wb", filename="", mtime=0,
                                                    compresslevel=3) as gz:
            with tarfile.open(fileobj=gz, mode="w") as tar:
                for file in files + [ROOT / "docs/lite.md", ROOT / "install.sh", ROOT / "deploy/systemd/hopaxis-controller.service",
                                     *sorted((ROOT / "licenses").iterdir())]:
                    if not file.is_file() or file.is_symlink():
                        raise ValueError("需要普通文件 " + str(file))
                    name = ("licenses/" if file.parent.name == "licenses" else "") + file.name
                    info = tarfile.TarInfo(name)
                    info.size = file.stat().st_size
                    info.mode = 0o755 if file == host or file.name == "install.sh" else 0o644
                    with file.open("rb") as stream:
                        tar.addfile(info, stream)
                    if file not in files:
                        sums += f"{digest(file)}  {name}\n".encode()
                manifest = tarfile.TarInfo("SHA256SUMS")
                manifest.size = len(sums)
                tar.addfile(manifest, io.BytesIO(sums))
        for f in files + [bundle]:
            dst = output / f.name
            with f.open("rb") as src, dst.open("xb") as target:
                shutil.copyfileobj(src, target)
            if f == host:
                dst.chmod(0o755)
            print(digest(dst), dst.name, dst.stat().st_size, flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--version", required=True)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--arch", choices=ARCHES)
    opt = parser.parse_args()
    if not re.fullmatch(r"dev|v2\.(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})", opt.version):
        parser.error("版本须为 dev 或 v2.x.y")
    opt.out.mkdir(parents=True, exist_ok=True)
    for arch in ((opt.arch,) if opt.arch else ARCHES):
        package(opt.out, opt.version, arch)
