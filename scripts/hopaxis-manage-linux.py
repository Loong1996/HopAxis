#!/usr/bin/env python3
"""Local Linux lifecycle helper. Only fixed roles, paths, commands and installer records."""
import ctypes
import fcntl
import hashlib
import json
import os
from pathlib import Path
import pwd
import re
import shutil
import signal
import stat
import subprocess
import sys
import tempfile
import time
from contextlib import contextmanager, nullcontext

CONFIG = Path("/etc/hopaxis")
LIB = Path("/usr/local/lib/hopaxis")
PROGRAM = Path("/usr/local/bin/hopaxis")
INIT = Path("/etc/init.d")
SYSTEM = Path("/etc/systemd/system")
STATE = Path("/var/lib/hopaxis")
PRIVATE = Path("/var/lib/private/hopaxis")
RUN = Path("/run")
PROC = Path("/proc")
LOG = Path("/var/log")
ENV = {"PATH": "/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL": "C"}
JOURNAL = CONFIG / ".node-install"
HEX = r"[a-f0-9]{64}"


def require(ok, message):
    if not ok:
        raise SystemExit(message)


def run(*args, env=ENV, **kw):
    result = subprocess.run(args, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                            stdin=subprocess.DEVNULL if "input" not in kw else None,
                            timeout=120, **kw)
    require(result.returncode == 0, f"{args[0]} 操作失败，请在本机核对服务、权限或安装记录。")
    return result.stdout.decode().rstrip("\n")


def exists(path):
    return path.exists() or path.is_symlink()


def safe_dir(path, private=False):
    require(path.resolve(strict=True) == path and path.is_dir(), f"目录缺失或含链接 {path}")
    for parent in (path, *path.parents):
        info = parent.stat()
        require(info.st_uid == 0 and not info.st_mode & 0o022, f"目录属主或权限不安全 {parent}")
    if private:
        require(stat.S_IMODE(path.stat().st_mode) == 0o700, f"需要 0700 私有目录 {path}")


def regular(path):
    info = path.lstat()
    require(stat.S_ISREG(info.st_mode) and info.st_nlink == 1, f"文件类型或链接异常 {path}")
    return path


def read(path):
    require(regular(path).stat().st_size <= 1048576, f"文件过大 {path}")
    return path.read_text().rstrip("\n")


def digest(path):
    h = hashlib.sha256()
    with regular(path).open("rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def managed(path):
    record = CONFIG / (".installed-" + path.name)
    safe_dir(path.parent)
    require(digest(path) == read(record), f"安装摘要不符 {path}")
    return record


def write(path, value):
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as tmp:
        tmp.write((value + "\n").encode())
    os.replace(tmp.name, path)


@contextmanager
def lock(path):
    with os.fdopen(os.open(path, os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o600), "rb+") as fd:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        yield


def confirm(phrase):
    require(sys.stdin.isatty() and sys.stderr.isatty(), "必须通过交互式 SSH 终端确认。")
    print("请核实目标，输入下列完整内容确认，回车取消。\n" + phrase, file=sys.stderr)
    require(input() == phrase, "已取消，未执行。")


def password():
    # Do not fall back to echoed input when there is no controlling terminal.
    import termios
    attrs = termios.tcgetattr(0)
    hidden = attrs.copy()
    hidden[3] &= ~termios.ECHO
    try:
        termios.tcsetattr(0, termios.TCSAFLUSH, hidden)
        print("新管理员密码（12–72 字节，隐藏输入）", file=sys.stderr)
        first = input().encode()
        print("再次输入新密码", file=sys.stderr)
        require(first == input().encode() and 12 <= len(first) <= 72, "两次密码不同或长度不符。")
        return first
    finally:
        termios.tcsetattr(0, termios.TCSAFLUSH, attrs)


def render(role, manager):
    name = "hopaxis-" + role
    require(manager in ("openrc", "sysv"), "无效的服务管理器。")
    safe_dir(INIT)
    for folder in (SYSTEM, Path("/usr/lib/systemd/system"), Path("/lib/systemd/system")):
        require(not any(exists(folder / (name + suffix)) for suffix in (".service", ".service.d")),
                "已有 systemd 服务或覆盖目录，拒绝混装。")
    require(not exists(PRIVATE / role), "已存在 systemd 私有数据，拒绝接管。")
    if exists(INIT / name):
        managed(INIT / name)
        require(f"# HopAxis {manager}\n" in read(INIT / name), "不能直接切换服务管理器。")
    command = f"/usr/bin/python3 -I -B {LIB}/hopaxis-manage-linux.py init {role}"
    if manager == "openrc":
        return f"""#!/sbin/openrc-run
# HopAxis openrc
depend() {{ need net; }}
start() {{ {command} start; }}
stop() {{ {command} stop; }}
status() {{ {command} status; }}"""
    return f"""#!/bin/sh
# HopAxis sysv
### BEGIN INIT INFO
# Provides:          {name}
# Required-Start:    $local_fs $network
# Required-Stop:     $local_fs $network
# Default-Start:     2 3 4 5
# Default-Stop:      0 1 6
# Short-Description: HopAxis {role}
### END INIT INFO
exec {command} "$1"
""".rstrip()


def account(role):
    name = "hopaxis-" + role
    user = pwd.getpwnam(name)
    require(user.pw_uid > 0 and user.pw_gid > 0 and user.pw_shell in ("/sbin/nologin", "/usr/sbin/nologin", "/bin/false")
            and read(CONFIG / (".user-" + role)) == f"{user.pw_uid}:{user.pw_gid}",
            "服务账号或安装记录不符。")
    return user


def prepare(role, manager):
    safe_dir(CONFIG, True)
    render(role, manager)
    require(Path("/usr/bin/python3").is_file(), "需要 /usr/bin/python3。")
    name = "hopaxis-" + role
    record = CONFIG / (".user-" + role)
    if not exists(record):
        require(not exists(STATE / role), "拒绝接管现有数据。")
        try:
            pwd.getpwnam(name)
        except KeyError:
            if shutil.which("useradd", path=ENV["PATH"]):
                run("useradd", "--system", "--user-group", "--no-create-home", "--home-dir", "/nonexistent",
                    "--shell", "/bin/false", name)
            else:
                run("addgroup", "-S", name)
                run("adduser", "-S", "-D", "-H", "-s", "/bin/false", "-G", name, name)
        else:
            raise SystemExit("已存在同名账号，拒绝接管。")
        user = pwd.getpwnam(name)
        write(record, f"{user.pw_uid}:{user.pw_gid}")
    user = account(role)
    if not exists(STATE):
        STATE.mkdir()
        STATE.chmod(0o755)
    safe_dir(STATE)
    require(STATE.stat().st_mode & 1, "服务账号需要遍历 /var/lib/hopaxis 的权限。")
    if exists(STATE / role):
        ensure_data(role, user)


def ensure_data(role, user):
    safe_dir(STATE)
    data = STATE / role
    if not exists(data):
        data.mkdir(mode=0o700)
        os.chown(data, user.pw_uid, user.pw_gid)
    require(data.is_dir() and not data.is_symlink() and data.stat().st_uid == user.pw_uid
            and stat.S_IMODE(data.stat().st_mode) == 0o700, "服务私有目录不符。")


def service_env(role):
    env = ENV.copy()
    if role == "node":
        env.update(HOPAXIS_REALM=str(LIB / "realm"), HOPAXIS_GOST=str(LIB / "gost"),
                   HOPAXIS_ALLOW_BBR="1", HOPAXIS_ALLOW_BBR_PERSIST="1")
    files = [CONFIG / (role + ".env")]
    if role == "node":
        for name in ("fxp.env", "forwardxwg.env"):
            if exists(CONFIG / name):
                managed(CONFIG / name)
                files.append(CONFIG / name)
    for path in files:
        if role == "controller" and not exists(path):
            continue
        for line in read(path).splitlines():
            if not line or line.startswith("#"):
                continue
            key, _, value = line.partition("=")
            require(_ and re.fullmatch(r"HOPAXIS_[A-Z0-9_]+", key) and key != "HOPAXIS_DATA",
                    "配置只接受逐行 HOPAXIS_变量=值，不能改写数据目录。")
            if value.startswith('"'):
                require(len(value) > 1 and value.endswith('"'), "配置引号未闭合。")
                value = re.sub(r'\\(["\\])', r'\1', value[1:-1])
            env[key] = value
    return env


def pid_status(pidfile, user, role):
    if not exists(pidfile):
        return None
    pid, start = read(pidfile).split()
    require(pid.isdigit() and int(pid) > 1, "PID 记录无效。")
    proc = PROC / pid
    if not proc.exists():
        return None
    fields = (proc / "stat").read_text().split()
    if fields[2] == "Z" or fields[21] != start:
        return None
    expected = ([b"bbr-host", b"--mode", b"native", b"--from-config", b"--network"] if role == "bbr-host" else
                [role.encode(), b"--data", os.fsencode(STATE / role)])
    cmd = (proc / "cmdline").read_bytes().split(b"\0")
    require(proc.stat().st_uid == user.pw_uid and (proc / "exe").samefile(PROGRAM)
            and cmd[1:1+len(expected)] == expected, "已有进程与服务身份不符。")
    return int(pid)


def stop_child(pid, pidfile, user, role):
    if hasattr(os, "pidfd_open") and hasattr(signal, "pidfd_send_signal"):
        fd = os.pidfd_open(pid)
        require(pid_status(pidfile, user, role) == pid, "服务进程已变更。")
        signal.pidfd_send_signal(fd, signal.SIGTERM)
        os.close(fd)
    else:
        require(pid_status(pidfile, user, role) == pid, "服务进程已变更。")
        os.kill(pid, signal.SIGTERM)
    for _ in range(450):
        if not pid_status(pidfile, user, role):
            break
        time.sleep(0.1)
    else:
        raise SystemExit("服务仍在停止，未强行终止。")
    pidfile.unlink()


def start_child(name, args, env, pidfile, user, role):
    log = LOG / (name + ".log")
    with os.fdopen(os.open(log, os.O_CREAT | os.O_APPEND | os.O_WRONLY | os.O_NOFOLLOW, 0o600), "ab") as out:
        require(ctypes.CDLL(None).prctl(38, 1, 0, 0, 0) == 0, "无法启用 no_new_privs。")
        child = subprocess.Popen(args, env=env, stdin=subprocess.DEVNULL, stdout=out, stderr=out,
                                 start_new_session=True, cwd="/", user=user.pw_uid, group=user.pw_gid, extra_groups=[])
        write(pidfile, f"{child.pid} " + (PROC / str(child.pid) / "stat").read_text().split()[21])
        time.sleep(0.3)
        require(child.poll() is None and pid_status(pidfile, user, role), "服务启动失败，请查看本机日志。")


def bbr_service(start):
    # Only the signed, fixed BBR protocol runs as root. No Node environment,
    # enrollment token, data directory or proxy is passed to the helper.
    role = "bbr-host"
    pidfile = RUN / "hopaxis-bbr.pid"
    root = pwd.getpwuid(0)
    pid = pid_status(pidfile, root, role)
    if pid and not start:
        stop_child(pid, pidfile, root, role)
    if not pid and start:
        managed(PROGRAM)
        args = [PROGRAM, role, "--mode", "native", "--from-config", "--network"]
        start_child("hopaxis-bbr", args, ENV, pidfile, root, role)


def init_service(role, action):
    name = "hopaxis-" + role
    managed(INIT / name)
    user = account(role)
    pidfile = RUN / (name + ".pid")
    pid = pid_status(pidfile, user, role)
    if action in ("status", "state"):
        print("active" if pid else "inactive")
        if not pid and action == "status":
            raise SystemExit(3)
        return
    require(action in ("start", "stop", "restart"), "不支持此服务操作。")
    if role == "node" and action != "start" and exists(RUN / "hopaxis-bbr.pid"):
        bbr_service(False)
    if pid and action != "start":
        stop_child(pid, pidfile, user, role)
        pid = None
    if action == "stop" or pid:
        return
    managed(PROGRAM)
    env = service_env(role)
    ensure_data(role, user)
    args = [PROGRAM, role, "--data", STATE / role]
    if role == "node":
        # The service never gets access to /etc/hopaxis. Credential copies
        # live under a root-controlled directory and are read-only to its UID.
        credentials = RUN / name
        if not exists(credentials):
            credentials.mkdir()
            os.chmod(credentials, 0o711)
        safe_dir(credentials)
        for key in ("enrollment-token", "node-proxy"):
            if key == "node-proxy" and not exists(CONFIG / key):
                continue
            dst = credentials / key
            write(dst, read(CONFIG / key))
            os.chown(dst, user.pw_uid, user.pw_gid)
            os.chmod(dst, 0o400)
            if key == "enrollment-token":
                args += ["--token-file", dst]
            else:
                env["HOPAXIS_PROXY_FILE"] = str(dst)
    if role == "node" and env.get("HOPAXIS_FINGERPRINT"):
        try:
            bbr_service(True)
        except (OSError, SystemExit) as error:
            print("BBR 辅助服务未就绪，请查看本机日志。", error, file=sys.stderr)
    try:
        start_child(name, args, env, pidfile, user, role)
    except (OSError, SystemExit):
        if role == "node" and exists(RUN / "hopaxis-bbr.pid"):
            bbr_service(False)
        raise


def no_mounts(data):
    # A bind mount can have the same device ID as its parent.
    mounts = (PROC / "self/mountinfo").read_text().splitlines()
    require(mounts, "不能核对挂载点。")
    for line in mounts:
        mount = Path(line.split()[4])
        require(data != mount and data not in mount.parents, f"发现嵌套或独立挂载，请人工处理 {data}")


def role_data(role, systemd):
    path = STATE / role
    if systemd and STATE.is_symlink():
        require(STATE.resolve(strict=True) == PRIVATE, "角色目录父链接异常。")
        safe_dir(PRIVATE)
        path = PRIVATE / role
    else:
        safe_dir(STATE)
    if path.is_symlink():
        require(systemd and path.resolve(strict=True) == PRIVATE / role, "数据目录链接不属于本角色。")
        safe_dir(PRIVATE)
        path = PRIVATE / role
    require(path.is_dir() and not path.is_symlink() and stat.S_IMODE(path.stat().st_mode) == 0o700,
            "缺少独立的 0700 角色目录。")
    if not systemd:
        require(path.stat().st_uid == account(role).pw_uid, "数据目录属主不符。")
    db = path / (role + ".db")
    if role == "controller" and exists(path / "controller.db.external"):
        db = path / "controller.db.external"
    regular(db)
    for suffix in (".lock", "-wal", "-shm", "-journal"):
        aux = path / (role + ".db" + suffix)
        if exists(aux):
            regular(aux)
    no_mounts(path)
    return path


def journal_files(mode):
    if not exists(JOURNAL):
        return []
    safe_dir(JOURNAL, True)
    require(read(JOURNAL / "request").splitlines()[0] == mode, "其他部署方式的 Node 记录，拒绝清理。")
    allowed = {"request", "manifest", "proxy", "marker", "ready", "online", "bbr","features"}
    if mode == "docker":
        allowed |= {"cid", "image", "compose.sha256", "removed"}
    files = sorted(JOURNAL.iterdir())
    for path in files:
        require(path.name in allowed, "存在未知 Node 记录，拒绝清理。")
        regular(path)
    return files


def native(role, action):
    name = "hopaxis-" + role
    unit = name + ".service"
    alt = INIT / name
    systemd = not exists(alt)
    service = SYSTEM / unit if systemd else alt
    ctl = ["systemctl", "--system", "--no-pager", "--no-ask-password"]
    drop = SYSTEM / (unit + ".d")
    bbr = SYSTEM / "hopaxis-bbr.service"

    def check():
        record = managed(service)
        extras = []
        if systemd:
            def prop(key):
                return run(*ctl, "show", "--property=" + key, "--value", unit)
            require(prop("FragmentPath") == str(service) and prop("ActiveState") in ("inactive", "failed"),
                    "请先停止服务并核对来源。")
            if role == "node" and exists(bbr):
                extras += [bbr, managed(bbr)]
                for key, valid in (("FragmentPath", {str(bbr)}), ("DropInPaths", {""}), ("ActiveState", {"inactive", "failed"})):
                    require(run(*ctl, "show", "--property=" + key, "--value", bbr.name) in valid,
                            "请停止并核对 BBR 辅助服务和覆盖目录。")
            if exists(drop):
                safe_dir(drop)
                for path in sorted(drop.iterdir()):
                    if role == "node" and path.name == "30-onboarding.conf":
                        require(read(path) == "[Service]\nLoadCredential=manager-proxy:/etc/hopaxis/node-proxy\n"
                                "Environment=HOPAXIS_PROXY_FILE=%d/manager-proxy", "代理覆盖设置已修改。")
                    elif role == "node" and path.name in ("60-fxp.conf", "61-forwardxwg.conf"):
                        extras.append(managed(path))
                    else:
                        raise SystemExit("存在手工覆盖项，拒绝清理。")
                    extras.append(path)
            require(prop("DropInPaths").split() == [str(p) for p in extras if p.parent == drop],
                    "存在外部覆盖项，拒绝清理。")
        else:
            require(not exists(SYSTEM / unit) and not pid_status(RUN / (name + ".pid"), account(role), role),
                    "请先停止原生服务。")
        if action == "uninstall":
            return service, record, None, [bbr] if bbr in extras else [], None
        data = role_data(role, systemd)
        require(not exists(data / "update.json") and
                not exists(data / "controller-updates/private/journal.json"),
                "受管更新仍在使用该目录，请按更新恢复流程先解除绑定。")
        if action == "passwd":
            require(role == "controller" and not exists(data / "controller.db.external")
                    and not exists(data / "controller.db.switch"),
                    "仅支持本机 SQLite。外部主库请使用绑定环境运行 hopaxis passwd。")
            managed(PROGRAM)
        else:
            names = ["controller.env"] if role == "controller" else ["node.env", "node-proxy", "enrollment-token", "fxp.env", "forwardxwg.env"]
            extras += [regular(CONFIG / n) for n in names if exists(CONFIG / n)]
            if role == "node":
                extras += journal_files("native")
                for item in ("fxp.env", "forwardxwg.env"):
                    if exists(CONFIG / item):
                        extras.append(managed(CONFIG / item))
                if not systemd and exists(RUN / name):
                    safe_dir(RUN / name)
                    for path in (RUN / name).iterdir():
                        require(path.name in ("node-proxy", "enrollment-token"), "存在未知凭据。")
                        extras.append(regular(path))
            for path in (LOG / (name + ".log"), RUN / (name + ".pid")):
                if not systemd and exists(path):
                    extras.append(regular(path))
        # A freshly created deployment at the same path must be reconfirmed.
        snapshot = [(p.stat().st_dev, p.stat().st_ino) for p in [service, record, data, *extras]]
        return service, record, data, extras, snapshot

    plan = check()
    _, record, data, extras, _ = plan
    print("维护前先备份并验证可恢复性。保留共享程序、驱动、系统账号、外部数据库和第三方证书。", flush=True)
    if action == "passwd":
        print("仅离线更新管理员密码，保留两步验证与恢复码，旧密码文件失效。", flush=True)
        confirm(f"passwd {data}")
        secret = password()
        require(check() == plan, "部署已改变。")
        identity = {}
        if not systemd:
            user = account(role)
            identity = dict(user=user.pw_uid, group=user.pw_gid, extra_groups=[])
        run(PROGRAM, "passwd", "--data", data, input=secret, **identity)
        print("密码已更新，请启动控制器验证密码和二次验证。")
        return
    print("将移除", service, record, flush=True)
    if action == "purge":
        print("永久删除整个角色目录及下列本机文件", data, *extras, sep="\n", flush=True)
        confirm(f"DELETE {role} {data} BACKUP-VERIFIED")
    else:
        print("保留所有数据和配置。", flush=True)
        confirm(f"uninstall {name}")
    require(check() == plan, "部署已改变。")
    # Take the same exclusive lock as persist.Open before disabling the service.
    # A manual foreground process may still be using a stopped unit's database.
    with lock(data / (role + ".db.lock")) if data else nullcontext():
        if systemd:
            run(*ctl, "disable", unit)
        elif "# HopAxis openrc\n" in read(alt):
            if exists(Path("/etc/runlevels/default") / name):
                run("rc-update", "del", name, "default")
        else:
            run("update-rc.d", "-f", name, "remove")
        require(check() == plan, "服务状态已改变。")
        if action == "purge":
            # Never recurse through config, a symlink or an arbitrary supplied path.
            require(shutil.rmtree.avoids_symlink_attacks, "系统不支持安全目录清理。")
            shutil.rmtree(data)
            if data == PRIVATE / role and (STATE / role).is_symlink():
                (STATE / role).unlink()
            for path in extras:
                path.unlink()
            for folder in (drop, JOURNAL, RUN / name):
                if folder.is_dir() and any(p.parent == folder for p in extras):
                    folder.rmdir()
        if action == "uninstall" and bbr in extras:
            bbr.unlink()
        service.unlink()
        if action == "purge":
            record.unlink()
        if systemd:
            run(*ctl, "daemon-reload")
    print("服务已卸载。Node 身份还需在控制器单独撤销。")


class DockerInstall:
    """Only deployments created by install-panel-docker or join-node, never arbitrary YAML."""
    def __init__(self, role, folder, project, temporary):
        self.role = role
        self.project = project
        self.folder = folder
        self.env = dict(ENV, HOME=temporary, DOCKER_CONFIG=temporary, COMPOSE_DISABLE_ENV_FILE="1",
                        DOCKER_HOST="unix:///var/run/docker.sock")
        self.volumes = {"/data": project + "-data"}
        self.binds = {}
        self.compose = True
        self.files = []
        self.yaml = folder / "compose.yaml"
        self.compose_args = ["-f", self.yaml]
        self.update_root = None
        self.updated_cid = ""
        if role == "controller":
            require(project == "hopaxis-panel", "仅维护安装器创建的 hopaxis-panel 项目。")
            safe_dir(folder, True)
            require(re.fullmatch(r"/[a-zA-Z0-9_./-]+", str(folder)), "项目目录不安全。")
            self.journal = folder / ".install"
            self.removed = folder / ".removed"
            (self.marker, self.version, profile, addr, port, url, pin, cache,
             self.image, checksum) = read(self.journal).split()
            require(re.fullmatch("[0-9a-f]{32}", self.marker) and re.fullmatch(HEX, pin)
                    and cache in ("0", "1") and digest(self.yaml) == checksum, "安装记录或 Compose 摘要不符。")
            if cache == "1":
                self.volumes["/node-packages"] = project + "-packages"
            # The published port in .install can differ from the listener.
            # Compare the exact command in the hash-verified installer file.
            commands = [line.strip() for line in read(self.yaml).splitlines()
                        if line.lstrip().startswith("command:")]
            allowed = {f'command: ["controller", "--listen", ":{p}"]': f":{p}" for p in (9800, 9810)}
            require(len(commands) == 1 and commands[0] in allowed, "请核对安装器生成的控制器监听命令。")
            self.cmd = ["controller", "--listen", allowed[commands[0]]]
            self.files = [self.journal, self.yaml]
            for name in (".ready", "controller-ca.pem", "admin-password"):
                if exists(folder / name):
                    self.files.append(regular(folder / name))
            tool, sums = folder / "hopaxis-panel.py", folder / ".panel-sums"
            if exists(tool) or exists(sums):
                require(exists(sums) and digest(sums) == pin, "本机维护工具的原始清单不符。")
                self.files.append(sums)
                if exists(tool):
                    names = [row.split() for row in read(sums).splitlines()]
                    require([row for row in names if len(row) > 1 and row[1] == "hopaxis-manage-linux.py"] ==
                            [[digest(tool), "hopaxis-manage-linux.py"]], "本机维护工具内容已改变。")
                    self.files.append(tool)
        else:
            safe_dir(CONFIG, True)
            self.files = journal_files("docker")
            self.bbr_env = []
            if exists(JOURNAL / "bbr"):
                grants = read(JOURNAL / "bbr")
                require(re.fullmatch("[01]:[01]", grants), "BBR 安装记录无效。")
                self.bbr_env = ["HOPAXIS_BBR_HOST=1", "HOPAXIS_ALLOW_BBR=" + grants[0],
                                "HOPAXIS_ALLOW_BBR_PERSIST=" + grants[2]]
            if exists(JOURNAL / "features"):
                features = read(JOURNAL / "features").splitlines()
                allowed = {"HOPAXIS_ALLOW_"+name for name in ("SUPPORT","STREAM","MANAGED_WG","FORWARDXWG","MIMIC",
                            "INGRESS","KERNELS","MANAGEMENT_RELAYS")} | {"HOPAXIS_ENABLE_IPTABLES","HOPAXIS_ENABLE_NFT"}
                known = {}
                for entry in features:
                    key, eq, value = entry.partition("=")
                    require(eq and key not in known and (
                        key in allowed and value in ("0","1") or key=="HOPAXIS_ALLOW_UPDATES" and value=="0" or
                        key=="HOPAXIS_INGRESS_PORTS" and re.fullmatch("[tcpud0-9/,]{0,4096}",value) or
                        key=="HOPAXIS_MANAGED_WG_PEERS" and re.fullmatch("[0-9a-fA-F.:/,]{0,4096}",value) or
                        key=="HOPAXIS_UPDATE_BRIDGE" and value=="/run/hopaxis-update" or
                        key=="HOPAXIS_KERNEL_MANIFEST" and re.fullmatch(HEX,value) and value==read(JOURNAL / "manifest")),
                        "节点授权记录无效。")
                    known[key] = value
                require(allowed <= known.keys() and ("HOPAXIS_KERNEL_MANIFEST" in known)==(known["HOPAXIS_ALLOW_KERNELS"]=="1"),
                        "节点授权记录不完整。")
                self.bbr_env += features
            self.journal = JOURNAL / "request"
            self.removed = JOURNAL / "removed"
            req = read(self.journal).splitlines()
            require(len(req) >= 11 and req[1] in ("0", "1") and project == "hopaxis-node",
                    "未找到 Docker Node 部署记录。")
            self.compose = req[1] == "1"
            self.version = req[2]
            self.marker = read(JOURNAL / "marker")
            self.image = read(JOURNAL / "image")
            require(re.fullmatch("[A-Za-z0-9]{8,64}", self.marker), "节点标识无效。")
            secrets = CONFIG / ("compose-node" if self.compose else "docker-node." + self.marker)
            require(folder == secrets if self.compose else folder == CONFIG, "Node 目录或部署方式不符。")
            safe_dir(secrets, True)
            self.secrets = secrets
            for key in ("proxy", "token"):
                self.binds["/run/secrets/" + key] = str(secrets / key)
                self.files.append(regular(secrets / key))
            require(not read(secrets / "token") and digest(secrets / "proxy") == digest(JOURNAL / "proxy"),
                    "绑定凭据已变化。")
            if self.compose:
                require(digest(self.yaml) == read(JOURNAL / "compose.sha256"), "缺少原始 Compose 摘要或文件已修改。")
                self.files.append(self.yaml)
            self.cmd = ["node", "--data", "/data", "--id", req[4], "--controller", req[5],
                        "--fingerprint", req[6], "--token-file", "/run/secrets/token",
                        "--proxy-file", "/run/secrets/proxy"]
            if req[7]:
                self.cmd += ["--announce-address", req[7]]
            if req[8]:
                self.cmd += ["--name", req[8]]
            for option in req[11:]:
                if option == "allow-management-relays=1":
                    self.cmd.append("--allow-management-relays")
                elif option.startswith("kernel-actions="):
                    self.cmd += ["--kernel-actions", option.split("=")[1], "--kernel-manifest", read(JOURNAL / "manifest")]
                else:
                    raise SystemExit("无法辨认原授权。")
        require(re.fullmatch("sha256:" + HEX, self.image) and re.fullmatch(r"dev|v2\.\d+\.\d+", self.version),
                "安装镜像或版本无效。")
        self.tag = "hopaxis:dev" if self.version == "dev" else "ghcr.io/loong1996/hopaxis:" + self.version[1:]
        if exists(self.removed):
            require(read(self.removed) == self.marker, "卸载记录异常。")
            if self.removed not in self.files:
                self.files.append(self.removed)
        self.record_digest = digest(self.journal)
        if role=="node" and "HOPAXIS_UPDATE_BRIDGE=/run/hopaxis-update" in self.bbr_env:
            require(self.compose and "HOPAXIS_ALLOW_UPDATES=0" not in self.bbr_env, "更新授权与部署方式不符。")
            self.update_root = UPDATE_DIR / project / "node"
            self.verify_updater()
        elif role == "controller" and exists(UPDATE_DIR / project / role):
            self.update_root = UPDATE_DIR / project / role
            self.verify_updater()
        else:
            require(not exists(UPDATE_DIR / project) and
                    (role != "controller" or not exists(SYSTEM / f"hopaxis-update-{project}-controller.service")),
                    "受管更新项目请先核实宿主更新服务。")

    def verify_panel_updater(self):
        # A setup-updates installation adds an exact bridge and, after
        # the first upgrade, a separate immutable-image override. Never
        # feed an arbitrary Compose overlay to the Docker daemon.
        root = self.update_root
        private, mailbox = root / "private", root / "mailbox"
        bridge = root / "bridge.json"
        unit = SYSTEM / f"hopaxis-update-{self.project}-controller.service"
        safe_dir(SYSTEM)
        safe_dir(root)
        safe_dir(private, True)

        def owned(path):
            info = regular(path).stat()
            require(info.st_uid == 0 and not info.st_mode & 0o022, f"文件所有者或权限异常 {path}")
            return path

        self.update_files = [owned(unit), owned(bridge)]
        self.update_unit = unit
        program = PROGRAM
        if exists(root / "supervisor") or exists(root / "supervisor.sha256"):
            program = owned(root / "supervisor")
            stamp = owned(root / "supervisor.sha256")
            require(read(stamp) == digest(program), "面板更新程序的安装记录不一致。")
            self.update_files.extend([program, stamp])
        require(os.access(owned(program), os.X_OK), "宿主更新程序不可用。")
        safe_dir(program.parent)
        require(not exists(unit.with_name(unit.name + ".d")), "更新服务存在额外配置。")
        expected = "\n".join([
            "[Unit]", "Description=HopAxis local image update service", "After=docker.service", "Requires=docker.service",
            "[Service]", "Type=exec", "UMask=0077", "Environment=DOCKER_HOST=unix:///var/run/docker.sock",
            f"EnvironmentFile=-{root}/source.env", f"WorkingDirectory={self.folder}",
            f"ExecStart={program} update-host --project {self.project} --service controller --file {self.yaml} "
            f"--file {bridge} --state {private} --bridge {mailbox}",
            "Restart=on-failure", "RestartSec=10s", "PrivateTmp=true", "NoNewPrivileges=true",
            "[Install]", "WantedBy=multi-user.target"])
        require(read(unit) == expected, "更新服务不是此安装器创建的标准面板任务。")
        self.updater_unit()
        if exists(root / "source.env"):
            owned(root / "source.env")  # Local permissions, never evaluated or removed here.

        environment = {"HOPAXIS_UPDATE_BRIDGE": "/run/hopaxis-update"}
        def bridge_file():
            return json.dumps({"services":{"controller":{"environment":environment,
                               "volumes":[str(mailbox) + ":/run/hopaxis-update"]}}}, separators=(",", ":"))
        saved = private / "bridge.before-github.json"
        if exists(saved):
            require(self.version == "v2.6.1" and read(owned(saved)) == bridge_file(), "原始更新配置备份不符。")
            self.update_files.append(saved)
            if read(bridge) != bridge_file():
                environment.update(HOPAXIS_MIRROR_ONLY="0", HOPAXIS_SUMS_VERSION="v2.6.1")
        require(read(bridge) == bridge_file(), "通信目录、回源策略或 Compose 叠加配置已修改。")
        self.compose_args += ["-f", bridge]
        owned(private / "journal.json")
        owned(private / "lock")
        if exists(private / "image.override.json"):
            owned(private / "image.override.json")

    def updater_unit(self):
        ctl = ["systemctl","--system","--no-pager","--no-ask-password"]
        unit = self.update_unit
        require(run(*ctl, "show", unit.name, "--property=FragmentPath", "--value") == str(unit)
                and not run(*ctl,"show",unit.name,"--property=DropInPaths","--value"),
                "更新服务被覆盖，请先核实。")
        return ctl

    def verify_updater(self):
        root = self.update_root
        private, mailbox = root / "private", root / "mailbox"
        if self.role == "controller":
            self.verify_panel_updater()
        else:
            self.update_unit = SYSTEM / "hopaxis-update-hopaxis-node-node.service"
            safe_dir(root, True)
            safe_dir(private, True)
            unit_record = managed(self.update_unit)
            program_record = CONFIG / ".installed-hopaxis-update-node-supervisor"
            require(digest(root / "supervisor") == read(program_record) and
                    not exists(self.update_unit.with_name(self.update_unit.name + ".d")), "宿主更新服务已改变。")
            self.update_files = [self.update_unit, unit_record, root / "supervisor", program_record]
        require(not mailbox.is_symlink() and mailbox.is_dir() and mailbox.stat().st_uid == 65532 and
                stat.S_IMODE(mailbox.stat().st_mode) == 0o700, "更新通信目录异常。")
        self.update_hashes = [digest(p) for p in self.update_files]
        record = json.loads(read(private / "journal.json"))
        sources = "|".join(map(str, self.compose_args[1::2]))
        require(record.get("Identity") == f"docker/{self.project}/{self.role}/{self.role}/{sources}/{mailbox}"
                and record.get("DataMount") == "volume:" + self.volumes["/data"]
                and not record.get("Pending"), "更新项目、数据卷或当前任务不允许维护。")
        active = record["Active"]
        overlay = private / "image.override.json"
        if exists(overlay):
            self.version, self.image = active["Version"], active["Digest"]
            self.updated_cid = record.get("Container", "")
            require(re.fullmatch("sha256:" + HEX, self.image) and re.fullmatch(HEX, self.updated_cid)
                    and re.fullmatch(r"v2\.\d+\.\d+", self.version), "无法核实更新后的容器身份。")
            self.tag = "hopaxis-local-update:" + self.image.split(":")[1]
            require(json.loads(read(overlay)) == {"services":{self.role:{"image":self.tag,"pull_policy":"never"}}},
                    "受管镜像覆盖文件不符。")
            self.compose_args += ["-f", overlay]
        else:
            require(active == {"Version":self.version,"Digest":self.image} and not record.get("Container"),
                    "更新历史与安装镜像不符。")

    def updater(self, action):
        if not self.update_root:
            return
        unit = self.update_unit
        root = self.update_root
        ctl = self.updater_unit()
        if action == "start":
            run(*ctl, "enable", "--now", unit.name)
            return
        if action == "enable":
            run(*ctl, "enable", unit.name)
            return
        run(*ctl, "disable", "--now", unit.name)
        # Do not follow, open or recursively remove files in the node-writable
        # mailbox. Unlink known regular records only after stopping the owner.
        with lock(root / "private" / "lock"):
            require(not json.loads(read(root / "private" / "journal.json")).get("Pending"),
                    "存在未结束的更新任务，已暂停宿主更新服务。")
            if action != "remove":
                return
            for directory, names in [(root / "private", {"lock","journal.json","image.override.json"}),
                                     (root / "mailbox", {"status.json","request.json","proof.json"})]:
                for path in directory.iterdir():
                    if path.name in names:
                        self.update_files.append(regular(path))
            for path, stamp in zip(self.update_files, self.update_hashes):
                require(digest(path) == stamp, "更新服务配置在操作期间发生变化。")
            for path in self.update_files:
                path.unlink()
        run(*ctl, "daemon-reload")
        for path in [root / "private",root / "mailbox",root,root.parent,UPDATE_DIR]:
            if not any(path.iterdir()):
                path.rmdir()
        if exists(root):
            print("保留了自定义更新源或未识别的更新文件，请自行核实。", root)

    def docker(self, *args, **kw):
        return run("docker", *args, env=self.env, **kw)

    def inspect(self, kind, key):
        import json
        return json.loads(self.docker(kind, "inspect", "--format", "{{json .}}", key))

    def volume(self, name, expected):
        data = self.inspect("volume", name)
        require(data["Name"] == name and data["Driver"] == data["Scope"] == "local" and not data.get("Options")
                and (data.get("Labels") or {}).get("io.hopaxis.install") == self.marker,
                f"卷名、驱动、选项或归属异常 {name}")
        users = self.docker("container", "ls", "--all", "--quiet", "--no-trunc", "--filter", "volume=" + name)
        require(users == expected, f"卷被其他容器占用或引用不符 {name}")
        return data.get("CreatedAt"), data.get("Mountpoint")

    def check(self, stopped=True, new=False):
        selector = ("label=com.docker.compose.project=" + self.project if self.compose
                    else "name=^/hopaxis-node$")
        cid = self.docker("container", "ls", "--all", "--quiet", "--no-trunc", "--filter", selector)
        removed = exists(self.removed) and not new
        require(not cid if removed else re.fullmatch(HEX, cid), "未找到唯一原容器，或有同名项目。")
        if self.compose:
            require(not exists(self.folder / ".env"), "请先核查项目中的 .env，拒绝自动装载。")
        volumes = [self.volume(v, cid) for v in self.volumes.values()]
        if removed:
            return "", "removed", volumes
        if self.role == "node" and not new:
            require(cid in (read(JOURNAL / "cid"), self.updated_cid), "Node 容器 ID 已变化。")
        data = self.inspect("container", cid)
        config, host = data["Config"], data["HostConfig"]
        labels = config.get("Labels") or {}
        state = data["State"]["Status"]
        require(data["Id"] == cid and data["Image"] == self.image and config["User"] == "65532:65532"
                and config["Entrypoint"] == ["/usr/local/bin/hopaxis"] and config["Cmd"] == self.cmd
                and not host["Privileged"] and host["ReadonlyRootfs"] and host["CapDrop"] == ["ALL"]
                and not host.get("CapAdd") and host["RestartPolicy"]["Name"] == "unless-stopped"
                and any(opt in ("no-new-privileges", "no-new-privileges:true", "no-new-privileges=true")
                        for opt in (host.get("SecurityOpt") or []))
                and (self.role != "node" or host["NetworkMode"] == "host"),
                "容器身份、入口、授权或隔离选项发生变化。")
        if self.compose:
            for key, value in (("project", self.project), ("project.working_dir", str(self.folder)),
                               ("project.config_files", ",".join(map(str,self.compose_args[1::2]))), ("service", self.role), ("oneoff", "False")):
                require(labels.get("com.docker.compose." + key) == value, f"Compose 标签不符 {key}")
        if self.role == "node":
            flags = [v for v in config.get("Env", []) if v.startswith("HOPAXIS_") and v != "HOPAXIS_DATA=/data"]
            require(sorted(flags) == sorted(self.bbr_env), "容器 BBR 授权与安装记录不符。")
        if self.role == "controller" or not self.compose:
            require(labels.get("io.hopaxis.install") == self.marker, "容器归属标记不符。")
        expected = {dest: ("volume", name, True) for dest, name in self.volumes.items()}
        expected.update({dest: ("bind", src, False) for dest, src in self.binds.items()})
        if self.update_root:
            expected["/run/hopaxis-update"] = ("bind", str(self.update_root / "mailbox"), True)
        actual = {m["Destination"]: (m["Type"], m.get("Name") if m["Type"] == "volume" else m["Source"], m["RW"])
                  for m in data["Mounts"]}
        require(len(data["Mounts"]) == len(expected) and actual == expected, "实际挂载、读写模式或绑定路径不符。")
        if stopped:
            require(state in ("created", "exited"), "请先停止目标容器。")
        return cid, state, volumes

    def remove_empty_network(self):
        # Do not use compose down or prune. A new installation of this project
        # must not inherit an old project network.
        if self.role != "controller":
            return
        name = self.project + "_default"
        network = self.docker("network", "ls", "--no-trunc", "--quiet", "--filter", "name=^" + name + "$")
        if not network:
            return
        require(re.fullmatch(HEX, network), "同名网络不唯一。")
        data = self.inspect("network", network)
        labels = data.get("Labels") or {}
        require(data["Name"] == name and data["Id"] == network and data["Driver"] == "bridge"
                and not data.get("Containers") and labels.get("com.docker.compose.project") == self.project
                and labels.get("com.docker.compose.network") == "default", "项目网络仍在使用或归属不符，保留数据。")
        self.docker("network", "rm", network)

    def recreate(self, announce=True):
        if self.compose:
            self.docker("compose", "--project-directory", self.folder, "-p", self.project, *self.compose_args,
                        "create", "--pull", "never", "--no-build", "--no-recreate", self.role)
        else:
            args = ["container", "create", "--pull", "never", "--name", self.project, "--restart", "unless-stopped",
                    "--network", "host", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
                    "--mount", "type=volume,dst=/data,src=" + self.volumes["/data"]]
            for dst, src in self.binds.items():
                args += ["--mount", f"type=bind,src={src},dst={dst},readonly"]
            for setting in self.bbr_env:
                args.extend(["--env", setting])
            self.docker(*args, "--label", "io.hopaxis.install=" + self.marker, self.image, *self.cmd)
        cid, _, _ = self.check(new=True)
        if self.role == "node":
            write(JOURNAL / "cid", cid)
        self.removed.unlink()
        if announce:
            print("原镜像、容器和数据挂载已重建并核对。请显式启动，再检查 HTTPS 或节点心跳。")

    def bbr_service(self, operation):
        if self.role != "node" or not self.bbr_env:
            return
        script, binding = LIB / "setup-bbr.sh", CONFIG / "bbr-docker.env"
        if not exists(binding) and not exists(script):
            return  # No helper on unsupported init systems, or already removed.
        managed(script)
        managed(binding)
        req = read(self.journal).splitlines()
        config = read(binding).splitlines()
        require("HOPAXIS_NODE_ID=" + req[4] in config and "HOPAXIS_FINGERPRINT=" + req[6].lower() in config,
                "BBR 宿主机绑定已改变，请先人工核对。")
        run("sh", str(script), operation)

    def operate(self, action, panel=False):
        # The dedicated panel command confirms one plan, including any stop,
        # and re-reads the installation binding before making a change.
        require(not panel or self.role == "controller", "一键维护只支持面板。")
        stopped = not panel and action not in ("identify", "resume-updates")
        plan = self.check(stopped=stopped)
        cid, state, volumes = plan
        if panel:
            require(state in ("running", "exited", "created", "removed"), "容器状态正在变化，请稍后再试。")
            print("面板", self.version, "宿主更新服务" if self.update_root else "独立容器", flush=True)
        if action == "resume-updates":
            require(self.update_root and cid and state == "running","请先核对受管节点容器。")
            self.updater("start")
            return
        if action == "identify":
            require(cid, "容器已卸载。")
            print(cid)
            return
        print("目标", self.project, self.role, self.folder, cid, state)
        print("已核对实际挂载", *self.volumes.values(), *self.binds.values())
        print("建议先停写并验证备份可恢复。保留镜像、共享工具和外部主库。", flush=True)
        if action == "status":
            return
        if panel and state == "running":
            print("确认后将停止此面板，已接入的节点继续独立运行。", flush=True)
        secret = None
        if action == "purge":
            if self.role == "controller" and self.update_root:
                print("同时移除本项目的更新服务和版本记录，保留共享程序和自定义更新源。", flush=True)
            print("永久删除上述专属卷、面板空项目网络及以下安装文件", *self.files, sep="\n", flush=True)
            confirm("DELETE " + self.project + " " + " ".join(self.volumes.values()) + " BACKUP-VERIFIED")
        elif action == "passwd":
            require(self.role == "controller" and cid, "仅支持已停机的控制器。")
            print("更新管理员密码，保留两步验证和恢复码。", flush=True)
            confirm("passwd " + self.project)
            secret = password()
        else:
            require(cid or action == "reinstall", "已保留数据卸载。")
            print("保留所有配置和数据卷，移除服务容器。" if action == "uninstall" else
                  "使用已核验的原有本地镜像和数据卷重建服务。", flush=True)
            confirm(action + " " + self.project + " " + self.role)
        other = DockerInstall(self.role, self.folder, self.project, self.env["HOME"])
        require(self.__dict__ == other.__dict__ and other.check(stopped=stopped) == plan, "安装绑定或目标已变更。")
        if action == "passwd":
            self.docker("run", "--rm", "-i", "--pull", "never", "--network", "none", "--read-only",
                        "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--mount",
                        "type=volume,dst=/data,src=" + self.volumes["/data"], self.image, "passwd", "--data",
                        "/data", input=secret)
            print("密码已更新，初始密码文件不再有效。")
            return
        if action == "reinstall":
            require(self.inspect("image", self.tag if self.compose else self.image)["Id"] == self.image,
                    "已安装的镜像身份不符，拒绝重建。")
            if self.compose:
                self.docker("compose", "--project-directory", self.folder, "-p", self.project, *self.compose_args,
                            "config", "--quiet")
        if action in ("uninstall","purge","reinstall"):
            self.updater("pause")
        if panel:
            # An update can finish between the review and the systemd stop.
            if self.update_root:
                paused = DockerInstall(self.role, self.folder, self.project, self.env["HOME"])
                require(self.__dict__ == paused.__dict__, "停更期间版本或部署已变动，请复核。")
            if cid and state == "running":
                require(self.check(stopped=False) == plan, "待停止的容器或挂载已变更。")
                self.docker("container", "stop", "--time", "35", cid)
                plan = self.check()
                require((plan[0], plan[2]) == (cid, volumes), "停机期间容器或卷已变更。")
        if action in ("uninstall", "purge"):
            self.bbr_service("remove" if action == "purge" else "pause")
        if cid:
            require(self.check() == plan, "停止状态或绑定已改变。")
            self.docker("container", "rm", cid)
            write(self.removed, self.marker)
        require(self.check() == ("", "removed", volumes), "容器移除后卷绑定发生变化。")
        if action == "reinstall":
            self.recreate(announce=not panel)
            self.bbr_service("resume")
            if panel:
                replacement, _, attached = self.check()
                require(replacement and attached == volumes, "新容器挂载的卷已变更。")
                self.docker("container", "start", replacement)
                require(self.check(stopped=False) == (replacement, "running", volumes), "重建后容器未启动。")
                self.updater("start")
                print("已使用原版本和原数据启动，请检查面板 HTTPS 与更新中心。")
            else:
                self.updater("enable")
        elif action == "purge":
            self.updater("remove")
            self.remove_empty_network()
            for name, stamp in zip(self.volumes.values(), volumes):
                require(self.volume(name, "") == stamp, "卷身份已更换。")
                self.docker("volume", "rm", name)
            for path in set(self.files + [self.removed]):
                path.unlink()
            for path in ([self.folder] if self.role == "controller" else [self.secrets, JOURNAL]):
                if not list(path.iterdir()):
                    path.rmdir()
            print("面板专属卷和安装文件已删除。共享镜像、外部数据库和节点均保留。" if self.role == "controller"
                  else "数据卷及安装文件已删除。Node 身份还需在控制器撤销。")
        else:
            print("已保留配置和卷卸载，使用 reinstall 重建。")


DOCKER_SOCKET = Path("/var/run/docker.sock")
UPDATE_DIR = Path("/var/lib/hopaxis-updates")


def cleanup_shared():
    """Remove only individually recorded shared assets after all roles have gone."""
    safe_dir(CONFIG, True)
    paths = [PROGRAM, PROGRAM.with_name("hopaxis-manage")]
    paths += [LIB / "runtime" / name for name in ("ha-musl", "ha-nginx", "ha-forwardxwg", "libcrypto.so.3",
        "libpcre2-8.so.0", "libssl.so.3", "libz.so.1", "NOTICE-runtime", "runtime.sha256")]
    paths += [LIB / name for name in ("realm", "gost", "LICENSE.realm", "LICENSE.gost", "fxp",
                                       "forwardxwg", "hopaxis-forwardxwg-linux.tar.gz",
                                       "hopaxis-manage-linux.py", "join-node.sh", "install.sh", "install-panel-docker.sh")]

    def plan():
        for role in ("node", "controller"):
            name = "hopaxis-" + role
            for path in (SYSTEM / (name + ".service"), SYSTEM / (name + ".service.d"), INIT / name,
                         STATE / role, PRIVATE / role, CONFIG / (role + ".env"), JOURNAL,
                         CONFIG / "compose-node", UPDATE_DIR):
                require(not exists(path), f"还有角色、数据或更新记录，请先核对 {path}")
        if exists(DOCKER_SOCKET):
            with tempfile.TemporaryDirectory(prefix="hopaxis-cli-", dir="/tmp") as tmp:
                env = dict(ENV, HOME=tmp, DOCKER_CONFIG=tmp, DOCKER_HOST="unix:///var/run/docker.sock")
                volumes = run("docker", "volume", "ls", "--quiet", "--filter", "label=io.hopaxis.install", env=env)
                require(not volumes, "仍有安装器管理的数据卷，请先核实。")
        for proc in PROC.glob("[0-9]*/exe"):
            try:
                if proc.resolve(strict=True) in paths:
                    raise SystemExit("仍有程序或驱动正在运行。")
            except FileNotFoundError:
                continue
        items = []
        for path in paths:
            record = CONFIG / (".installed-" + path.name)
            if exists(record):
                managed(path)
                items.append((path, record, read(record)))
        require(items, "无可删除的受管程序。")
        return items

    items = plan()
    print("请先验证备份并确认无其他使用者。将删除以下共享程序及其校验记录，保留系统包、账号和未登记文件。", flush=True)
    for path, record, _ in items:
        print(path, record, flush=True)
    confirm("DELETE hopaxis shared-programs BACKUP-VERIFIED")
    require(plan() == items, "待删除文件已改变。")
    for path, record, _ in items:
        path.unlink()
        record.unlink()
    for folder in (LIB, CONFIG):
        if folder.is_dir() and not folder.is_symlink() and not list(folder.iterdir()):
            folder.rmdir()
    print("已移除登记的共享程序。")


def main(args):
    os.umask(0o077)
    require(os.geteuid() == 0 and sys.platform == "linux", "需要 Linux root 权限。")
    if args == ["cleanup"]:
        with lock(RUN / "hopaxis-join.lock"):
            cleanup_shared()
        return
    # The installer also saves this verified tool next to its own journal.
    if len(args) == 1 and args[0] in ("uninstall", "reinstall", "purge", "status"):
        args = ["panel", "controller", args[0], str(Path(__file__).resolve().parent), "hopaxis-panel"]
    task, role, action, *params = args
    require(role in ("controller", "node"), "无效角色。")
    if task == "render":
        print(render(role, action))
    elif task == "prepare":
        prepare(role, action)
    elif task == "init":
        safe_dir(CONFIG, True)
        with lock(RUN / ("hopaxis-" + role + ".lock")):
            init_service(role, action)
    elif task == "native" and action in ("uninstall", "purge", "passwd"):
        safe_dir(CONFIG, True)
        with lock(RUN / "hopaxis-join.lock"), lock(RUN / ("hopaxis-" + role + ".lock")):
            native(role, action)
    elif task in ("docker", "panel") and action in ("status", "uninstall", "purge", "reinstall", "passwd", "identify", "resume-updates"):
        folder, project = params
        if task == "panel":
            require(role == "controller" and action in ("status", "uninstall", "purge", "reinstall"), "无效面板操作。")
            if action != "status" and not sys.stdin.isatty():
                require(sys.stderr.isatty(), "请在交互式 SSH 终端操作。")
                sys.stdin = open("/dev/tty", encoding="utf-8")
        base = Path(folder)
        safe_dir(base, True)
        with lock(RUN / "hopaxis-join.lock"), tempfile.TemporaryDirectory(prefix="hopaxis-cli-", dir="/tmp") as tmp:
            fd = os.open(base, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
            try:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
                DockerInstall(role, base, project, tmp).operate(action, panel=task == "panel")
            finally:
                os.close(fd)
    else:
        raise SystemExit("无效的本机管理操作。")


if __name__ == "__main__":
    try:
        main(sys.argv[1:])
    except (OSError, ValueError, KeyError, IndexError, TypeError, EOFError, subprocess.SubprocessError):
        raise SystemExit("本机维护失败，检查安装记录、权限、服务状态和锁。") from None
