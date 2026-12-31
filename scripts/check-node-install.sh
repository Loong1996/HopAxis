#!/bin/sh
# Inspect the standard HopAxis node locations only. Never source configuration,
# execute an installed Node, print arbitrary names or change service state.
set +x +v +a
set -eu
PATH=/usr/sbin:/usr/bin:/sbin:/bin
LC_ALL=C
export PATH LC_ALL
unset ENV BASH_ENV CDPATH DOCKER_HOST DOCKER_CONTEXT DOCKER_CONFIG DOCKER_TLS DOCKER_TLS_VERIFY \
  DOCKER_CERT_PATH DOCKER_API_VERSION DOCKER_AUTH_CONFIG SYSTEMD_HOST SYSTEMD_MACHINE \
  DBUS_SYSTEM_BUS_ADDRESS SYSTEMD_BUS_ADDRESS
if [ "$(uname -s)" != Linux ] || [ "$(id -u)" != 0 ]; then
    echo '请在目标 Linux 节点的 root 终端执行。本检查不会修改文件或启动服务。' >&2
    exit 1
fi

base=/etc/hopaxis
journal=$base/.node-install
unit=hopaxis-node.service
data=/var/lib/hopaxis/node
exists() { [ -e "$1" ] || [ -L "$1" ]; }
hit=0
show() {
    if exists "$1"; then
        hit=1
        if [ -L "$1" ]; then printf '链接 %s\n' "$1"
        elif [ -d "$1" ]; then printf '目录 %s\n' "$1"
        else printf '文件 %s\n' "$1"; fi
    fi
}
echo 'HopAxis Node · 只读检查'
for p in "$journal" "$journal/request" "$journal/ready" "$journal/online" \
    "$base/node.env" "$base/node-proxy" "$base/enrollment-token" "$base/node.token" \
    "$data" /var/lib/private/hopaxis/node "$data/node.db" "$data/update.json" \
    "$base/compose-node" /var/lib/hopaxis-updates/hopaxis-node /etc/init.d/hopaxis-node \
    /etc/systemd/system/hopaxis-update-hopaxis-node-node.service /etc/systemd/system/hopaxis-update-hopaxis-node-node.service.d \
    /etc/systemd/system/hopaxis-node.service.d /etc/systemd/system/hopaxis-node.service.d/30-onboarding.conf \
    "/etc/systemd/system/$unit" "/run/systemd/system/$unit" "/lib/systemd/system/$unit" \
    "/usr/lib/systemd/system/$unit" "/usr/local/lib/systemd/system/$unit"; do
    show "$p"
done
for p in "$base"/docker-node.*; do
    if exists "$p"; then hit=1; echo '存在 /etc/hopaxis/docker-node.*'; break; fi
done
shared=0
if exists "$base/controller.env" || exists /etc/systemd/system/hopaxis-controller.service; then
    echo '还发现原生控制器配置或服务。请保留共享文件。'
    shared=1
fi
native=unknown
if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
    native=$(systemctl --system show "$unit" -p ActiveState --value 2>/dev/null || :)
    case "$native" in active|inactive|failed|activating|deactivating|reloading) ;; *) native=unknown ;; esac
fi
printf 'systemd Node = %s\n' "$native"
dock=unavailable
if [ -S /var/run/docker.sock ] && command -v docker >/dev/null 2>&1; then
    engine() { docker --host unix:///var/run/docker.sock "$@"; }
    if members=$(engine ps -aq --filter label=com.docker.compose.project=hopaxis-node 2>/dev/null) &&
       single=$(engine ps -aq --filter 'name=^/hopaxis-node$' 2>/dev/null) &&
       vol=$(engine volume ls -q --filter 'name=^hopaxis-node-data$' 2>/dev/null) &&
       net=$(engine network ls -q --filter label=com.docker.compose.project=hopaxis-node 2>/dev/null); then
        dock=none
        if [ -n "$members$single$vol$net" ]; then dock=present; hit=1; fi
        if [ -n "$members" ]; then echo '发现 Compose 项目 hopaxis-node 的容器'; fi
        if [ -n "$single" ]; then echo '发现独立容器 hopaxis-node'; fi
        if [ -n "$vol" ]; then echo '发现数据卷 hopaxis-node-data'; fi
        if [ -n "$net" ]; then echo '发现 hopaxis-node 项目网络'; fi
    fi
fi
printf 'Docker Node = %s\n' "$dock"
if [ -x /usr/local/bin/hopaxis-manage ]; then echo '全局维护入口 = hopaxis-manage menu'; fi

# Only the deployment type, Compose flag and version are public fields.
# The controller URL, node ID and public key digest are deliberately omitted.
kind=unknown
ver=unknown
if [ ! -L "$base" ] && [ ! -L "$journal" ] && [ -d "$journal" ] &&
   [ "$(stat -c '%u:%a' "$journal" 2>/dev/null || :)" = 0:700 ] &&
   [ ! -L "$journal/request" ] && [ -f "$journal/request" ] &&
   [ "$(stat -c '%u' "$journal/request" 2>/dev/null || :)" = 0 ]; then
    meta=$(head -c 256 "$journal/request" | awk '
        NR==1 {mode=$0}
        NR==2 {if (mode=="native" && $0=="0") kind="native"
                if (mode=="docker" && $0=="1") kind="compose"
                if (mode=="docker" && $0=="0") kind="docker"}
        NR==3 && kind!="" && length($0)<=12 && ($0=="dev" || $0~/^v2[.][0-9]+[.][0-9]+$/) {print kind ":" $0}')
    if [ -n "$meta" ]; then kind=${meta%:*}; ver=${meta#*:}; fi
fi
printf '接入记录 = %s %s\n' "$kind" "$ver"

if exists "$journal/online"; then
    echo '本机有过认证上线记录。请核对原节点状态，使用节点维护，不能按新机覆盖。'
elif [ "$kind" = native ] && [ "$ver" = v2.6.3 ]; then
    if [ "$shared" = 1 ] || exists "$data/update.json" || [ "$dock" = present ]; then
        echo '发现共享控制器、更新记录或容器冲突。请保留记录并先核实用途。'
    elif [ "$native" = active ]; then
        echo '若原机从未上线且卡在公钥校验，请在同一节点的「安装与接入」复制一次粘贴恢复命令，在原机执行。'
    else
        echo '待登记原机服务未运行。请先确认服务和数据目录确属该节点，再检查原服务，不能直接新装。'
    fi
elif [ "$kind" != unknown ]; then
    echo '已有安装记录。保留身份，使用相同部署方式、版本和原节点的命令重试，或在维护入口检查。'
elif [ "$hit" = 1 ] || [ "$native" = active ]; then
    echo '已有文件、数据或服务，但未识别到完整向导记录。不要覆盖。请提供以上路径和状态以区分旧安装与残留。'
else
    echo '未发现标准路径占用。请核对运行命令的机器、部署方式和发生错误的步骤。'
fi
