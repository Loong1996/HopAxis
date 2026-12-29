#!/usr/bin/env python3
"""Run locally built dev images under temporary tags without replacing hopaxis:dev."""

import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import tarfile
import tempfile

from test_offline_bundle import check, entries, file_hash, manifest, verify

PLATFORMS = {"arm64": "linux/arm64", "amd64": "linux/amd64", "armv7": "linux/arm/v7"}


def docker(*args, optional=False):
    result = subprocess.run(["docker", *args], check=not optional, capture_output=True,
                            text=True, timeout=120)
    return result.stdout.strip()


def isolated_copy(source, destination, tag):
    """Replace only outer tags. Do not modify archived manifests, image layers or config blobs."""
    with tarfile.open(source, "r|gz") as tar:
        parts = {name: f.read() for name, f in entries(tar)}
    for name, raw in parts.items():
        if name not in {"manifest.json", "index.json", "oci-layout"}:
            check(name == "blobs/sha256/" + hashlib.sha256(raw).hexdigest(),
                  "unexpected Docker metadata or damaged blob")
    index = json.loads(parts["index.json"])
    item, = index["manifests"]
    labels = item["annotations"]
    check(labels["io.containerd.image.name"] == "docker.io/library/hopaxis:dev" and
          labels["org.opencontainers.image.ref.name"] == "dev", "unexpected image reference")
    labels["io.containerd.image.name"] = "docker.io/library/" + tag
    labels["org.opencontainers.image.ref.name"] = tag.split(":")[1]
    parts["index.json"] = json.dumps(index).encode()
    record, = json.loads(parts["manifest.json"])
    check(record["RepoTags"] == ["hopaxis:dev"], "unexpected Docker tag")
    record["RepoTags"] = [tag]
    parts["manifest.json"] = json.dumps([record]).encode()

    def blob(digest):
        algo, sha = digest.split(":")
        check(algo == "sha256", "unexpected content address")
        return "blobs/sha256/" + sha

    # Keep the manifest selected by a containerd store in sync with the
    # layer and binary checks performed on manifest.json for a classic store.
    image = json.loads(parts[blob(item["digest"])])
    config = image["config"]["digest"]
    check(blob(config) == record["Config"] and
          [blob(layer["digest"]) for layer in image["layers"]] == record["Layers"],
          "OCI and Docker manifests disagree")
    with tarfile.open(destination, "w") as tar:
        for name, data in parts.items():
            meta = tarfile.TarInfo(name)
            meta.size, meta.mode = len(data), 0o600
            tar.addfile(meta, io.BytesIO(data))
    return {item["digest"], config}


def run_image(source, arch, platform):
    tag = "hopaxis-check-" + secrets.token_hex(10) + ":" + arch

    def image_id():
        return docker("image", "inspect", "--format", "{{.Id}}", tag, optional=True)

    with tempfile.TemporaryDirectory(prefix="hopaxis-verify-") as tmp:
        private = Path(tmp) / "image.tar"
        expected = isolated_copy(source, private, tag)
        check(not image_id(), "temporary Docker tag already exists")
        try:
            docker("image", "load", "-i", str(private))
            check(image_id() in expected, "unexpected local Docker image ID")
            base = ["run", "--rm", "--pull=never", "--platform=" + platform, "--network=none",
                    "--read-only", "--security-opt=no-new-privileges", "--cap-drop=ALL",
                    "--memory=384m", "--pids-limit=128", "--tmpfs=/data:uid=65532,gid=65532,mode=0700"]
            check(docker(*base, tag, "version") == "dev", "unexpected program version")
            for program, option in (("realm", "--version"), ("gost", "-V")):
                version = docker(*base, "--entrypoint=/usr/local/bin/" + program, tag, option)
                check(program in version.lower(), "unexpected driver output")
            print("PASS", platform, "image ID, HopAxis, Realm and GOST", flush=True)
            subprocess.run([sys.executable, "-uB", Path(__file__).with_name("test_docker.py"), "--image", tag],
                           env=dict(os.environ, DOCKER_DEFAULT_PLATFORM=platform), check=True, timeout=360)
            print("PASS", platform, "enrollment, TLS forwarding, restart and restore", flush=True)
        finally:
            if image_id() in expected:
                docker("image", "rm", tag)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    parser.add_argument("--sha256", required=True, help="通过可信渠道核对的开发版 SHA256SUMS 摘要")
    parser.add_argument("--arch", choices=PLATFORMS, action="append", help="可重复指定，默认运行三种架构")
    args = parser.parse_args()
    if not __debug__ or os.environ.get("DOCKER_HOST"):
        parser.error("请使用普通 Python 和本机 Docker 环境")
    root = args.directory.resolve(strict=True)
    verify(root, args.sha256)
    data = (root / "SHA256SUMS").read_bytes()
    check(hashlib.sha256(data).hexdigest() == args.sha256.lower(), "changed manifest")
    hashes = manifest(data)
    endpoint = docker("context", "inspect", "--format", '{{(index .Endpoints "docker").Host}}')
    check(endpoint.startswith("unix:///"), "requires a local Docker Unix socket")
    for arch in dict.fromkeys(args.arch or PLATFORMS):
        path = root / f"hopaxis-docker-linux-{arch}.tar.gz"
        check(file_hash(path) == hashes[path.name], "changed image archive")
        run_image(path, arch, PLATFORMS[arch])


if __name__ == "__main__":
    try:
        main()
    except (ValueError, OSError, KeyError, tarfile.TarError, subprocess.SubprocessError) as exc:
        sys.exit(f"FAIL {exc}")
