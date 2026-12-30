"""Build the reference Node unchanged or with only its three timing constants varied."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parents[2]
DEFAULT = ROOT / "bin/next-release/traffic"


def build(source, directory, version, arch):
    env = dict(os.environ, GOMAXPROCS="2", GOOS="linux", GOARCH=arch, CGO_ENABLED="0")
    directory.mkdir(parents=True, exist_ok=True)
    args = ["go", "build", "-p", "2", "-trimpath", "-buildvcs=false", "-o", str(directory/version)]
    if version in {"balanced", "save"}:
        original = source / "internal/node/node.go"
        data = original.read_text()
        period, meter, usage = (5, 30, 60) if version == "balanced" else (10, 60, 60)
        for old, new in [("nextSync = now.Add(2 * time.Second)", f"nextSync = now.Add({period} * time.Second)"),
                         ("return 30 * time.Second", f"return {usage} * time.Second"),
                         ("return 10 * time.Second", f"return {meter} * time.Second")]:
            assert data.count(old) == 1, old
            data = data.replace(old, new)
        target = directory / f"{version}_node.go"
        target.write_text(data)
        overlay = directory / f"{version}.overlay.json"
        overlay.write_text(json.dumps({"Replace": {str(original): str(target)}}))
        args.append("-overlay=" + str(overlay))
    else:
        assert version in {"old", "next", "agent", "fleet", "buffer"}
    helpers = {"agent": "agent.go", "fleet": "fleet/main.go", "buffer": "buffer/main.go"}
    args.append(str((Path(__file__).parent / helpers[version]).resolve()) if version in helpers else "./cmd/hopaxis")
    subprocess.run(args, env=env, cwd=source, check=True)
    print(version, hashlib.sha256((directory / version).read_bytes()).hexdigest(), flush=True)


if __name__ == "__main__":
    p = argparse.ArgumentParser()
    p.add_argument("--clean", type=Path, default=ROOT / "bin/next-release/clean")
    p.add_argument("--out", type=Path, default=DEFAULT)
    p.add_argument("--arch", choices=("arm64", "amd64"), default="arm64")
    p.add_argument("versions", nargs="+", choices=("old", "balanced", "save", "next", "agent", "fleet", "buffer"))
    args = p.parse_args()
    for v in args.versions:
        build(ROOT if v in {"next", "agent", "fleet", "buffer"} else args.clean.resolve(), args.out.resolve(), v, args.arch)
