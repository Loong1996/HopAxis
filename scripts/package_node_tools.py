#!/usr/bin/env python3
"""Create a small, independently verified Stream and ForwardxWG runtime.

The official nginx image is never started. The OCI index, individual architecture manifests
and each extracted file are pinned. No shell, package manager or system directory is
copied. The same flat archive is used by Linux installs and Docker builds.
"""
import argparse
import gzip
import hashlib
import io
import json
from pathlib import Path
import subprocess
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parents[1]
INDEX = "nginx@sha256:83cc137be6094da4a311e2882a048eb15d463ff06250f4c05dd611d27468bdce"
# Child manifests from the immutable INDEX above. Classic Docker stores a
# single image per canonical digest, so pulling the index for a second
# platform in the same daemon would overwrite the first one's digest.
MANIFESTS = {
    "amd64": "sha256:e34b30a4e3653605a212b827a52133b54fb40b187547e5899ecd5f0cbe5f9e90",
    "arm64": "sha256:5cb308c346c6d2bea51b7d4b71c2a60833d97925e5460a9eb18d656016aa9559",
    "armv7": "sha256:d32c780dd19371aa7d2a7a83903670a361c5f6e071f38df56c2cfba253fd3020",
}
PINS = json.loads((ROOT / "scripts/stream-pins.json").read_text())
NOTICE = """HopAxis optional standalone node programs

Nginx 1.30.9 with the Stream module, musl 1.2.6, OpenSSL 3.5.10,
PCRE2 10.49 and zlib 1.3.2 or 1.4 from the official nginx Alpine image.
Image index: %s
https://hub.docker.com/_/nginx

ForwardxWG is an independent, separately licensed program. Its complete
corresponding source, dependency notices, build script and license are in
hopaxis-forwardxwg-linux.tar.gz from this same release.
https://github.com/Loong1996/HopAxis/releases/download/%s/hopaxis-forwardxwg-linux.tar.gz
"""


def sha(data):
    return hashlib.sha256(data).hexdigest()


def nginx_image(arch, archive):
    platform = "linux/" + ("arm/v7" if arch == "armv7" else arch)
    image = "nginx@" + MANIFESTS[arch]
    subprocess.run(["docker", "pull", "--platform", platform, image], check=True)
    cid = subprocess.check_output(["docker", "create", "--pull=never", "--network", "none", "--platform",
                                   platform, "--entrypoint", "/usr/sbin/nginx", image, "-V"], text=True).strip()
    try:
        subprocess.run(["docker", "export", "--output", archive, cid], check=True)
    finally:
        subprocess.run(["docker", "rm", cid], check=True)


def payload(arch, archive, companion, version):
    notices = [(NOTICE % (INDEX, version)).encode()]
    files = {}
    with tarfile.open(archive, "r:") as image:
        for path, pin in PINS[arch].items():
            data = image.extractfile(path).read(16 << 20)
            if sha(data) != pin:
                raise ValueError("unpinned node dependency: " + path)
            if path.endswith("/COPYRIGHT"):
                notices.append(data)
            elif path.startswith("lib/ld-musl-"):
                files["ha-musl"] = data
            elif path == "usr/sbin/nginx":
                if b"--with-stream_ssl_module" not in data:
                    raise ValueError("missing Stream TLS module")
                files["ha-nginx"] = data
            else:
                files[Path(path).name] = data
    for name in ("musl", "openssl", "pcre2", "zlib"):
        notices.append((ROOT / "licenses" / ("stream-" + name + "-LICENSE")).read_bytes())
    with tarfile.open(companion, "r:gz") as tgz:
        name = "bin/forwardxwg-" + arch
        data = tgz.extractfile("forwardxwg/" + name).read()
        checks = tgz.extractfile("forwardxwg/SHA256SUMS").read().decode().splitlines()
        if [line.split() for line in checks if line.split()[-1] == name] != [[sha(data), name]]:
            raise ValueError("invalid companion")
        files["ha-forwardxwg"] = data
        for path in ("README.txt", "LICENSE", "source/LICENSE-Go"):
            notices.append(tgz.extractfile("forwardxwg/" + path).read())
    files["NOTICE-runtime"] = b"\n\n".join(notices)
    files["runtime.sha256"] = "".join(sha(files[n]) + "  " + n + "\n" for n in sorted(files)).encode()
    return files


def write(files, package, directory):
    directory.mkdir(mode=0o755)
    with package.open("xb") as dst, gzip.GzipFile(filename="", mode="wb", fileobj=dst, mtime=0) as gz, \
            tarfile.open(fileobj=gz, mode="w") as tar:
        for name, data in sorted(files.items()):
            entry = tarfile.TarInfo(name)
            entry.size = len(data)
            entry.mode = 0o755 if name.startswith("ha-") else 0o644
            tar.addfile(entry, io.BytesIO(data))
            target = directory / name
            target.write_bytes(data)
            target.chmod(entry.mode)


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("--arch", choices=sorted(PINS), required=True)
    cli.add_argument("--version", required=True)
    cli.add_argument("--out", required=True, type=Path)
    cli.add_argument("--directory", required=True, type=Path)
    cli.add_argument("--images", type=Path, help="use verified local per-arch Docker exports, never pull")
    args = cli.parse_args()
    with tempfile.TemporaryDirectory() as work:
        path = (args.images or Path(work)) / (args.arch + ".tar")
        if args.images is None:
            nginx_image(args.arch, path)
        files = payload(args.arch, path, args.out / "hopaxis-forwardxwg-linux.tar.gz", args.version)
        write(files, args.out / f"hopaxis-tools-linux-{args.arch}.tar.gz", args.directory)
