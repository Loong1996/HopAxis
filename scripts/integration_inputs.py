#!/usr/bin/env python3
"""Recover only the pinned, redistributable v2.2.0 inputs for an offline dev build."""
import argparse
import hashlib
import io
import json
from pathlib import Path
import tarfile
import tempfile


SUMS = "2dbae5106962dc7d7e854239e0b5e4a6e9ba31803e61f6c841be926f59539d39"
CA = "e9c7b63ee2623386e9b0a3ee32f499d01a8ea23dc83b8383ddff9f8e749543b7"
WANTED = {"realm", "gost", "LICENSE.realm", "LICENSE.gost"}


def digest(data):
    return hashlib.sha256(data).hexdigest()


def verified(path, pin, maximum):
    if path.is_symlink() or not path.is_file() or not 0 < path.stat().st_size <= maximum:
        raise ValueError("Expected regular v2.2.0 file: " + path.name)
    data = path.read_bytes()
    if digest(data) != pin:
        raise ValueError("Rejected v2.2.0 checksum for " + path.name)
    return data


def prepare(release, output):
    manifest = verified(release / "SHA256SUMS", SUMS, 8192).decode()
    checksums = {name: value for value, name in (r.split() for r in manifest.splitlines())}
    if output.is_symlink() or output.exists():
        raise ValueError("Use a new output directory")
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=output.parent) as tmp:
        stage = Path(tmp) / "inputs"
        stage.mkdir()
        for arch in ("arm64", "amd64", "armv7"):
            name = f"hopaxis-drivers-linux-{arch}.tar.gz"
            dest = stage / ("fetch-" + arch)
            dest.mkdir()
            data = verified(release / name, checksums[name], 32 << 20)
            with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as archive:
                if set(archive.getnames()) != WANTED or len(archive.getmembers()) != len(WANTED):
                    raise ValueError("Unexpected driver bundle")
                for item in archive:
                    if not item.isfile():
                        raise ValueError("Expected regular driver")
                    file = dest / item.name
                    file.write_bytes(archive.extractfile(item).read())
                    file.chmod(0o644 if item.name.startswith("LICENSE.") else 0o755)
            print("Verified", arch, "drivers and notices")
        name = "hopaxis-docker-linux-arm64.tar.gz"
        data = verified(release / name, checksums[name], 48 << 20)
        with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as archive:
            record, = json.load(archive.extractfile("manifest.json"))
            for ref in record["Layers"]:
                raw = archive.extractfile(ref).read()
                if ref != "blobs/sha256/" + digest(raw):
                    raise ValueError("Rejected image layer")
                with tarfile.open(fileobj=io.BytesIO(raw), mode="r|*") as layer:
                    for member in layer:
                        if member.name == "etc/ssl/certs/ca-certificates.crt" and member.isfile():
                            bundle = layer.extractfile(member).read()
                            if digest(bundle) != CA:
                                raise ValueError("Unexpected CA bundle")
                            with (stage / "ca-certificates.crt").open("xb") as out:
                                out.write(bundle)
        verified(stage / "ca-certificates.crt", CA, 1 << 20)
        stage.rename(output)
        print("Verified Debian public roots", CA)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("release", type=Path, help="local official v2.2.0 artifacts")
    parser.add_argument("output", type=Path, help="new directory for HOPAXIS_VERIFIED_DRIVERS and public CA bundle")
    args = parser.parse_args()
    prepare(args.release, args.output)
