#!/usr/bin/env python3
"""Test the SSH helper with an isolated executable path and a fake terminal."""
from pathlib import Path
import os
import pty
import subprocess
import tempfile

MOCK = r"""#!/bin/sh
set -eu
[ -z "${DOCKER_HOST:-}${DOCKER_CONTEXT:-}${DBUS_SYSTEM_BUS_ADDRESS:-}" ] || exit 5
name=${0##*/}
printf '%s %s\n' "$name" "$*" >> "$CALLS"
read -r state < "$STATE"
emit_log() {
    printf '%s\n' '2026-01-01T12:34:56Z 管理连接异常 secret-test-password' \
                  '2026-01-01T13:45:56+08:00 Node a 已启动，可用驱动 native' \
                  'unknown-header HOPAXIS_ADMIN_PASSWORD=secret-test-password'
}
operate() {
    case "$1" in
        start|restart) echo "$LIVE" > "$STATE" ;;
        stop) echo "$IDLE" > "$STATE" ;;
        *) exit 37 ;;
    esac
    printf 'write %s %s\n' "$1" "$2" >> "$CALLS"
    echo secret-test-password >&2
}
case "$name" in
    hopaxis) [ "$*" = version ]; echo v2.2.0 ;;
    journalctl) emit_log ;;
    systemctl)
        [ "$1 $2 $3" = '--system --no-pager --no-ask-password' ]
        shift 3
        case "$*" in
            'show --property=LoadState --value '*) echo "${LOAD:-loaded}" ;;
            'show --property=ActiveState --value '*) echo "$state" ;;
            *) operate "$@" ;;
        esac ;;
    docker)
        [ "$1 $2 $3" = '--host unix:///var/run/docker.sock container' ]
        shift 3
        case "$1" in
            ls)
                [ "$#" -eq 12 ]
                [ "$5" = '--filter' ]
                [ "$6" = 'label=com.docker.compose.project=hopaxis' ]
                [ "$8" = "label=com.docker.compose.project.working_dir=$FOLDER" ]
                [ "${10}" = 'label=com.docker.compose.service=controller' ]
                [ "${12}" = 'label=com.docker.compose.oneoff=False' ]
                case ${MODE:-} in
                    absent) exit 0 ;;
                    many) echo "$CID" ;;
                    switched)
                        if [ -f "$SWITCH" ]; then echo "$SECOND"; exit 0; fi
                        : > "$SWITCH" ;;
                esac
                echo "$CID" ;;
            inspect)
                case $3 in
                    *Entrypoint*) echo /usr/local/bin/hopaxis ;;
                    *Cmd*) echo "${ROLE:-controller}" ;;
                    *State.Status*) echo "$state" ;;
                    *image.version*) echo v2.1.1 ;;
                    *) exit 9 ;;
                esac ;;
            logs) emit_log >&2 ;;
            *) [ "$2" = "$CID" ]; operate "$@" ;;
        esac ;;
    *) exit 2 ;;
esac
"""


def exercise(root):
    tools = root / "mocks"
    tools.mkdir()
    for name in ("systemctl", "journalctl", "docker", "hopaxis"):
        cmd = tools / name
        cmd.write_text(MOCK)
        cmd.chmod(0o700)
    for name in ("awk", "grep"):
        (tools / name).symlink_to(Path("/usr/bin") / name)
    # Only the temporary copy sees mocks. The shipped script never trusts
    # an inherited PATH, even when the user is root.
    source = Path(__file__).with_name("hopaxis-manage.sh").read_text()
    line = "PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
    assert source.count(line) == 1
    script = root / "manage"
    script.write_text(source.replace(line, 'PATH="$TOOLS"'))
    folder = root / "site with spaces"
    folder.mkdir()
    (folder / ".env").write_text("exit 38\n")
    calls, state = root / "calls", root / "state"
    cid = "a" * 64
    compose = ["--compose", str(folder), "--project", "hopaxis", "controller"]

    def run(*args, initial=None, answer=None, ok=True, changed="", **extra):
        calls.write_text("")
        docker = "--compose" in args
        live, idle = ("running", "exited") if docker else ("active", "inactive")
        state.write_text((initial or live) + "\n")
        env = dict(TOOLS=str(tools), PATH=str(tools), CALLS=str(calls), STATE=str(state),
                   SWITCH=str(root / "switch"), CID=cid, SECOND="b"*64, FOLDER=str(folder),
                   LIVE=live, IDLE=idle, DOCKER_HOST="sentinel", DOCKER_CONTEXT="sentinel",
                   DBUS_SYSTEM_BUS_ADDRESS="sentinel", **extra)
        master, slave = pty.openpty()
        try:
            tty = answer is not None
            if tty:
                os.write(master, (answer + "\n").encode())
            result = subprocess.run(
                ["/bin/sh", script, *args], env=env, timeout=5,
                stdin=slave if tty else subprocess.DEVNULL, stdout=subprocess.PIPE,
                stderr=slave if tty else subprocess.PIPE,
            )
            output = result.stdout + (os.read(master, 4096) if tty else result.stderr)
        finally:
            os.close(slave)
            os.close(master)
        trace = calls.read_text()
        assert ok == (result.returncode == 0), (args, result.returncode, output.decode(), trace)
        assert b"secret-test-password" not in output
        writes = [row[6:] for row in trace.splitlines() if row.startswith("write ")]
        assert writes == ([changed] if changed else []), writes
        return output.decode(), trace

    assert run()[1] == ""
    assert "hopaxis-controller.service" in run("controller")[0]
    assert "active" in run("node", "status")[0]
    assert "active" in run("menu", answer="1\n1")[0]
    assert "部署版本" in run("controller", "menu", answer="2")[0]
    run("menu", ok=False)
    assert "v2.2.0" in run("node", "version")[0]
    assert "v2.1.1" in run(*compose, "version")[0]
    assert "running" in run(*compose)[0]
    for target in (["node"], compose):
        output, trace = run(*target, "logs", "19")
        assert "管理连接异常" in output and "Node 已启动" in output and "19" in trace
        output, trace = run(*target, "follow", "18")
        assert "管理连接异常" in output and "Node 已启动" in output and " -f" in trace
        run(*target, "follow", "5000", ok=False)
        run(*target, "logs", "201", ok=False)
        run(*target, "stop", ok=False)
        run(*target, "stop", answer="yes", ok=False)
        unit = "hopaxis/node" if target == compose else "hopaxis-controller.service"
        run(*target, "stop", answer=f"stop {unit}", ok=False)
        for action in ("start", "stop", "restart"):
            on_docker = target == compose
            service = "hopaxis/controller" if on_docker else "hopaxis-node.service"
            stopped = "exited" if on_docker else "inactive"
            output, _ = run(*target, action, initial=stopped if action=="start" else None,
                            answer=f"{action} {service}",
                            changed=f"{action} {cid if on_docker else service}")
            assert "已确认目标状态" in output
        run(*target, "restart", initial="inactive", ok=False)
    run("node", "start", initial="inactive", LOAD="not-found", ok=False)
    for mode in ("absent", "many", "switched"):
        run(*compose, "restart", answer="restart hopaxis/controller", MODE=mode, ok=False)
    run(*compose, ROLE="node", ok=False)
    run("--compose", str(folder), "node", ok=False)
    run("--compose", str(folder), "--project", "-p", "controller", ok=False)
    odd_folder = root / "unexpected\n"
    odd_folder.mkdir()
    assert run("--compose", str(odd_folder), "--project", "hopaxis", "controller", ok=False)[1] == ""
    run("both", ok=False)
    run("node", "remove", ok=False)
    run("node", "logs", "0;echo arbitrary", ok=False)
    print("PASS mock systemd and Docker Compose, local targeting, redaction, TTY confirmation, state checks")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="hopaxis-manage-") as temp:
        exercise(Path(temp).resolve())
