#!/usr/bin/env python3
"""Verify a pinned release in disposable local, network-disabled Docker containers.

No image pulls, loads, tags, binfmt registration or host-side ELF execution.
Each target's controller, Node and both external drivers run inside the same
unprivileged container. Only a freshly assembled public fixture is mounted.
"""
import argparse
from contextlib import contextmanager
import hashlib
import io
import json
import os
from pathlib import Path
import re
import secrets
import stat
import subprocess
import sys
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parents[1]
HARNESS = Path(__file__).with_suffix("") / "acceptance.mjs"
MIB = 1024 * 1024
ARCHES = {"amd64": (2, 62), "arm64": (2, 183), "armv7": (1, 40)}
DIGEST = r"[a-f0-9]{64}"
IMAGE = "node:24-bookworm-slim"


class Refusal(Exception):
    pass


def require(ok, reason):
    if not ok:
        raise Refusal(reason)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def read_public(file, limit):
    # Do not copy a caller's entire release directory or dereference symlinks.
    require(not file.is_symlink() and file.is_file(), f"missing or nonregular {file.name}")
    with os.fdopen(os.open(file, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as stream:
        info = os.fstat(stream.fileno())
        require(stat.S_ISREG(info.st_mode) and 0 < info.st_size <= limit, f"invalid size for {file.name}")
        data = stream.read(limit + 1)
    require(len(data) == info.st_size, f"changed size for {file.name}")
    return data


def release_reader(folder, pin):
    require(re.fullmatch(DIGEST, pin), "expected an independently approved SHA-256")
    manifest = read_public(folder / "SHA256SUMS", MIB)
    require(sha(manifest) == pin, "unapproved SHA256SUMS")
    sums = {}
    for line in manifest.decode("utf-8").splitlines():
        if not line.strip():
            continue
        match = re.fullmatch(r"([0-9a-fA-F]{64})[ \t]+\*?(?:\./)?([^/\\\x00\r\n]+)", line)
        require(match and match[2] not in sums, "malformed or duplicate release entry")
        sums[match[2]] = match[1].lower()

    def get(name, limit=128 * MIB):
        require(name in sums, f"missing approved digest for {name}")
        raw = read_public(folder / name, limit)
        require(sha(raw) == sums[name], f"SHA-256 mismatch for {name}")
        return raw

    return get


def members(archive, limit):
    entries = {}
    total = 0
    for item in archive:
        name = item.name.removeprefix("./")
        parts = name.split("/")
        require(name and len(name) <= 240 and name not in entries and not set(parts) & {"", ".", ".."}
                and (item.isfile() or item.isdir()) and not parts[-1].startswith(".wh."),
                "unsupported archive entry")
        total += item.size
        require(len(entries) < 512 and 0 <= item.size <= limit and total <= limit, "archive limits exceeded")
        entries[name] = item
    return entries


def file_bytes(archive, entries, name):
    entry = entries.get(name)
    require(entry and entry.isfile() and entry.size > 0, "missing archive member")
    with archive.extractfile(entry) as src:
        data = src.read(entry.size + 1)
    require(len(data) == entry.size, "incomplete archive member")
    return data


def docker_files(raw, arch, version, binaries):
    # Inspect the Docker export as bytes. Never load it into the daemon or
    # extract any archive-controlled path onto the host.
    with tarfile.open(fileobj=io.BytesIO(raw), mode="r:gz") as image:
        entries = members(image, 384 * MIB)
        manifest = json.loads(file_bytes(image, entries, "manifest.json"))
        require(isinstance(manifest, list) and len(manifest) == 1, "expected a single-platform Docker export")
        desc = manifest[0]
        tag = "hopaxis:dev" if version == "dev" else "ghcr.io/loong1996/hopaxis:" + version[1:]
        require(desc["RepoTags"] == [tag], "wrong Docker release tag")

        def blob(name):
            require(re.fullmatch("blobs/sha256/" + DIGEST, name), "unsupported Docker blob name")
            data = file_bytes(image, entries, name)
            require(sha(data) == name.rsplit("/", 1)[1], "Docker blob digest mismatch")
            return data

        cfg = json.loads(blob(desc["Config"]))
        require(cfg["os"] == "linux" and cfg["architecture"] == ("arm" if arch == "armv7" else arch)
                and (arch != "armv7" or cfg.get("variant") == "v7"), "wrong Docker architecture")
        require(cfg["config"]["User"] == "65532:65532" and
                cfg["config"]["Entrypoint"] == ["/usr/local/bin/hopaxis"], "unexpected Docker user or entrypoint")
        expected = {"usr/local/bin/" + name: sha(data) for name, data in binaries.items()}
        actual = {}
        require(0 < len(desc["Layers"]) <= 32, "invalid Docker layer count")
        for name in desc["Layers"]:
            with tarfile.open(fileobj=io.BytesIO(blob(name)), mode="r:*") as layer:
                files = members(layer, 192 * MIB)
                for path in expected.keys() & files.keys():
                    require(path not in actual and files[path].mode & 0o111, "duplicate or non-executable payload")
                    actual[path] = sha(file_bytes(layer, files, path))
        require(actual == expected, "Docker programs differ from the native release or driver archive")
    return actual


def prepare(folder, get, arch, version):
    drivers = get(f"hopaxis-drivers-linux-{arch}.tar.gz")
    binaries = {"hopaxis": get("hopaxis-linux-" + arch)}
    with tarfile.open(fileobj=io.BytesIO(drivers), mode="r:gz") as src:
        entries = members(src, 192 * MIB)
        require(set(entries) == {"realm", "gost", "LICENSE.realm", "LICENSE.gost"},
                "unexpected driver archive contents")
        for driver in ("realm", "gost"):
            file_bytes(src, entries, "LICENSE." + driver)
            binaries[driver] = file_bytes(src, entries, driver)
    docker = get(f"hopaxis-docker-linux-{arch}.tar.gz", 256 * MIB)
    exported = docker_files(docker, arch, version, binaries)
    folder.mkdir()
    # Only these three approved public programs and this repository's
    # fixed test harness are visible to the runtime container.
    for name, data in binaries.items():
        require(data[:4] == b"\x7fELF" and data[5] == 1 and
                (data[4], int.from_bytes(data[18:20], "little")) == ARCHES[arch],
                f"wrong {arch} ELF for {name}")
        (folder / name).write_bytes(data)
        (folder / name).chmod(0o555)
    (folder / "acceptance.mjs").write_bytes(read_public(HARNESS, MIB))
    (folder / "acceptance.mjs").chmod(0o444)
    folder.chmod(0o755)
    return {"binary_sha256": {name: sha(data) for name, data in binaries.items()},
            "drivers_archive_sha256": sha(drivers), "docker_archive_sha256": sha(docker),
            "docker_programs": exported}


def daemon_env():
    # Do not let a context, default platform, proxy or transport override
    # survive after selecting and validating the local daemon socket.
    return {key: os.environ[key] for key in ("PATH", "HOME", "TMPDIR", "XDG_RUNTIME_DIR") if key in os.environ}


def call(args, *, local_context=False):
    result = subprocess.run(args, capture_output=True, timeout=15, stdin=subprocess.DEVNULL,
                            env=None if local_context else daemon_env())
    require(result.returncode == 0, "local Docker command failed")
    return result.stdout.decode().strip()


def docker_local(work, image):
    # 'context inspect' reads local metadata. Resolve once and explicitly pin
    # all daemon calls to this Unix socket with an empty client configuration.
    endpoint = os.getenv("DOCKER_HOST")
    require(not endpoint or endpoint.startswith("unix:///"), "only a local Docker Unix socket is permitted")
    if os.getenv("DOCKER_CONTEXT") or not endpoint:
        context = call(["docker", "context", "show"], local_context=True)
        require(context and not context.startswith("-"), "invalid Docker context")
        endpoint = call(["docker", "context", "inspect", context, "--format", "{{.Endpoints.docker.Host}}"],
                        local_context=True)
    require(endpoint.startswith("unix:///") and Path(endpoint[7:]).is_socket(),
            "only a local Docker Unix socket is permitted")
    require(image == IMAGE or re.fullmatch("sha256:" + DIGEST, image), "use a trusted local runtime image ID")
    config = work / "client"
    config.mkdir(mode=0o700)
    cmd = ["docker", "--host", endpoint, "--config", str(config)]
    metadata = json.loads(call([*cmd, "image", "inspect", image]))[0]
    require(metadata["Os"] == "linux" and not metadata["Config"].get("Volumes"),
            "runtime must be a local Linux image without declared volumes")
    image_id = metadata["Id"]
    require(re.fullmatch("sha256:" + DIGEST, image_id), "invalid local image ID")
    return cmd, image_id


@contextmanager
def own_container(cmd, folder):
    # On interruption, clean up only the ephemeral container created here.
    cidfile = folder.parent / (folder.name + ".cid")
    marker = secrets.token_hex(12)
    try:
        yield ["--cidfile", str(cidfile), "--label", "hopaxis.arch.acceptance=" + marker]
    finally:
        if cidfile.is_file():
            cid = cidfile.read_text().strip()
            if re.fullmatch(DIGEST, cid):
                live = call([*cmd, "ps", "-aq", "--no-trunc", "--filter", "id=" + cid,
                             "--filter", "label=hopaxis.arch.acceptance=" + marker])
                if live == cid:
                    call([*cmd, "rm", "-f", cid])


def exercise(cmd, image_id, folder, arch, versions):
    require(not any(c in str(folder) for c in ',\r\n"'), "unsupported Docker staging path")
    with own_container(cmd, folder) as owner:
        args = [*cmd, "run", "--rm", *owner, "--pull", "never", "--network", "none",
                "--read-only", "--user", "65532:65532", "--cap-drop", "ALL",
                "--security-opt", "no-new-privileges", "--no-healthcheck", "--log-driver", "none",
                "--ulimit", "core=0:0", "--pids-limit", "128", "--cpus", "2", "--memory", "1024m",
                "--tmpfs", "/tmp:rw,nosuid,nodev,noexec,size=128m,mode=1777",
                "--mount", f"type=bind,source={folder},target=/fixture,readonly",
                "--workdir", "/tmp", "--env", "HOME=/tmp", "--env", "GOMAXPROCS=2",
                "--entrypoint", "/usr/local/bin/node", image_id, "/fixture/acceptance.mjs",
                arch, versions["hopaxis"], versions["realm"], versions["gost"]]
        proc = subprocess.run(args, capture_output=True, timeout=240, stdin=subprocess.DEVNULL, env=daemon_env())
        # Never echo a process stream or a request body. Only accept a
        # structured result from the repository harness.
        require(proc.stdout and len(proc.stdout) < 16384,
                f"{arch}: runtime failed, check local Docker and Node.js 24")
        result = json.loads(proc.stdout)
        if proc.returncode or not result.get("passed"):
            stage = result.get("stage", "unknown")
            if not re.fullmatch(r"[a-z_]{1,36}", stage):
                stage = "unknown"
            raise Refusal(f"{arch}: failed at {stage}. Check local emulation support and container limits.")
        require(result["versions"] == versions and result["arch"] == arch and result["uid"] == 65532
                and result["network"] == "none" and result["local_status"] == "online"
                and result["unauthenticated_status"] == 401 and
                all(result[key] is True for key in ("passed", "unprivileged", "admin_tls", "mtls",
                                                     "wrong_fingerprint_rejected", "restarted")),
                "incomplete container report")
        expected = {(driver, phase) for driver in ("native", "realm", "gost")
                    for phase in ("applied", "restarted")}
        require(len(result["traffic"]) == 6 and
                {(row["driver"], row["stage"]) for row in result["traffic"]
                 if row["tcp_bytes"] == 65536 and row["udp_bytes"] == 1200} == expected,
                "incomplete TCP or UDP test")
        # Only serialize the fields validated above, including the individual
        # echo counts. No arbitrary subprocess output is copied into a report.
        return {key: result[key] for key in ("arch", "uid", "network", "local_status", "unauthenticated_status",
                                             "passed", "unprivileged", "admin_tls", "mtls", "versions",
                                             "wrong_fingerprint_rejected", "restarted")} | {
            "traffic": [{key: row[key] for key in ("driver", "stage", "tcp_bytes", "udp_bytes")}
                        for row in result["traffic"]]}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--packages", type=Path, required=True, help="complete local package directory")
    parser.add_argument("--sha256", required=True, help="independently approved SHA-256 of SHA256SUMS")
    parser.add_argument("--version", default="dev", help="dev or v2.x.y")
    parser.add_argument("--arch", choices=ARCHES, action="append", help="repeatable, defaults to all three")
    parser.add_argument("--image", default=IMAGE, help="trusted local Node.js 24 image ID, no pulls")
    parser.add_argument("--work", type=Path, default=ROOT / "bin/release-arch")
    parser.add_argument("--report", type=Path, help="new file for the non-secret JSON report")
    args = parser.parse_args()
    os.umask(0o077)
    require(re.fullmatch(r"dev|v2\.[0-9]{1,4}\.[0-9]{1,4}", args.version), "unsupported version")
    require(not args.report or not args.report.exists(), "report file already exists")
    get = release_reader(args.packages, args.sha256)
    versions = json.loads(get("hopaxis-drivers.json", 4096))
    require(set(versions) == {"realm", "gost"} and all(re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", value)
            for value in versions.values()), "invalid driver version metadata")
    versions["hopaxis"] = args.version
    args.work.mkdir(exist_ok=True, parents=True)
    with tempfile.TemporaryDirectory(dir=args.work.resolve(), prefix="arch-") as directory:
        work = Path(directory)
        reports = {arch: prepare(work / arch, get, arch, args.version) for arch in dict.fromkeys(args.arch or ARCHES)}
        cmd, image_id = docker_local(work, args.image)
        for arch, record in reports.items():
            record["runtime"] = exercise(cmd, image_id, work / arch, arch, versions)
            print(f"PASS {arch}: matched Docker and ELF binaries, TLS, Node mTLS, "
                  "Native/Realm/GOST TCP and UDP before and after Node restart", flush=True)
    if args.report:
        with args.report.open("x") as stream:
            json.dump({"manifest_sha256": args.sha256, "runtime_image": image_id, "results": reports},
                      stream, indent=2, sort_keys=True)
            stream.write("\n")


if __name__ == "__main__":
    try:
        main()
    except Refusal as error:
        sys.exit(str(error))
    except (OSError, ValueError, TypeError, IndexError, KeyError, tarfile.TarError, EOFError,
            subprocess.SubprocessError) as error:
        sys.exit("Local architecture test failed: " + type(error).__name__)
