#!/usr/bin/env python3
"""Package a single dev Docker image and the same controller bootstrap for offline Linux."""
import argparse
import hashlib
from pathlib import Path
import re
import tempfile

TEMPLATE = r'''
# Offline media only. The package signature or SHA-256 must be checked before
# running this file. Only the host bootstrap calls the local Docker CLI.
kit() {
    local file=${BASH_SOURCE[0]:-} action_name
    export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
    if [[ -z $file || ! -f $file || -L $file ]]; then
        printf '%s\n' 'Download this .run file first, then run it with Bash.' >&2
        return 1
    fi
    if (($#==0)); then set -- install --language zh-CN; fi
    action_name=$1
    case $action_name in
        status|help|--help|-h) panel_main "$@"; return;;
        verify|install) ;;
        *) help_panel >&2; return 2;;
    esac
    if [[ $(stat -c %s -- "$file") != @TOTAL@ ]]; then
        printf '%s\n' '离线安装文件不完整。Incomplete offline installer.' >&2
        return 1
    fi
    payload=$(mktemp -d /tmp/hopaxis-kit.XXXXXXXX)
    trap 'rm -rf -- "$payload"' EXIT
    trap 'exit 1' HUP INT TERM
    cat > "$payload/SHA256SUMS" <<'HOPAXIS_KIT_MANIFEST'
@MANIFEST@
HOPAXIS_KIT_MANIFEST
    tail -c +@OFFSET@ -- "$file" > "$payload/@IMAGE@"
    if ! file_ok "$payload/SHA256SUMS" 1048576 "@PIN@" || ! file_ok "$payload/@IMAGE@" 1073741824 "@HASH@"; then
        printf '%s\n' '离线文件校验失败。Invalid offline payload.' >&2
        return 1
    fi
    if [[ $action_name == verify ]]; then
        printf '%s\n' "OK  @IMAGE@  @HASH@"
    else
        # Keep the wrapper's cleanup separate from the bootstrap's private stage.
        (panel_main "$@" --version dev --sha256 "@PIN@" --offline "$payload")
    fi
    rm -rf -- "$payload"
    trap - EXIT HUP INT TERM
}
kit "$@"; exit $?
'''


def sha(data):
    return hashlib.sha256(data).hexdigest()


def header(script, manifest, image, digest, length):
    invocation = b'panel_main "$@"\n'
    if not script.endswith(invocation):
        raise ValueError("Review the controller bootstrap invocation")
    wrapper = TEMPLATE.replace("@PIN@", sha(manifest)).replace("@IMAGE@", image).replace("@HASH@", digest)
    wrapper = wrapper.replace("@MANIFEST@", manifest.decode("ascii").removesuffix("\n"))
    raw = script[:-len(invocation)] + wrapper.encode()
    # Iterate to account for the digit count of the final file size and offset.
    n = len(raw)
    for _ in range(8):
        body = raw.replace(b"@OFFSET@", str(n + 1).encode()).replace(b"@TOTAL@", str(n + length).encode())
        if len(body) == n:
            return body
        n = len(body)
    raise ValueError("Offline installer header size did not converge")


def package(root, pin, dest):
    def read(name, limit, expected):
        path = root / name
        if path.is_symlink() or not path.is_file() or not 0 < path.stat().st_size <= limit:
            raise ValueError("Expected a regular file: " + name)
        raw = path.read_bytes()
        if sha(raw) != expected:
            raise ValueError("Checksum mismatch: " + name)
        return raw
    manifest = read("SHA256SUMS", 1 << 20, pin)
    if not re.fullmatch(rb"(?:[0-9a-f]{64}  [A-Za-z0-9_+~.-]+\n)+", manifest):
        raise ValueError("Unsupported manifest format")
    records = {name: digest for digest, name in (r.split() for r in manifest.decode().splitlines())}
    if len(records) != len(manifest.splitlines()):
        raise ValueError("Duplicate release asset")
    bootstrap = "install-panel-docker.sh"
    script = read(bootstrap, 1 << 20, records[bootstrap])
    if script != Path(__file__).with_name(bootstrap).read_bytes():
        raise ValueError("Build with the same reviewed version of the controller bootstrap")
    if dest.is_symlink() or dest.exists():
        raise ValueError("Choose a new, dedicated directory")
    dest.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=dest.parent) as tmp:
        ready = Path(tmp) / "kits"
        ready.mkdir()
        checksums = []
        for arch in ("amd64", "arm64", "armv7"):
            image = f"hopaxis-docker-linux-{arch}.tar.gz"
            blob = read(image, 1 << 30, records[image])
            data = header(script, manifest, image, records[image], len(blob)) + blob
            path = ready / f"HopAxis-panel-linux-{arch}.run"
            path.write_bytes(data)
            path.chmod(0o755)
            checksums.append(f"{sha(data)}  {path.name}\n")
            print(checksums[-1], end="")
        (ready / "SHA256SUMS").write_text("".join(checksums))
        ready.rename(dest)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("packages", type=Path)
    parser.add_argument("out", type=Path)
    parser.add_argument("--sha256", required=True, help="trusted dev SHA256SUMS digest")
    options = parser.parse_args()
    package(options.packages, options.sha256, options.out)
