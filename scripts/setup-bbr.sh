#!/bin/sh
# Use only the verified host program from the release. This script never
# changes sysctls. Writes require an expiring, signed controller task.
set +x +v +a
set -eu
umask 077
PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin
LC_ALL=C
export PATH LC_ALL
unset CDPATH ENV BASH_ENV DBUS_SYSTEM_BUS_ADDRESS SYSTEMD_BUS_ADDRESS SYSTEMD_HOST SYSTEMD_MACHINE \
    SYSTEMD_OFFLINE SYSTEMD_UNIT_PATH SYSTEMD_PAGER SYSTEMD_EDITOR LD_PRELOAD LD_LIBRARY_PATH

fail() { printf '%s\n' "$*" >&2; exit 1; }
# Shared dependency hints. Standalone scripts cannot source another file.
missing_tool() {
    printf '缺少 %s。请核对系统软件源，在宿主机以 root 执行以下命令后重试。\n' "$1" >&2
    packages='ca-certificates curl coreutils util-linux gawk tar gzip grep sed'
    case "$1" in
        python3|openssl|socat|chrony) packages=$1 ;;
        nginx) packages='nginx nginx-mod-stream' ;;
        docker|compose) packages='docker docker-compose' ;;
    esac
    if command -v apt-get >/dev/null; then
        cmd='apt-get update && apt-get install -y'
        case "$1" in
            docker|compose)
                packages='docker.io docker-compose-v2'
                if command -v apt-cache >/dev/null && apt-cache show docker-compose-plugin >/dev/null 2>&1; then
                    packages='docker-ce docker-ce-cli containerd.io docker-compose-plugin'
                elif command -v apt-cache >/dev/null && apt-cache show docker-compose 2>/dev/null | grep -Eq '^Version: ([0-9]+:)?[2-9]\.'; then
                    packages='docker.io docker-compose'
                fi
                if command -v docker >/dev/null; then packages=${packages##* }; fi ;;
            nginx) packages='nginx libnginx-mod-stream' ;;
        esac
    elif command -v dnf >/dev/null || command -v yum >/dev/null; then
        if command -v dnf >/dev/null; then cmd='dnf install -y'; else cmd='yum install -y'; fi
        case "$1" in docker|compose) packages='docker-ce docker-ce-cli containerd.io docker-compose-plugin';; esac
    elif command -v apk >/dev/null; then
        cmd='apk add'
        case "$1" in docker|compose) packages='docker docker-cli-compose';; esac
    elif command -v pacman >/dev/null; then
        cmd='pacman -S --needed'
        case "$1" in python3) packages=python;; esac
    elif command -v zypper >/dev/null; then cmd='zypper --non-interactive install'
    else printf '请用系统软件源安装 %s\n' "$packages" >&2; exit 1; fi
    printf '%s %s\n' "$cmd" "$packages" >&2
    case "$1" in docker|compose)
        echo '需 Docker Engine 和 Compose v2+。软件源未提供时请先配置 Docker 官方软件源，或改用原生安装。' >&2
        if [ -d /run/systemd/system ]; then echo 'systemctl --system enable --now docker' >&2; fi ;;
    esac
    exit 1
}
# End shared dependency hints.
usage() {
    printf '%s\n' \
        'Linux Docker 宿主机，使用同版已核验的发布包' \
        '  sh setup-bbr.sh install --offline . --id 节点ID --fingerprint 控制器公钥指纹 [--share-socket]' \
        '  sh setup-bbr.sh install --id 节点ID --fingerprint 控制器公钥指纹 --program ./hopaxis-linux-架构 --sha256 程序摘要 [--share-socket]' \
        '  sh setup-bbr.sh pause|resume|remove' \
        '默认使用 host 网络。独立网络容器另加 --share-socket，并只读挂载 /run/hopaxis-bbr。' \
        '原生节点由 install.sh 一并安装。安装辅助服务不会写入内核参数。'
}
render_unit() {
    cat <<EOF
[Unit]
Description=HopAxis BBR host service ($mode)
ConditionPathExists=$binding
After=local-fs.target
EOF
    if [ "$mode" = native ]; then
        printf '%s\n' 'PartOf=hopaxis-node.service' 'Before=hopaxis-node.service' 'StopWhenUnneeded=yes'
    fi
    cat <<EOF

[Service]
Type=exec
ExecStart=$binary bbr-host --mode $mode --from-config --network$socket
ExecStartPost=$binary bbr-host --mode $mode --from-config --network$socket --check
Restart=on-failure
RestartSec=5s
UMask=0077
StateDirectory=hopaxis-bbr
StateDirectoryMode=0700
NoNewPrivileges=yes
CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_RAW
PrivateDevices=yes
PrivateTmp=yes
ProtectSystem=strict
ProtectHome=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_UNIX AF_NETLINK AF_INET AF_INET6
RestrictSUIDSGID=yes
LockPersonality=yes
ReadOnlyPaths=/proc/sys
ReadWritePaths=/var/lib/hopaxis-bbr -/etc/sysctl.d -/run/xtables.lock
ReadWritePaths=-/proc/sys/net/core/default_qdisc -/proc/sys/net/ipv4/tcp_congestion_control
ReadWritePaths=-/proc/sys/net/ipv4/tcp_rmem -/proc/sys/net/ipv4/tcp_wmem -/proc/sys/net/ipv4/tcp_mtu_probing -/proc/sys/net/ipv4/tcp_fastopen
ReadWritePaths=-/proc/sys/net/ipv4/tcp_keepalive_time -/proc/sys/net/ipv4/tcp_keepalive_intvl -/proc/sys/net/ipv4/tcp_keepalive_probes -/proc/sys/net/ipv4/tcp_slow_start_after_idle
EOF
    if [ -n "$socket" ]; then
        printf '%s\n' 'RuntimeDirectory=hopaxis-bbr' 'RuntimeDirectoryMode=0755' 'RuntimeDirectoryPreserve=yes'
    fi
    if [ "$mode" = docker ]; then printf '\n[Install]\nWantedBy=multi-user.target\n'; fi
}
render_init() {
    if [ "$manager" = openrc ]; then
        cat <<EOF
#!/sbin/openrc-run
# HopAxis BBR host
command=$binary
command_args="bbr-host --mode docker --from-config --network$socket"
command_background=yes
pidfile=/run/hopaxis-bbr-docker.pid
depend() { need localmount; }
EOF
    else
        cat <<EOF
#!/bin/sh
### BEGIN INIT INFO
# Provides:          hopaxis-bbr-docker
# Required-Start:    \$local_fs
# Required-Stop:     \$local_fs
# Default-Start:     2 3 4 5
# Default-Stop:      0 1 6
# Short-Description: HopAxis BBR host
### END INIT INFO
set -eu
umask 077
binary=$binary
pid=/run/hopaxis-bbr-docker.pid
case "\$1" in
    start) start-stop-daemon --start --oknodo --background --make-pidfile --pidfile "\$pid" --exec "\$binary" -- bbr-host --mode docker --from-config --network$socket ;;
    stop) start-stop-daemon --stop --oknodo --retry TERM/15 --pidfile "\$pid" --exec "\$binary" --remove-pidfile ;;
    restart) "\$0" stop; "\$0" start ;;
    status) start-stop-daemon --status --pidfile "\$pid" --exec "\$binary" ;;
    *) exit 2 ;;
esac
EOF
    fi
}
op=${1:-}
socket=
case "$op" in
    render-native)
        [ "$#" -eq 1 ] || exit 2
        mode=native binding=/etc/hopaxis/node.env binary=/usr/local/bin/hopaxis
        render_unit
        exit 0 ;;
    install|pause|resume|remove) shift ;;
    --help|-h|'') usage; exit 0 ;;
    *) usage >&2; exit 2 ;;
esac
mode=docker
node= pin= source= expected= seen= offline=
while [ "$#" -gt 0 ]; do
    [ "$op" = install ] || fail '移除服务不接受附加参数。'
    case " $seen " in *" $1 "*) fail '参数重复。' ;; esac
    seen="$seen $1"
    case "$1" in
        --share-socket) socket=' --share-socket' ;;
        --id|--fingerprint|--program|--sha256|--offline)
            [ "$#" -ge 2 ] && [ -n "$2" ] || fail '缺少参数值。'
            case "$1" in
                --id) node=$2 ;;
                --fingerprint) pin=$2 ;;
                --offline) offline=$2 ;;
                --program) source=$2 ;;
                --sha256) expected=$2 ;;
            esac
            shift ;;
        *) usage >&2; exit 2 ;;
    esac
    shift
done
[ "$(uname -s)" = Linux ] && [ "$(id -u)" = 0 ] && [ ! -e /.dockerenv ] && [ ! -e /run/.containerenv ] ||
    fail '请在 Linux 宿主机上以 root 执行。'
config=/etc/hopaxis
binding=$config/bbr-docker.env
lib=/usr/local/lib/hopaxis
binary=$lib/hopaxis-bbr-host
for tool in awk sha256sum od stat install mktemp flock; do command -v "$tool" >/dev/null || missing_tool "$tool"; done
helper=$lib/setup-bbr.sh
name=hopaxis-bbr-docker
ctl() { systemctl --system "$@"; }
digest() { sha256sum <"$1" | awk 'NR==1{print $1}'; }
absent() { [ ! -e "$1" ] && [ ! -L "$1" ]; }
secure() { [ ! -L "$1" ] && [ "$(stat -c '%u' "$1")" = 0 ] && [ $((0$(stat -c '%a' "$1") & 022)) = 0 ]; }
safe_dir() { [ -d "$1" ] && secure "$1" || fail "需要 root 管理的常规目录 $1"; }
hex() { case "$1" in ''|*[!a-f0-9]*) return 1 ;; esac; [ "${#1}" = 64 ]; }
if [ -d /run/systemd/system ]; then
    manager=systemd
    unit=$name.service
    service=/etc/systemd/system/$unit
    absent "$service.d" || fail '请先核对 BBR 服务覆盖目录。'
    state=$(ctl show "$unit" --property=LoadState --value)
    fragment=$(ctl show "$unit" --property=FragmentPath --value)
    [ -z "$(ctl show "$unit" --property=DropInPaths --value)" ] || fail '检测到其他服务覆盖文件。'
    case "$state:$fragment" in "loaded:$service"|not-found:) ;; *) fail '存在其他来源的同名服务。' ;; esac
    absent "/etc/init.d/$name" || fail '不允许安装多个 BBR 服务。'
else
    service=/etc/init.d/$name
    absent "/etc/systemd/system/$name.service" || fail '不允许安装多个 BBR 服务。'
    if command -v rc-service >/dev/null && command -v rc-update >/dev/null && [ -x /sbin/openrc-run ]; then manager=openrc
    elif command -v update-rc.d >/dev/null && command -v start-stop-daemon >/dev/null; then manager=sysv
    else fail '未找到 systemd、OpenRC 或 SysV。请用本机服务管理器启动 hopaxis bbr-host。'; fi
fi
safe_dir /etc
safe_dir "${service%/*}"
if [ "$op" = install ]; then
    case "$node" in ''|[!A-Za-z0-9]*|*[!A-Za-z0-9_.-]*) fail '无效节点 ID。' ;; esac
    case "$(uname -m)" in
        x86_64|amd64) arch=amd64 machine=62 class=2 ;;
        aarch64|arm64) arch=arm64 machine=183 class=2 ;;
        armv7|armv7l) arch=armv7 machine=40 class=1 ;;
        *) fail '仅支持 Linux amd64、arm64 或 armv7。' ;;
    esac
    pin=$(printf '%s' "$pin" | tr A-F a-f)
    if [ -n "$offline" ]; then
        [ -z "$source$expected" ] || fail '离线目录和程序参数不能混用。'
        case "$offline" in /*|./*) ;; *) offline=./$offline ;; esac
        sums=$offline/SHA256SUMS
        [ -f "$sums" ] && [ ! -L "$sums" ] || fail '未找到离线 SHA256SUMS。'
        if [ -n "${HOPAXIS_SUMS_SHA256:-}" ]; then
            [ "$(digest "$sums")" = "$HOPAXIS_SUMS_SHA256" ] || fail '离线清单摘要不匹配。'
        fi
        file=hopaxis-linux-$arch
        source=$offline/$file
        expected=$(awk -v name="$file" '$2==name || $2=="./"name {if (++n>1 || NF!=2) exit 1; print tolower($1)}' "$sums") ||
            fail '清单中程序摘要重复或有误。'
    fi
    [ "${#node}" -le 64 ] && hex "$pin" && hex "$expected" || fail '请核对节点 ID、控制器公钥指纹和程序摘要。'
    case "$source" in /*|./*) ;; *) source=./$source ;; esac
    [ -f "$source" ] && [ ! -L "$source" ] && [ -s "$source" ] && [ "$(digest "$source")" = "$expected" ] ||
        fail '宿主机程序的 SHA-256 校验失败。'
    od -An -tu1 -N20 <"$source" | awk -v m="$machine" -v c="$class" '
        {for(i=1;i<=NF;i++) b[++n]=$i}
        END {exit !(n==20 && b[1]==127 && b[2]==69 && b[3]==76 && b[4]==70 &&
            b[5]==c && b[6]==1 && b[7]==1 && (b[17]==2 || b[17]==3) && b[18]==0 && b[19]==m && b[20]==0)}' ||
        fail '宿主机程序与本机 Linux 架构不符。'
    bbr=0
    if [ "${HOPAXIS_ALLOW_BBR-1}" = 1 ]; then bbr=1; fi
    persist=0
    if [ "${HOPAXIS_ALLOW_BBR_PERSIST-1}" = 1 ]; then persist=1; fi
    if absent "$config"; then install -d -m 0700 "$config"; fi
    for directory in /usr /usr/local /usr/local/lib "$lib"; do
        if absent "$directory"; then install -d -m 0755 "$directory"; fi
        safe_dir "$directory"
    done
fi
safe_dir "$config"
safe_dir "$lib"
[ "$(stat -c '%a' "$config")" = 700 ] || fail '请核对 /etc/hopaxis 的 0700 权限。'
exec 9>"$config/.bbr-host.lock"
flock -n 9 || fail '正在维护宿主机 BBR 服务。'
verify() {
    record=$config/.installed-${1##*/}
    if absent "$1" && absent "$record" && [ "$op" = install ]; then return 0; fi
    [ -f "$1" ] && secure "$1" && [ -f "$record" ] && secure "$record" && [ "$(digest "$1")" = "$(cat "$record")" ] ||
        fail "$1 无安装记录或已被修改，请先人工核对。"
}
for path in "$binary" "$binding" "$service" "$helper"; do verify "$path"; done
stop() {
    case "$manager" in
        systemd) ctl stop "$unit" ;;
        openrc) if rc-service "$name" status >/dev/null 2>&1; then rc-service "$name" stop; fi ;;
        sysv) "$service" stop ;;
    esac
}
start() {
    case "$manager" in
        systemd) ctl daemon-reload; ctl enable --now "$unit"; ctl is-active --quiet "$unit" ;;
        openrc) rc-update add "$name" default; rc-service "$name" start 9>&- ;;
        sysv) update-rc.d "$name" defaults; "$service" start 9>&- ;;
    esac
    set -- bbr-host --mode docker --from-config --network --check
    if grep -q -e '--share-socket' "$service"; then set -- "$@" --share-socket; fi
    "$binary" "$@" </dev/null
}
if [ "$op" = resume ]; then start; exit 0; fi
if [ "$op" = remove ] || [ "$op" = pause ]; then
    stop
    case "$manager" in
        systemd) ctl disable "$unit" ;;
        openrc) if [ -e "/etc/runlevels/default/$name" ]; then rc-update del "$name" default; fi ;;
        sysv) update-rc.d -f "$name" remove ;;
    esac
    if [ "$op" = pause ]; then exit 0; fi
    for path in "$service" "$binding" "$binary" "$helper"; do
        verify "$path"
        rm -- "$path" "$config/.installed-${path##*/}"
    done
    if [ "$manager" = systemd ]; then ctl daemon-reload; fi
    printf '%s\n' '已移除 Docker 宿主机 BBR 服务，保留当前参数、启动文件和恢复记录。'
    exit 0
fi
if [ -f "$binding" ]; then
    grep -Fxq "HOPAXIS_NODE_ID=$node" "$binding" && grep -Fxq "HOPAXIS_FINGERPRINT=$pin" "$binding" ||
        fail '已有其他节点的绑定。请先用原节点还原参数并移除旧服务。'
fi
work=$(mktemp -d "$config/.bbr.XXXXXXXX")
staged=
cleanup() { if [ -n "$staged" ]; then rm -f -- "$staged"; fi; rm -rf -- "$work"; }
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
{
    printf 'HOPAXIS_NODE_ID=%s\nHOPAXIS_FINGERPRINT=%s\nHOPAXIS_ALLOW_BBR=%s\nHOPAXIS_ALLOW_BBR_PERSIST=%s\n' "$node" "$pin" "$bbr" "$persist"
    case ${HOPAXIS_CONTROLLER:-} in
        https://*|tcp://*) printf '%s\n' "$HOPAXIS_CONTROLLER" | grep -Eq '^(https|tcp)://[][a-zA-Z0-9.:-]+$' && [ "$(printf %s "$HOPAXIS_CONTROLLER" | wc -l)" -eq 0 ] || fail '控制器地址无效。'
            printf 'HOPAXIS_CONTROLLER=%s\n' "$HOPAXIS_CONTROLLER" ;;
    esac
    if [ "${HOPAXIS_INGRESS_PORTS+x}" = x ]; then
        case $HOPAXIS_INGRESS_PORTS in *[!tcpud0-9/,]*) fail '请核对本机入站端口范围。' ;; esac
        [ "${#HOPAXIS_INGRESS_PORTS}" -le 4096 ] || fail '本机入站端口范围过长。'
        printf 'HOPAXIS_INGRESS_PORTS=%s\n' "$HOPAXIS_INGRESS_PORTS"
    fi
    for flag in HOPAXIS_ENABLE_NFT HOPAXIS_ENABLE_IPTABLES HOPAXIS_ALLOW_INGRESS; do
        case "$flag" in
            HOPAXIS_ENABLE_NFT) value=${HOPAXIS_ENABLE_NFT-1} ;;
            HOPAXIS_ENABLE_IPTABLES) value=${HOPAXIS_ENABLE_IPTABLES-1} ;;
            HOPAXIS_ALLOW_INGRESS) value=${HOPAXIS_ALLOW_INGRESS-1} ;;
        esac
        if [ "$value" != 1 ]; then value=0; fi
        printf '%s=%s\n' "$flag" "$value"
    done
} >"$work/binding"
if [ "$manager" = systemd ]; then render_unit >"$work/unit"; perms=0644
else render_init >"$work/unit"; perms=0755; fi
put() {
    verify "$2"
    staged=$(mktemp "${2%/*}/.bbr.XXXXXXXX")
    install -m "$3" "$1" "$staged"
    checksum=$(digest "$staged")
    [ "$checksum" = "$4" ] || fail '宿主机服务安装文件发生变化。'
    mv -f "$staged" "$2"
    staged=$(mktemp "$config/.digest.XXXXXXXX")
    printf '%s\n' "$checksum" >"$staged"
    mv -f "$staged" "$config/.installed-${2##*/}"
    staged=
}
if [ -f "$service" ]; then stop; fi
put "$0" "$helper" 0755 "$(digest "$0")"
put "$source" "$binary" 0755 "$expected"
put "$work/binding" "$binding" 0600 "$(digest "$work/binding")"
put "$work/unit" "$service" "$perms" "$(digest "$work/unit")"
start
printf '%s\n' 'Docker 宿主机网络服务已安装。BBR、入站和转发规则等待管理员操作。'
