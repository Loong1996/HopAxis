"""只读检查 package.sh dev 的输出。可选模拟仅运行可信源码树里的安装器。"""
import argparse
import hashlib
import io
import json
from pathlib import Path, PurePosixPath
import re
import sys
import tarfile
import zipfile


ARCH = {"amd64": ("x86_64", 2, 62), "arm64": ("aarch64_generic", 2, 183),
        "armv7": ("arm_cortex-a9_vfpv3-d16", 1, 40)}
DRIVERS = ("realm", "gost", "LICENSE.realm", "LICENSE.gost")
COMMON = {"HopAxis-market.tgz", "HopAxis-market.zip", "install.sh", "fetch-drivers.sh", "hopaxis-manage.sh", "hopaxis-manage-linux.py", "join-node.sh", "setup-bbr.sh", "setup-updates.sh", "install-panel-docker.sh",
          "hopaxis-controller.service", "hopaxis-node.service",
          *(f"hopaxis-linux-{a}" for a in ARCH), *(f"hopaxis-claim-linux-{a}" for a in ARCH),
          *(f"hopaxis-archive-linux-{a}" for a in ARCH)}
LINUX = "hopaxis-dev-linux.tar.gz"
SOURCE = "hopaxis-dev-source.tar.gz"
SUMS = "SHA256SUMS"
SDK = {"docs/api.md", "sdk/README.md", "sdk/openapi.yaml", "sdk/python/hopaxis.py",
       "sdk/typescript/hopaxis.ts", "sdk/php/Client.php", "sdk/examples/selfservice.py",
       "sdk/examples/management_traffic.py", "sdk/examples/administrative_observations.py"}


def check(condition, message):
    if not condition:
        raise ValueError(message)


def require(files, expected, label):
    missing = expected.difference(files)
    check(not missing, f"{label} 缺少 {', '.join(sorted(missing))}")


def digest(stream):
    h = hashlib.sha256()
    for block in iter(lambda: stream.read(1024 * 1024), b""):
        h.update(block)
    return h.hexdigest()


def file_hash(path):
    with path.open("rb") as stream:
        return digest(stream)


def manifest(data):
    sums = {}
    for line in data.decode().splitlines():
        entry = re.fullmatch(r"([0-9a-fA-F]{64}) [ *]([\w.~+/-]+)", line)
        check(entry, f"清单格式错误 {line!r}")
        value, name = entry.groups()
        check(name not in sums and all(p not in ("", ".", "..") for p in name.split("/")),
              f"清单路径重复或无效 {name!r}")
        sums[name] = value.lower()
    return sums


def entries(archive):
    seen = set()
    for item in archive:
        name = item.name.removeprefix("./")
        check(name not in seen and name == str(PurePosixPath(name)) and
              not name.startswith("/") and ".." not in name.split("/") and
              (item.isfile() or item.isdir()), f"归档路径重复或不安全 {name!r}")
        seen.add(name)
        if item.isfile():
            with archive.extractfile(item) as stream:
                yield name, stream


def linux_bundle(path, outer):
    files = {}
    inner = {}
    with tarfile.open(path, "r|gz") as archive:
        for name, stream in entries(archive):
            check(name.startswith("hopaxis/"), f"{LINUX} 根目录错误 {name}")
            name = name.removeprefix("hopaxis/")
            if name == SUMS:
                inner = manifest(stream.read())
            else:
                files[name] = digest(stream)
    require(files, SDK | {"README.md", "README.zh-CN.md", "plugins/node-info.json", "licenses/LICENSE-Go",
                          "docs/linux.md", "docs/docker.md", "docs/china-install.md", "docs/update-center.md", "docs/audit-server.md",
                          "docs/portal.md", "docs/next-validation.md", "licenses/NOTICE-geo.md",
                          "docs/install-panel.md", "docs/next-progress.md", "internal/geodata/README.md", "themes/harbor/theme.json",
                          "modules/maintenance.json", "plugins/handover-v2.json"}, LINUX)
    check(inner, f"{LINUX} 缺少内层清单或清单为空")
    require(inner, COMMON | {"scripts/build-forwardxwg.sh", "scripts/package_forwardxwg.py", "integrations/forwardxwg/adapter.go.in",
                             "scripts/package_live2d.py", "scripts/live2d_bridge.js", "go.mod", "go.sum",
                             "scripts/build_geodata.py", "scripts/build_province_map.py", "scripts/build_map_labels.py",
                             "internal/geodata/labels.json"} |
            {f"internal/plugins/catalog/{n}.json" for n in ("operations", "ingress", "crisp", "live2d")} |
            {f"drivers/{a}/{f}" for a in ARCH for f in DRIVERS}, "内层清单")
    for arch in ARCH:
        runtime = "hopaxis-tools-linux-" + arch + ".tar.gz"
        if runtime in outer or runtime in files:
            check(inner.get(runtime) is not None and inner[runtime] == outer.get(runtime), "节点运行组件缺失或摘要不符")
    adapter = "hopaxis-forwardxwg-linux.tar.gz"
    if adapter in outer or adapter in files:
        check(inner.get(adapter) is not None and inner[adapter] == outer.get(adapter), "独立适配器缺失或内外层不符")
    for name, value in inner.items():
        check(files.get(name) == value != hashlib.sha256(b"").hexdigest(), f"内层校验失败 {name}")
    for name in COMMON | {"compose.yaml"}:
        check(files.get(name) == outer[name], f"内外层版本不一致 {name}")
    return files


def image(path, arch, files):
    # Buildx exports the config and compressed layers as content-addressed blobs.
    with tarfile.open(path, "r|gz") as archive:
        blobs = {name: stream.read() for name, stream in entries(archive)}
    record, = json.loads(blobs["manifest.json"])
    check(record["RepoTags"] == ["hopaxis:dev"], f"{path.name} 镜像标签错误")
    for name in [record["Config"], *record["Layers"]]:
        check(name == "blobs/sha256/" + hashlib.sha256(blobs[name]).hexdigest(),
              f"{path.name} 镜像内容校验失败 {name}")
    config = json.loads(blobs[record["Config"]])
    machine = config["architecture"]
    if machine == "arm":
        machine += config["variant"]
    runtime = config["config"]
    check(config["os"] == "linux" and machine == arch and
          runtime["Labels"]["org.opencontainers.image.version"] == "dev" and
          runtime["Entrypoint"] == ["/usr/local/bin/hopaxis"] and runtime["User"] == "65532:65532" and "/data" in runtime["Volumes"],
          f"{path.name} 平台、版本、入口或数据卷不匹配")
    expected = {f"usr/local/bin/{f}": files[f"drivers/{arch}/{f}"] for f in DRIVERS}
    expected["usr/local/bin/hopaxis"] = files[f"hopaxis-linux-{arch}"]
    found = {}
    for layer in record["Layers"]:
        with tarfile.open(fileobj=io.BytesIO(blobs[layer]), mode="r|*") as archive:
            for name, stream in entries(archive):
                if name in expected:
                    found[name] = digest(stream)
    check(found == expected, f"{path.name} 镜像中的程序或驱动与原生包不一致")


def ipk(path, target, binary_hash):
    with tarfile.open(path, "r|gz") as archive:
        package = {name: stream.read() for name, stream in entries(archive)}
    check(package["debian-binary"] == b"2.0\n", f"{path.name} 格式错误")
    with tarfile.open(fileobj=io.BytesIO(package["control.tar.gz"]), mode="r|gz") as archive:
        meta = {name: stream.read() for name, stream in entries(archive)}
    control = meta["control"].decode().splitlines()
    check(f"Package: {path.name.split('_')[0]}" in control and f"Architecture: {target}" in control and
          f"Version: {path.name.split('_')[1]}" in control, f"{path.name} 版本或架构错误")
    with tarfile.open(fileobj=io.BytesIO(package["data.tar.gz"]), mode="r|gz") as archive:
        data = {name: digest(stream) for name, stream in entries(archive)}
    if binary_hash:
        check(data.get("usr/bin/hopaxis") == binary_hash, f"{path.name} Node 与 Linux 程序不一致")
    else:
        require(data, {"usr/libexec/rpcd/hopaxis", "www/luci-static/resources/view/hopaxis.js"}, path.name)


def verify(root, pin=None, complete=False):
    paths = {p.name: p for p in root.iterdir()}
    for name, path in paths.items():
        check(not path.is_symlink() and path.is_file() and path.stat().st_size,
              f"要求非空普通文件 {name}")
    require(paths, {SUMS}, "交付目录")
    raw = paths[SUMS].read_bytes()
    actual = hashlib.sha256(raw).hexdigest()
    check(pin is None or pin.lower() == actual, "外层清单与独立摘要不一致")
    outer = manifest(raw)
    required = COMMON | {LINUX, "compose.yaml", "load-image.sh", "TRY.md", "hopaxis-sdk.zip",
                         "hopaxis-drivers.json", *(f"hopaxis-drivers-linux-{a}.tar.gz" for a in ARCH),
                         *(f"hopaxis-docker-linux-{a}.tar.gz" for a in ARCH)}
    if complete:
        required.update({SOURCE, "VALIDATION.md"})
    require(outer, required, "开发版清单")
    require(paths, set(outer), "交付目录")
    require(outer, set(paths) - {SUMS}, "外层清单")
    for name, value in outer.items():
        check(file_hash(paths[name]) == value, f"外层校验失败 {name}")
    print(f"PASS 外层文件 {len(outer)} 项，SHA256SUMS 摘要 {actual}")
    compose = paths["compose.yaml"].read_text()
    for item in ("name: hopaxis-dev", "image: ${HOPAXIS_IMAGE:-hopaxis:dev}",
                 "HOPAXIS_PROFILE: ${HOPAXIS_PROFILE:-full}", "controller:/data", "node:/data"):
        check(item in compose, f"开发版 compose.yaml 缺少 {item}")
    files = linux_bundle(paths[LINUX], outer)
    versions = json.loads(paths["hopaxis-drivers.json"].read_bytes())
    source = (Path(__file__).resolve().parents[1] / "internal/driver/process.go").read_text()
    supported = {key: re.search(r"\b"+value+r'\s*=\s*"([0-9.]+)"', source).group(1)
                 for key, value in (("realm", "RealmVersion"), ("gost", "GOSTVersion"))}
    check(versions == supported, "驱动元数据与运行时版本不一致")
    for arch in ARCH:
        with tarfile.open(paths[f"hopaxis-drivers-linux-{arch}.tar.gz"], "r|gz") as package:
            small = {name: digest(file) for name, file in entries(package)}
        check(small == {name: files[f"drivers/{arch}/{name}"] for name in DRIVERS},
              f"{arch} 外置内核及许可证与完整离线包不匹配")
    print("PASS 独立内核包、许可和受支持版本", versions)
    with zipfile.ZipFile(paths["hopaxis-sdk.zip"]) as sdk:
        require(sdk.namelist(), SDK, "SDK")
        for name in sdk.namelist():
            with sdk.open(name) as stream:
                check(files.get(name) == digest(stream), f"SDK 内容不一致 {name}")
    print("PASS Linux 内层清单、服务文件、Compose 和 SDK")
    packages = list(root.glob("luci-app-hopaxis_*~dev-*_all.ipk"))
    check(len(packages) == 1, "需要且仅允许一个开发版 LuCI IPK")
    luci = packages[0]
    version = luci.name.split("_")[1]
    ipk(luci, "all", None)
    for arch, (target, bits, machine) in ARCH.items():
        binary = f"hopaxis-linux-{arch}"
        for asset in (binary, f"hopaxis-archive-linux-{arch}"):
            with paths[asset].open("rb") as stream:
                header = stream.read(20)
            check(header[:6] == b"\x7fELF" + bytes((bits, 1)) and
                  int.from_bytes(header[18:], "little") == machine, f"{asset} ELF 架构错误")
        image(paths[f"hopaxis-docker-linux-{arch}.tar.gz"], arch, files)
        node = f"hopaxis-node_{version}_{target}.ipk"
        require(paths, {node}, "OpenWrt 交付目录")
        ipk(paths[node], target, outer[binary])
        print(f"PASS {arch} 原生程序、Docker hopaxis:dev、OpenWrt {target} {version}")
    if SOURCE in paths:
        with tarfile.open(paths[SOURCE], "r|gz") as archive:
            names = {name for name, _ in entries(archive)}
        prefixes = {name.removesuffix("cmd/hopaxis/main.go") for name in names
                    if name.endswith("cmd/hopaxis/main.go")}
        check(any({prefix + file for file in ("go.mod", "cmd/hopaxis-archive/main.go", "scripts/package.sh", "install.sh", "scripts/join-node.sh",
                                            "scripts/setup-bbr.sh", "scripts/setup-updates.sh", "scripts/install-panel-docker.sh", "internal/updatecenter/host.go",
                                            "internal/dashboard/assets/updates.js", "mobile/android/build.py",
                                            "mobile/ios/App.swift", "docs/next-validation.md", "internal/geodata/regions.hx.gz",
                                            "scripts/test_integration_scope.py", "scripts/panel_kit.py", "docs/next-progress.md")} <= names
                  for prefix in prefixes), f"{SOURCE} 缺少源码入口、go.mod 或打包安装脚本")
        forbidden = {"bin", "dist", "node_modules", ".git", "__pycache__"}
        for name in names:
            item = PurePosixPath(name)
            check(not forbidden.intersection(item.parts) and item.suffix.lower() not in {".db", ".key", ".p12", ".jks", ".pem", ".log"},
                  f"源码目录含生成物或敏感文件 {name}")
        print("PASS 开发版源码目录")
    return actual, files


def simulate(root, pin, files):
    # Never execute input from the bundle. Reuse the repo's temporary-root
    # installer and fake Docker/systemctl/curl, after comparing both helpers.
    import test_china_install as sandbox

    for script in (sandbox.INSTALL, sandbox.IMAGE):
        check(file_hash(script) == file_hash(root / script.name), f"模拟脚本版本不一致 {script.name}")
    for arch, machine in (("amd64", "x86_64"), ("arm64", "aarch64"), ("armv7", "armv7l")):
        case = sandbox.Downloads()
        try:
            case.setUp()
            # Real release ELFs must be read by od, not the shell-fixture stub.
            (case.commands / 'od').unlink()
            case.stub("uname", f'case "$1" in -s) echo Linux;; -m) echo {machine};; esac')
            env = dict(HOPAXIS_VERSION="dev", HOPAXIS_SUMS_SHA256=pin)
            case.run_script(case.local_install, "both", "--drivers", "--offline", root, **env)
            check(file_hash(case.program) == files[f"hopaxis-linux-{arch}"], f"{arch} 安装程序错误")
            for role in ("controller", "node"):
                unit = f"hopaxis-{role}.service"
                check(file_hash(case.root / "etc/systemd/system" / unit) == files[unit],
                      f"{arch} 模拟服务文件错误 {unit}")
            for name in DRIVERS:
                check(file_hash(case.root / "usr/local/lib/hopaxis" / name) == files[f"drivers/{arch}/{name}"],
                      f"{arch} 模拟安装驱动错误 {name}")
            case.stub("docker", """case "$1" in
    info) echo "$MACHINE" ;;
    load) [ "$2" = -i ] && cp "$3" "$ROOT/loaded" ;;
    image) [ "$2 $3" = 'inspect hopaxis:dev' ] ;;
    *) exit 1 ;;
esac""")
            case.run_script(sandbox.IMAGE, "--offline", root, MACHINE=machine, **env)
            check(file_hash(case.loaded) == file_hash(root / f"hopaxis-docker-linux-{arch}.tar.gz"),
                  f"{arch} 模拟载入镜像错误")
            print(f"PASS {arch} 模拟离线安装 both --drivers 和载入镜像，下载请求为零")
        finally:
            case.doCleanups()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", nargs="?", type=Path, default=Path("bin/hopaxis-cn"))
    parser.add_argument("--sha256", help="独立取得的外层 SHA256SUMS 文件摘要")
    parser.add_argument("--complete", action="store_true", help="还要求源码包和 VALIDATION.md")
    parser.add_argument("--simulate", action="store_true", help="使用可信源码树和临时目录模拟安装")
    args = parser.parse_args()
    try:
        root = args.directory.resolve()
        pin, files = verify(root, args.sha256, args.complete)
        if args.simulate:
            simulate(root, pin, files)
    except (OSError, EOFError, ValueError, KeyError, TypeError, tarfile.TarError,
            zipfile.BadZipFile, AssertionError) as exc:
        sys.exit(f"FAIL {exc}")
