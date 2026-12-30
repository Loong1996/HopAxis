#!/usr/bin/env python3
"""HopAxis v2.4.0 离线看板工具 / offline local companion builder.

Supply --model or --library and a public attribution. Optionally build a
separate operator-reviewed Cubism 4 preset. No downloads or script uploads.
"""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import re
import stat
import struct
import zlib

MAX = 8 << 20
PREFIX = b"/* HopAxis Cubism4 Pixi6 display0.4 */\n"
SUFFIX = b"\n/* end HopAxis preset */\n"


def require(test, msg="文件格式或引用不受支持 / unsupported file or reference"):
    if not test:
        raise ValueError(msg)


def read(path, limit=MAX):
    st = path.lstat()
    require(stat.S_ISREG(st.st_mode) and 0 < st.st_size <= limit,
            "仅支持大小受限的本地普通文件 / expected bounded regular file")
    with path.open("rb") as handle:
        require(os.path.samestat(st, os.fstat(handle.fileno())))
        data = handle.read(limit + 1)
    require(0 < len(data) <= limit)
    return data


def parse(raw):
    def checked(items):
        keys = {k.lower() for k, _ in items}
        require(len(keys) == len(items) and not keys & {"__proto__", "constructor", "prototype"})
        return dict(items)
    return json.loads(raw.decode("utf-8"), object_pairs_hook=checked,
                      parse_constant=lambda _: require(False))


def local(base, name):
    require(isinstance(name, str) and re.fullmatch(r"[a-zA-Z0-9_./-]{1,192}", name))
    path = PurePosixPath(name)
    require(path.parts and not path.is_absolute() and str(path) == name
            and not any(v.startswith(".") for v in path.parts))
    file = base / path
    require(file.resolve() == file, "不允许符号链接 / no symbolic links")
    return file


def label(value, limit=64):
    require(isinstance(value, str) and value.strip() == value and value.isprintable()
            and 0 < len(value.encode()) <= limit and not set("<>") & set(value),
            "请提供简短公开署名或名称 / short public label required")
    return value


def references(source):
    refs = source["FileReferences"]
    require(type(source["Version"]) is int and source["Version"] == 3
            and isinstance(refs["Textures"], list) and 0 < len(refs["Textures"]) <= 16)
    optional = {"Physics", "Pose", "DisplayInfo", "UserData"}
    require(set(refs) <= optional | {"Moc", "Textures", "Expressions", "Motions"})
    names = set()

    def add(name, ext):
        require(isinstance(name, str) and name.endswith(ext))
        names.add(name)

    add(refs["Moc"], ".moc3")
    for name in refs["Textures"]:
        add(name, ".png")
    for key in optional & refs.keys():
        add(refs[key], ".json")
    for group in [refs.get("Expressions", []), *refs.get("Motions", {}).values()]:
        require(isinstance(group, list))
        for item in group:
            require("Sound" not in item, "只接受无声模型 / silent models only")
            add(item["File"], ".json")
    return names


def png_pixels(raw):
    require(raw.startswith(b"\x89PNG\r\n\x1a\n"))
    pos, pixels, seen = 8, 0, False
    while pos + 12 <= len(raw):
        size, name = struct.unpack(">I4s", raw[pos:pos+8])
        end = pos + 8 + size
        require(end + 4 <= len(raw) and zlib.crc32(raw[pos+4:end]) ==
                int.from_bytes(raw[end:end+4], "big"))
        if pos == 8:
            require(name == b"IHDR" and size == 13)
            w, h = struct.unpack(">II", raw[16:24])
            require(0 < w <= 4096 and 0 < h <= 4096)
            pixels = w*h
        elif name == b"IDAT":
            seen = True
        elif name == b"IEND":
            require(seen and size == 0 and end + 4 == len(raw))
            return pixels
        require(name != b"acTL")
        pos = end + 4
    raise ValueError("PNG 损坏 / incomplete PNG")


def build(entries, attribution):
    require(0 < len(entries) <= 16)
    looks, pairs = [], set()
    size = count = pixels = 0
    for character, costume, model in entries:
        pair = (label(character), label(costume))
        require(pair not in pairs, "角色与服装组合重复 / duplicate look")
        pairs.add(pair)
        names = set()
        base = model.parent.resolve()
        require(model.name.endswith((".model3.json", ".png")))
        entry = read(local(base, model.name))
        if model.name.endswith(".model3.json"):
            names = references(parse(entry))
            require(model.name not in names)
        assets = []
        for name in [model.name, *sorted(names)]:
            raw = entry if name == model.name else read(local(base, name))
            size += len(raw)
            count += 1
            require(size <= 16 << 20 and count <= 96, "超出 16 MiB 或 96 个文件 / bundle too large")
            if name.endswith(".json"):
                parse(raw)
            elif name.endswith(".png"):
                pixels += png_pixels(raw)
                require(pixels <= 32 << 20)
            else:
                require(raw.startswith(b"MOC3"))
            assets.append(dict(name=name, data=base64.b64encode(raw).decode("ascii")))
        looks.append(dict(character=character, costume=costume, model=model.name, assets=assets))
    data = dict(format="hopaxis.live2d.v2", license=label(attribution, 192), looks=looks)
    return json.dumps(data, ensure_ascii=False, sort_keys=True, separators=(",", ":")).encode()


def pack(model, attribution, *, library=False):
    if not library:
        return build([("Model", "Default", model)], attribution)
    config = parse(read(model, 64 << 10))
    require(set(config) == {"looks"} and isinstance(config["looks"], list))
    entries = []
    for item in config["looks"]:
        require(set(item) == {"character", "costume", "file"})
        entries.append((item["character"], item["costume"], local(model.parent.resolve(), item["file"])))
    return build(entries, attribution)


def preset(core, pixi, display):
    # Never copy executable bytes into the model catalog.
    inputs = [core, pixi, display, Path(__file__).with_name("live2d_bridge.js")]
    data = PREFIX + b"\n;\n".join(read(path) for path in inputs) + SUFFIX
    require(len(data) <= MAX, "运行时上限 8 MiB / preset too large")
    data.decode("utf-8")
    return data


def save(path, body):
    with path.open("xb") as file:
        file.write(body)
    print(path.name, "SHA-256", hashlib.sha256(body).hexdigest())


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--model", type=Path, help="Single .model3.json or PNG")
    mode.add_argument("--library", type=Path, help="JSON with looks [{character, costume, file}]")
    parser.add_argument("--attribution", required=True)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--cubism-core", type=Path, help="Licensed Cubism 4 Core for Web")
    parser.add_argument("--pixi", type=Path, help="PixiJS 6 browser build")
    parser.add_argument("--display", type=Path, help="pixi-live2d-display 0.4 cubism4.js")
    parser.add_argument("--runtime-out", type=Path, help="Defaults to OUT.runtime.js")
    parser.add_argument("--check", action="store_true", help="Rebuild and compare existing output, no writes")
    args = parser.parse_args()
    os.umask(0o077)
    try:
        sdk = [args.cubism_core, args.pixi, args.display]
        require(not any([*sdk, args.runtime_out]) or all(sdk), "请同时提供三个依赖 / supply all three preset files")
        body = pack(args.model or args.library, args.attribution, library=bool(args.library))
        outputs = [(args.out, body)]
        if all(sdk):
            runtime = preset(*sdk)
            total = sum(len(base64.b64decode(asset["data"]))
                        for look in parse(body)["looks"] for asset in look["assets"])
            require(total + len(runtime) <= 16 << 20, "素材和运行时总计上限 16 MiB / bundle too large")
            outputs.append((args.runtime_out or Path(str(args.out)+".runtime.js"), runtime))
        elif any(v["model"].endswith(".model3.json") for v in parse(body)["looks"]):
            print("Cubism 模型需要单独核验的预置运行时 / separate pinned preset required")
        require(len({path.resolve() for path, _ in outputs}) == len(outputs))
        if args.check:
            for path, data in outputs:
                require(read(path, 24 << 20) == data and not path.stat().st_mode & 0o022,
                        "输出内容或权限不符 / output or mode mismatch")
                print(path.name, "OK SHA-256", hashlib.sha256(data).hexdigest())
        else:
            require(not any(os.path.lexists(p) for p, _ in outputs), "请使用新文件 / output already exists")
            for path, data in outputs:
                save(path, data)
    except (ValueError, OSError, KeyError, TypeError, AttributeError, RecursionError) as ex:
        parser.error(str(ex))


if __name__ == "__main__":
    main()
