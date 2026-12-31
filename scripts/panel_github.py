#!/usr/bin/env python3
"""Opt a stock, update-host-managed v2.6.1 Docker panel into GitHub after upgrade."""
import argparse
import datetime
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import signal
import stat
import subprocess
import sys
import tempfile
import time

PROJECT = "hopaxis-panel"
PANEL = Path("/opt/hopaxis")
ROOT = Path("/var/lib/hopaxis-updates") / PROJECT / "controller"
UNIT = "hopaxis-update-hopaxis-panel-controller.service"
TOOL = Path("/usr/local/bin/hopaxis")
BRIDGE = ROOT / "bridge.json"
SAVED = ROOT / "private/bridge.before-github.json"
MAIL = ROOT / "mailbox"
STATE = ROOT / "private"
JOURNAL = STATE / "journal.json"
IMAGE = STATE / "image.override.json"
CONFIG = PANEL / "compose.yaml"
CA = PANEL / "controller-ca.pem"
FILES = (CONFIG, BRIDGE, IMAGE)
PIN = "628575f21acab9838fb5b1724533a50f0e86fa358226774429bf56fc0ca5dcae"
ENV = dict(PATH="/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin", LC_ALL="C",
           DOCKER_HOST="unix:///var/run/docker.sock", COMPOSE_DISABLE_ENV_FILE="1")


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def trusted(path, directory=False):
    for p in (path, *path.parents):
        meta = p.lstat()
        kind = stat.S_ISDIR if directory or p != path else stat.S_ISREG
        require(kind(meta.st_mode) and meta.st_uid == 0 and not meta.st_mode & 0o022,
                f"请核对路径、所有者与写入权限 {p}")
    return path


def run(*args, timeout=45):
    result = subprocess.run(args, cwd=PANEL, env=ENV, stdin=subprocess.DEVNULL, capture_output=True,
                            text=True, timeout=timeout)
    # Do not print full inspect/config output or host arguments on error.
    require(result.returncode == 0, f"{Path(args[0]).name} {args[1]} 执行失败，请核对当前部署。")
    return result.stdout.strip()


def compose(*args):
    return run("docker", "compose", "-p", PROJECT, "-f", CONFIG, "-f", BRIDGE, "-f", IMAGE,
               *args, timeout=120)


def bridge(online):
    env = {"HOPAXIS_UPDATE_BRIDGE": "/run/hopaxis-update"}
    if online:
        # Keep the old installer's pin bound to its original release only.
        env.update(HOPAXIS_MIRROR_ONLY="0", HOPAXIS_SUMS_VERSION="v2.6.1")
    data = {"services": {"controller": {"environment": env,
            "volumes": [str(MAIL) + ":/run/hopaxis-update"]}}}
    return (json.dumps(data, separators=(",", ":")) + "\n").encode()


def write_bridge(content):
    fd, name = tempfile.mkstemp(dir=ROOT, prefix=".source-")
    try:
        with os.fdopen(fd, "wb") as f:
            f.write(content)
            f.flush()
            os.fchmod(fd, 0o644)
            os.fsync(fd)
        os.replace(name, BRIDGE)
        parent = os.open(ROOT, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(parent)
        finally:
            os.close(parent)
    finally:
        if os.path.exists(name):
            os.unlink(name)


def installation():
    for path in [CONFIG, PANEL / ".install", CA, BRIDGE, IMAGE, JOURNAL, STATE / "lock", TOOL,
                 Path("/etc/systemd/system") / UNIT]:
        trusted(path)
    require(not os.path.lexists(PANEL / ".env"), "检测到自定义 .env，请先核对部署环境。")
    require(run("systemctl", "show", UNIT, "-p", "FragmentPath", "--value") == "/etc/systemd/system/" + UNIT
            and not run("systemctl", "show", UNIT, "-p", "DropInPaths", "--value"),
            "检测到自定义更新服务，已停止。")
    fields = (PANEL / ".install").read_text().split()
    require(len(fields) == 10 and fields[1] == "v2.6.1" and fields[6:8] == [PIN, "1"] and
            hashlib.sha256(CONFIG.read_bytes()).hexdigest() == fields[9],
            "仅支持原始 v2.6.1 一键安装的默认项目，安装记录或配置不符。")
    return fields[0], fields[3], fields[4]


def record():
    j = json.loads(JOURNAL.read_bytes())
    require(j["Identity"] == f"docker/{PROJECT}/controller/controller/{CONFIG}|{BRIDGE}/{MAIL}" and
            j["DataMount"] == f"volume:{PROJECT}-data" and not j.get("Pending"),
            "有更新任务，或服务与原数据卷不匹配。")
    current = j["Active"]
    image = current["Digest"]
    require(re.fullmatch("sha256:[0-9a-f]{64}", image), "当前镜像 ID 无效。")
    tag = "hopaxis-local-update:" + image[7:]
    require(json.loads(IMAGE.read_bytes()) == {"services": {"controller": {"image": tag, "pull_policy": "never"}}}
            and run("docker", "image", "inspect", "--format", "{{.Id}}", tag) == image,
            "受管镜像与当前版本不符，请保留更新中心生成的镜像覆盖文件。")
    return current


def ready(current):
    run("systemctl", "is-active", "--quiet", UNIT)
    # The mailbox is writable by the container. Never follow links or use
    # anything from it as a command, path or authority to change a service.
    fd = os.open(MAIL / "status.json", os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    with os.fdopen(fd, "rb") as f:
        require(stat.S_ISREG(os.fstat(fd).st_mode), "更新服务状态文件异常。")
        status = json.loads(f.read(1048576))
    # RFC3339Nano can carry more fractional digits than Python 3.9 accepts.
    stamp = re.sub(r"\.\d+Z$", "Z", status["updated"])
    age = time.time() - datetime.datetime.fromisoformat(stamp.replace("Z", "+00:00")).timestamp()
    require(status.get("phase") == "idle" and status.get("version") == current["Version"]
            and status.get("role") == "controller" and not status.get("task") and -5 <= age < 25,
            "更新服务离线、忙碌或版本不符。请等待服务空闲。")


def verify(current, online, info):
    marker, bind, port = info
    require(record() == current and BRIDGE.read_bytes() == bridge(online), "镜像或更新通信配置已改变。")
    cid = compose("ps", "-q", "controller")
    require(re.fullmatch("[0-9a-f]{64}", cid), "需要一个运行中的面板容器。")
    container, = json.loads(run("docker", "container", "inspect", cid))
    labels = container["Config"]["Labels"]
    require(container["State"]["Running"] and container["Image"] == current["Digest"] and
            labels["io.hopaxis.install"] == marker and
            labels["com.docker.compose.project.config_files"] == ",".join(map(str, FILES)),
            "容器或 Compose 来源不符。")
    env = dict(v.split("=", 1) for v in container["Config"]["Env"] if "=" in v)
    require(env.get("HOPAXIS_MIRROR_ONLY") == ("0" if online else "1")
            and env.get("HOPAXIS_SUMS_SHA256") == PIN
            and env.get("HOPAXIS_SUMS_VERSION") == ("v2.6.1" if online else None)
            and not any(env.get("HOPAXIS_" + k) for k in ("MIRRORS", "NODE_PACKAGE_SOURCES", "UPDATE_INDEX", "PACKAGE_DIR")),
            "运行中的下载策略与默认安装不符，请核对自定义来源。")
    require(any(m["Destination"] == "/data" and m["Type"] == "volume" and m["Name"] == PROJECT+"-data"
                for m in container["Mounts"]), "原数据卷未挂载。")
    run(TOOL, "update-host", "--check-setup", "--project", PROJECT, "--service", "controller",
        "--file", CONFIG, "--file", BRIDGE, "--file", IMAGE, "--bridge", MAIL, "--state", STATE)
    dest = {"0.0.0.0": "127.0.0.1", "[::]": "[::1]"}.get(bind, bind)
    require(run("curl", "-qfsS", "--noproxy", "*", "--cacert", CA, "--connect-to",
                f"127.0.0.1:{port}:{dest}:{port}", "--max-time", "4", f"https://127.0.0.1:{port}/healthz")
            == '{"ok":true}', "面板 HTTPS 健康检查未通过。")


def wait(check, seconds=40):
    end = time.monotonic() + seconds
    while True:
        try:
            check()
            return
        except (OSError, ValueError, RuntimeError):
            if time.monotonic() >= end:
                raise
            time.sleep(1)


def recreate(current, target, info):
    write_bridge(bridge(target))
    compose("up", "-d", "--no-deps", "--no-build", "--pull", "never", "controller")
    wait(lambda: verify(current, target, info))


def switch(current, online, info):
    # Do not rewrite a live supervisor's Compose model. Stop the exact unit
    # and re-check its private transaction journal while holding its lock.
    try:
        run("systemctl", "stop", UNIT)
        with (STATE / "lock").open("rb") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            require(info == installation(), "安装配置已改变。")
            verify(current, online, info)
            try:
                recreate(current, not online, info)
            except BaseException:
                if BRIDGE.read_bytes() == bridge(not online) and record() == current:
                    print("切换未通过，正在恢复原策略。", file=sys.stderr)
                    recreate(current, online, info)
                raise
    finally:
        run("systemctl", "start", UNIT)
    wait(lambda: ready(current))


def main():
    parser = argparse.ArgumentParser(description="检查或调整旧版 Docker 面板的 GitHub 回源策略。默认只检查。")
    selection = parser.add_mutually_exclusive_group()
    selection.add_argument("--enable", action="store_true", help="允许面板访问 GitHub，并重建控制器")
    selection.add_argument("--restore", action="store_true", help="恢复原来的禁止回源配置，并重建控制器")
    args = parser.parse_args()
    require(sys.platform == "linux" and os.geteuid() == 0, "请在面板所在 Linux 宿主机使用 root。")
    os.umask(0o077)
    info = installation()
    # Lock a stable, root-owned directory across the service stop/start.
    lock_dir = os.open(ROOT, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        fcntl.flock(lock_dir, fcntl.LOCK_EX | fcntl.LOCK_NB)
        apply(args, info)
    finally:
        os.close(lock_dir)


def apply(args, info):
    current = record()
    original = BRIDGE.read_bytes()
    online = original == bridge(True)
    require(online or original == bridge(False), "已自定义更新通信配置，未覆盖。")
    ready(current)
    verify(current, online, info)
    print("面板", current["Version"], "·", "已允许 GitHub" if online else "禁止 GitHub 回源", "· 更新服务在线")
    if not args.enable and not args.restore:
        print("预检通过，未修改配置。")
        return
    if online == args.enable:
        print("当前已是所选策略，未重建。")
        return
    if args.enable:
        require(current["Version"] == "v2.6.3", "请先通过更新中心完成 v2.6.3 升级。")
    if os.path.lexists(SAVED):
        require(trusted(SAVED).read_bytes() == bridge(False), "原配置备份不匹配。")
    else:
        require(not online, "原配置备份丢失。")
        with SAVED.open("xb") as f:
            f.write(original)
            f.flush()
            os.fsync(f.fileno())
    print("保留当前镜像和数据卷，正在重建面板容器…", flush=True)
    signal.signal(signal.SIGHUP, lambda *_: sys.exit(1))
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(1))
    switch(current, online, info)
    print("已允许 GitHub。刷新更新中心，点击「检查更新」。" if args.enable else "已恢复禁止回源。")


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, ValueError, KeyError, subprocess.TimeoutExpired) as exc:
        sys.exit(f"操作未完成，请保留原数据卷并核对配置。{exc}")
