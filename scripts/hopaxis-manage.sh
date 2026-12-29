#!/bin/sh
# Manage one HopAxis role on this host. Never source project files.
set +x +v +a
set -eu
umask 077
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
        'Node 向导  node menu，可选 install、retry、repair、upgrade、uninstall（保留配置与数据）。' \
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
    menu|install|retry|repair|upgrade|uninstall)
        [ "$role" = node ] && [ -z "$directory" ] && [ "$#" -eq 2 ] ||
            fail '本机向导仅适用于 node，不能操作 Compose 项目。'
        [ -t 0 ] && [ -t 2 ] || fail '请从交互式 SSH 终端运行向导。'
        if [ "$action" = menu ]; then
            printf '%s\n' 'HopAxis Node · 本机维护' \
                '1  安装并登记新机      2  原机重试登记' \
                '3  修复并启动          4  从发布包升级' \
                '5  卸载服务并保留数据  6  查看状态' \
                '7  日志摘要            8  停止' \
                '9  启动                0  退出' >&2
            IFS= read -r choice || exit 1
            case "$choice" in
                1) action=install ;; 2) action=retry ;; 3) action=repair ;;
                4) action=upgrade ;; 5) action=uninstall ;; 6) action=status ;;
                7) action=logs ;; 8) action=stop ;; 9) action=start ;;
                0|'') exit 0 ;; *) fail '无效选项。' ;;
            esac
        fi ;;
esac
case $action in
    logs)
        [ "$#" -le 3 ] || fail '请只提供一个行数。'
        lines=${3:-30}
        case $lines in [1-9]|[1-9][0-9]|1[0-9][0-9]|200) ;; *) fail '行数须为 1 到 200。' ;; esac ;;
    status|version|start|stop|restart|install|retry|repair|upgrade|uninstall) [ "$#" -le 2 ] || fail '多余的参数。' ;;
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

sha() { result=$(sha256sum <"$1") || exit 1; printf '%s\n' "${result%% *}"; }
prompt() { printf '%s\n' "$1" >&2; IFS= read -r answer || fail '已取消。'; }

# Execute only a verified companion, never a script discovered via PATH.
node_wizard() {
    [ "$(id -u)" = 0 ] && [ "$(uname -s)" = Linux ] || fail '请在 Linux 上以 root 运行。'
    here=$(cd -P -- "$(dirname -- "$0")" && pwd -P)
    helper=$here/join-node.sh
    [ -f "$helper" ] && [ ! -L "$helper" ] || fail '请在同一目录准备经核验的 join-node.sh。'
    work=$(mktemp -d /tmp/hopaxis-manage.XXXXXXXX)
    trap 'rm -rf "$work"' EXIT
    trap 'exit 1' INT TERM HUP
    cp "$helper" "$work/join-node.sh"
    helper=$work/join-node.sh
    if [ -f "$here/SHA256SUMS" ] && [ ! -L "$here/SHA256SUMS" ]; then
        expected=$(awk '
            {sub(/^\*/, "", $2); sub(/^\.\//,"",$2)}
            $2=="join-node.sh" {if(++n>1 || NF!=2)exit 1;print tolower($1)}
            END{if(n!=1)exit 1}' "$here/SHA256SUMS") || fail '请核对发布包清单。'
    else
        prompt '请输入从可信渠道取得的 join-node.sh SHA-256 摘要'
        expected=$answer
    fi
    [ "${#expected}" -eq 64 ] && [ "$(sha "$helper")" = "$expected" ] || fail '接入脚本校验失败。'
    set -- "$action"
    if [ "$action" = install ]; then
        prompt '部署方式（回车为 native，或输入 docker）'
        deployment=${answer:-native}
        case "$deployment" in native|docker) ;; *) fail '部署方式无效。' ;; esac
        prompt '节点 ID'
        node_id=$answer
        prompt '管理地址（https://主机:端口）'
        address=$answer
        case "$address" in *[[:space:][:cntrl:]]*) fail '管理地址包含空白或控制字符。' ;; esac
        printf '%s\n' "$address" | grep -Eq '^https://([a-zA-Z0-9_.-]+|\[[a-fA-F0-9:]+\])(:[0-9]+)?$' ||
            fail '管理地址仅允许 HTTPS 主机和端口，不得包含凭据。'
        prompt '控制器公钥指纹（64 位十六进制）'
        set -- "$deployment" --id "$node_id" --controller "$address" --fingerprint "$answer"
    fi
    if [ "$action" != retry ]; then
        if [ -z "${HOPAXIS_VERSION:-}" ]; then
            prompt '发布版本（v2.x.y，开发包输入 dev）'
            HOPAXIS_VERSION=$answer
            export HOPAXIS_VERSION
        fi
        if [ -z "${HOPAXIS_SUMS_SHA256:-}" ]; then
            prompt '已核验的离线发布目录（回车为脚本所在目录）'
            set -- "$@" --offline "${answer:-$here}"
        fi
        if [ "$1" != docker ]; then
            prompt '同时安装外置 Realm 和 GOST？输入 yes 开启，回车跳过'
            if [ "$answer" = yes ]; then set -- "$@" --drivers; fi
        fi
    fi
    if [ "$action" != upgrade ]; then
        prompt '设置首次接入管理代理？输入 yes 开启，回车跳过'
        if [ "$answer" = yes ]; then set -- "$@" --proxy; fi
    fi
    /bin/sh "$helper" "$@"
    exit 0
}

managed_file() {
    record=/etc/hopaxis/.installed-${1##*/}
    [ -f "$1" ] && [ ! -L "$1" ] && [ ! -L "$record" ] && [ -f "$record" ] &&
        [ "$(sha "$1")" = "$(cat "$record")" ] || fail '缺少校验记录或已被手工修改，拒绝删除。'
}
can_remove_binary() {
    [ "$(systemctl --system show hopaxis-controller.service --property=LoadState --value)" = not-found ] || return 1
    [ ! -e /etc/systemd/system/hopaxis-controller.service ] && [ ! -e /etc/hopaxis/.installed-hopaxis-controller.service ] || return 1
    [ -d /proc/self ] || return 1
    for process in /proc/[0-9]*/exe; do
        if [ "$process" -ef /usr/local/bin/hopaxis ]; then return 1; fi
    done
    return 0
}
uninstall_node() {
    [ "$(id -u)" = 0 ] && [ "$(uname -s)" = Linux ] || fail '请在 Linux 上以 root 运行。'
    file=/etc/systemd/system/$unit
    [ ! -L /etc/hopaxis ] && [ "$(stat -c '%u:%a' /etc/hopaxis)" = 0:700 ] || fail '请核实本机配置目录权限。'
    resolve
    show_status
    case "$state" in inactive|failed) ;; *) fail '请先用 node stop 停止服务。' ;; esac
    managed_file "$file"
    printf '%s\n' '仅卸载 Node 单元。保留私有数据、代理、配置、覆盖项和驱动。请在控制器单独撤销不再使用的身份。' >&2
    prompt "请输入 uninstall $unit 确认"
    [ "$answer" = "uninstall $unit" ] || fail '操作已取消。'
    original=$state
    resolve
    [ "$state" = "$original" ] && [ "$(system_unit show --property=FragmentPath --value)" = "$file" ] ||
        fail '服务目标或状态已变化。'
    managed_file "$file"
    system_unit disable >/dev/null || fail '无法禁用服务。'
    managed_file "$file"
    rm "$file" "$record"
    systemctl --system daemon-reload
    printf '%s\n' '已卸载 Node 服务，保留节点数据。'
    if [ -f /usr/local/bin/hopaxis ] && can_remove_binary; then
        prompt '如确认没有其他使用者，输入 remove hopaxis 删除共享主程序，回车保留'
        if [ "$answer" = 'remove hopaxis' ]; then
            can_remove_binary || fail '主程序仍有其他使用者，已保留。'
            managed_file /usr/local/bin/hopaxis
            rm /usr/local/bin/hopaxis "$record"
            printf '%s\n' '已删除主程序。'
        fi
    fi
}
case "$action" in
    install|retry|repair|upgrade) node_wizard ;;
    uninstall) uninstall_node; exit 0 ;;
esac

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
