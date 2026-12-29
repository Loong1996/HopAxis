#!/bin/sh
# Manage one existing HopAxis role on this host. Never source project files.
set -eu
PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin
export PATH
unset CDPATH DOCKER_CONTEXT DOCKER_HOST DOCKER_CONFIG DOCKER_TLS_VERIFY DOCKER_TLS \
    DBUS_SYSTEM_BUS_ADDRESS SYSTEMD_BUS_ADDRESS SYSTEMD_HOST SYSTEMD_MACHINE
export LC_ALL=C

fail() { printf '%s\n' "$*" >&2; exit 1; }
usage() {
    printf '%s\n' \
        '用法  hopaxis-manage.sh [--compose 目录 --project 项目名] controller|node [操作]' \
        '查看  status（默认）、logs [行数 1–200]、version' \
        '维护  start、stop、restart，必须在交互终端确认具体服务。' \
        '默认使用本机 systemd。Compose 模式只管理本机现有容器。'
}

directory=
project=
case ${1:-} in
    ''|-h|--help) usage; exit 0 ;;
    --compose)
        [ "$#" -ge 5 ] && [ "$3" = --project ] && [ -n "$2" ] || fail '请同时指定 Compose 目录和项目名。'
        project=$4
        case $project in ''|[-_]*|*[!a-z0-9_-]*) fail 'Compose 项目名无效。' ;; esac
        case $2 in -*) fail '请提供明确的 Compose 目录路径。' ;; esac
        # Keep a trailing newline in a directory name until it can be rejected.
        directory=$(cd -P "$2" 2>/dev/null && printf '%s.' "$PWD") || fail '无法打开 Compose 目录。'
        directory=${directory%.}
        case $directory in *[[:cntrl:]]*) fail '路径包含控制字符。' ;; esac
        shift 4 ;;
esac
role=${1:-}
case $role in controller|node) ;; *) usage >&2; exit 2 ;; esac
action=${2:-status}
case $action in
    logs)
        [ "$#" -le 3 ] || fail '请只提供一个行数。'
        lines=${3:-30}
        case $lines in [1-9]|[1-9][0-9]|1[0-9][0-9]|200) ;; *) fail '行数须为 1 到 200。' ;; esac ;;
    status|version|start|stop|restart) [ "$#" -le 2 ] || fail '多余的参数。' ;;
    *) usage >&2; exit 2 ;;
esac

unit=hopaxis-$role.service
system_unit() { systemctl --system --no-pager --no-ask-password "$@" "$unit" 2>/dev/null; }
local_docker() { docker --host unix:///var/run/docker.sock "$@"; }
inspect_field() { local_docker container inspect --format "$1" "$id" 2>/dev/null; }
resolve() {
    if [ -z "$directory" ]; then
        [ "$(system_unit show --property=LoadState --value)" = loaded ] || fail '单元未加载，请确认已安装且有访问权限。'
        state=$(system_unit show --property=ActiveState --value) || fail '无法读取服务状态。'
        target=$unit
    else
        # Direct Docker queries avoid parsing untrusted Compose files, using
        # remote contexts, resolving dependencies or creating any resources.
        id=$(local_docker container ls --all --quiet --no-trunc \
            --filter "label=com.docker.compose.project=$project" \
            --filter "label=com.docker.compose.project.working_dir=$directory" \
            --filter "label=com.docker.compose.service=$role" \
            --filter 'label=com.docker.compose.oneoff=False' 2>/dev/null) || fail '无法连接本机 Docker。'
        case $id in ''|*[!0-9a-f]*) fail '未找到唯一的现有服务容器，请核对目录、项目名和角色。' ;; esac
        [ "${#id}" -eq 64 ] || fail '容器 ID 不完整。'
        [ "$(inspect_field '{{index .Config.Entrypoint 0}}')" = /usr/local/bin/hopaxis ] &&
            [ "$(inspect_field '{{index .Config.Cmd 0}}')" = "$role" ] || fail '容器入口与 HopAxis 服务角色不符。'
        state=$(inspect_field '{{.State.Status}}') || fail '无法读取容器状态。'
        target=$project/$role
    fi
    case $state in
        active|inactive|activating|deactivating|failed|reloading|maintenance|refreshing|running|exited|created|paused|restarting|removing|dead) ;;
        *) fail '无法识别服务状态。' ;;
    esac
}

show_status() {
    if [ -n "$directory" ]; then
        printf 'Compose 目录 %s\n容器 %s\n' "$directory" "$id"
    fi
    printf '服务 %s  状态 %s\n' "$target" "$state"
}

# Output only fixed event descriptions and an ISO timestamp. Free-form error
# strings, command lines, URLs, connection details and credentials stay local.
recent_logs() {
    if [ -n "$directory" ]; then
        records=$(local_docker container logs --timestamps --tail "$lines" "$id" 2>&1) || fail '无法读取容器日志。'
    else
        records=$(journalctl --system --no-pager --output=short-iso -u "$unit" -n "$lines" 2>/dev/null) || fail '无法读取系统日志。'
    fi
    printf '%s\n' "$records" | awk '
    NF {
        event=""
        if (/HopAxis .* Controller https:/) event="控制器开始监听"
        else if (/已启动，可用驱动/) event="Node 已启动"
        else if (/应用版本 [0-9]+ 失败/) event="应用配置失败"
        else if (/版本 [0-9]+ 已生效/) event="配置已生效"
        else if (/管理连接异常/) event="管理连接异常，保留已确认版本"
        else if (/证书续期失败/) event="证书续期失败"
        else if (/采样失败/) event="采样失败"
        else if (/插件任务处理失败/) event="插件任务处理失败"
        else if (/通知状态检查失败/) event="通知检查失败"
        else if (/TLS handshake error/) event="TLS 握手失败"
        else if (/address already in use/) event="地址或端口已占用"
        else if (/permission denied/) event="权限不足"
        else if (/Started HopAxis/) event="服务已启动"
        else if (/Stopped HopAxis/) event="服务已停止"
        else if (/Failed to start|Failed with result|Main process exited/) event="服务异常退出或启动失败"
        if (event=="") { hidden++; next }
        stamp=substr($1,1,19)
        if (stamp !~ /^[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]$/) stamp="--"
        print stamp, event
        shown++
    }
    END {
        if (!shown) print "暂无可显示的标准事件。"
        if (hidden) print "已隐藏其他日志行数", hidden
    }'
}

id=
resolve
show_status
case $action in
    status) exit 0 ;;
    logs) recent_logs; exit 0 ;;
    version)
        if [ -n "$directory" ]; then
            version=$(inspect_field '{{index .Config.Labels "org.opencontainers.image.version"}}') || fail '无法获取镜像版本。'
        else
            version=$(hopaxis version 2>/dev/null) || fail '无法获取已安装程序版本。'
        fi
        case $version in
            dev) ;;
            ''|*[!0-9v.]*) fail '缺少可识别的版本。' ;;
            *) printf '%s\n' "$version" | grep -Eq '^v?[0-9]+\.[0-9]+\.[0-9]+$' || fail '无法识别版本格式。' ;;
        esac
        printf '部署版本 %s\n' "$version"
        exit 0 ;;
esac

case $action/$state in
    start/inactive|start/failed|start/exited|start/created|stop/active|stop/running|restart/active|restart/running) ;;
    *) fail '当前状态不适合执行此操作。' ;;
esac
[ -t 0 ] && [ -t 2 ] || fail '请从交互终端运行维护命令。'
printf '即将执行 %s %s。可能中断管理连接或转发业务。\n请输入「%s %s」确认，其他输入取消\n' \
    "$action" "$target" "$action" "$target" >&2
IFS= read -r answer && [ "$answer" = "$action $target" ] || fail '操作已取消。'
original=$id:$state
resolve
[ "$id:$state" = "$original" ] || fail '服务或状态已变更，请重新核对。'
if [ -n "$directory" ]; then
    local_docker container "$action" "$id" >/dev/null 2>&1 || fail '容器操作失败，请查看本机日志。'
else
    system_unit "$action" >/dev/null || fail '服务操作失败，请检查权限和本机日志。'
fi
original=$id
resolve
[ "$id" = "$original" ] || fail '操作后目标已更换，请重新核对。'
show_status
case $action/$state in
    stop/inactive|stop/exited|start/active|start/running|restart/active|restart/running) printf '%s\n' '已确认目标状态。' ;;
    *) fail '尚未达到预期状态，请查看最近日志。' ;;
esac
