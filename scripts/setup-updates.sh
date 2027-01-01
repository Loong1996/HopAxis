#!/bin/sh
# One-time enrollment only. The web application never receives a Docker socket.
# All paths and Compose inputs below must be trusted by the host operator.
set +x +v +a
set -eu
umask 077
PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin
export PATH
usage(){
    printf '%s\n' '用法' \
      '  sudo sh setup-updates.sh native controller|node [--apply]' \
      '  sudo sh setup-updates.sh docker controller|node --project NAME --file /abs/compose.yaml [--apply]' \
      '默认只预检。--apply 将重启选定的原生服务或重建选定的 Compose 容器。' \
      '支持 Linux systemd 与本机 Docker Compose，须先安装带更新中心的 hopaxis。'
}
fail(){ printf '%s\n' "$*" >&2; exit 1; }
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
case "${1:-}" in ''|-h|--help) usage; exit 0;; esac
[ "$#" -ge 2 ] || fail '需指定部署方式和服务角色。'
mode=$1 role=$2
shift 2
case "$mode" in native|docker) ;; *) fail '只接受 native 或 docker。';; esac
case "$role" in controller|node) ;; *) fail '角色只能是 controller 或 node。';; esac
apply=no project= file=
while [ "$#" -gt 0 ]; do
    case "$1" in
        --project) [ "$#" -ge 2 ] && [ -z "$project" ] || fail '项目参数无效。'; project=$2; shift;;
        --file) [ "$#" -ge 2 ] && [ -z "$file" ] || fail '配置路径无效。'; file=$2; shift;;
        --apply) apply=yes;;
        *) fail '未知选项。';;
    esac
    shift
done
[ "$(uname -s)" = Linux ] && [ "$(id -u)" = 0 ] || fail '请在 Linux 主机使用 sudo。'
command -v systemctl >/dev/null || fail '此脚本需要 systemd。'
for tool in awk sha256sum stat mktemp; do command -v "$tool" >/dev/null || missing_tool "$tool"; done
bin=/usr/local/bin/hopaxis
# Parent directories may not be writable by the managed container.
trusted(){
    check=$1
    while [ "$check" != / ]; do
        [ ! -L "$check" ] && [ "$(stat -c %u -- "$check")" = 0 ] || fail "路径须由 root 管理且不能是符号链接 $check"
        bits=$(stat -c %a -- "$check")
        [ $((0$bits & 0022)) -eq 0 ] || fail "路径允许其他用户修改 $check"
        check=$(dirname -- "$check")
    done
}
# A standard panel installation keeps a private, independently verified
# supervisor. It never replaces a native Node or the shared host CLI.
container_bin=$bin
panel_root=/var/lib/hopaxis-updates/hopaxis-panel/controller
if [ "$mode" = docker ] && [ "$role" = controller ] && [ "$project" = hopaxis-panel ] &&
   { [ -e "$panel_root/supervisor" ] || [ -e "$panel_root/supervisor.sha256" ]; }; then
    bin=$panel_root/supervisor
    trusted "$panel_root/supervisor.sha256"
    trusted "$bin"
    [ -f "$panel_root/supervisor.sha256" ] && [ -f "$bin" ] &&
        [ "$(sha256sum "$bin" | awk '{print $1}')" = "$(cat "$panel_root/supervisor.sha256")" ] ||
        fail '面板专用更新程序摘要不符。'
fi
# The v2.5 official Node wizard already installed an image supervisor.
# Never overwrite that unit or add a second bridge to the same service.
if [ "$mode" = docker ] && [ "$role" = node ] && [ "$project" = hopaxis-node ] &&
   [ "$file" = /etc/hopaxis/compose-node/compose.yaml ] &&
   [ -f /etc/hopaxis/.installed-hopaxis-update-node-supervisor ]; then
    unset SYSTEMD_UNIT_PATH SYSTEMD_BUS_ADDRESS DBUS_SYSTEM_BUS_ADDRESS SYSTEMD_HOST SYSTEMD_MACHINE
    unit=hopaxis-update-hopaxis-node-node.service
    recorded() {
        trusted "$1"
        trusted "$2"
        [ -f "$1" ] && [ -f "$2" ] && [ "$(sha256sum "$1" | awk '{print $1}')" = "$(cat "$2")" ] ||
            fail '已接入的更新程序或配置已变化，请核对原安装记录。'
    }
    recorded "$file" /etc/hopaxis/.node-install/compose.sha256
    recorded "/etc/systemd/system/$unit" "/etc/hopaxis/.installed-$unit"
    recorded /var/lib/hopaxis-updates/hopaxis-node/node/supervisor /etc/hopaxis/.installed-hopaxis-update-node-supervisor
    [ "$(systemctl --system show "$unit" --property=FragmentPath --value)" = "/etc/systemd/system/$unit" ] &&
        [ -z "$(systemctl --system show "$unit" --property=DropInPaths --value)" ] &&
        systemctl --system is-active --quiet "$unit" || fail '已存在向导接入的更新服务，请先核对本机状态。'
    printf '%s\n' '同版接入向导已配置 Compose 节点更新。无需再次授权或重建容器。'
    exit 0
fi
[ -f "$bin" ] && [ -x "$bin" ] || fail '请先用同一发布包的 install.sh 安装宿主机程序。'
trusted "$bin"
probe(){
    "$bin" update-host --help 2>&1 | grep -q -- '-bridge' || fail '请先手动升级到包含更新中心的版本。'
    version=$("$bin" version)
    printf '%s\n' "$version" | grep -Eq '^v2\.(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})$' || fail '仅支持正式版。'
}
# Write a new dedicated file or recognize our exact previous content.
# Refuse to replace an unrelated or locally customized unit.
materialize(){
    dst=$1
    tmp=$(mktemp "${dst}.XXXXXX") || exit 1
    cat > "$tmp"
    if [ -e "$dst" ] || [ -L "$dst" ]; then
        if [ -L "$dst" ] || ! cmp -s "$tmp" "$dst"; then
            rm -f "$tmp"
            fail "文件已有其他内容，请手动检查 $dst"
        fi
        rm -f "$tmp"
    else
        chmod 0644 "$tmp"
        ln "$tmp" "$dst"
        rm -f "$tmp"
    fi
}
if [ "$mode" = native ]; then
    [ -z "$file$project" ] || fail '原生模式不需要 Compose 参数。'
    unset SYSTEMD_UNIT_PATH SYSTEMD_BUS_ADDRESS DBUS_SYSTEM_BUS_ADDRESS
    export SYSTEMD_COLORS=0 SYSTEMD_PAGER=cat LC_ALL=C
    unit=hopaxis-$role.service
    service=/etc/systemd/system/$unit
    drop=$service.d
    grant=$drop/90-hopaxis-updates.conf
    config=/etc/hopaxis
    role_env=$config/$role.env
    standard='仅支持 /etc/systemd/system 中直接运行标准程序的服务。请保留数据和身份，按 docs/update-center.md 的手动部署步骤核对本机授权。'
    changed='检查期间服务或配置已变化，未重启，请核实后重新预检。'
    property(){ systemctl show "$unit" --property="$1" --value; }
    grant_text(){ printf '%s\n' '[Service]' 'Environment=HOPAXIS_ALLOW_UPDATES=1' 'KillMode=mixed'; }
    verify_file(){
        [ -f "$1" ] || fail "$standard"
        trusted "$1"
    }
    # Compare both installer records when present. A hand-installed standard
    # service may have neither record. Never silently ignore a partial record.
    verify_component(){
        verify_file "$1"
        sum=$(sha256sum "$1") || fail '无法计算安装文件摘要。'
        if [ "$managed" = yes ]; then
            record=$config/.installed-${1##*/}
            verify_file "$record"
            [ "$(cat "$record")" = "${sum%% *}" ] || fail '安装文件与记录不符，请先检查原安装。'
        fi
        printf '%s\n' "$sum"
    }
    # Never source or print configuration. Recognize exactly one active
    # ExecStart in the base unit, and no command overrides in drop-ins.
    verify_commands(){
        awk -v binary="$bin" -v role="$role" -v envfile="$role_env" -v expected="$2" '
            /^[[:space:]]*([#;]|$)/ { next }
            /HOPAXIS_(ALLOW_UPDATES|UPDATE_BRIDGE)|[[:space:]]-(-)?(allow-updates|update-bridge)(=|[[:space:]]|$)/ { bad=1 }
            /^[[:space:]]*\[/ { service=($0 ~ /^[[:space:]]*\[Service\][[:space:]]*$/); next }
            /^[[:space:]]*EnvironmentFile[[:space:]]*=/ {
                sub(/^[^=]*=[[:space:]]*-?/, "")
                if (!expected || $0!=envfile) bad=1
            }
            /^[[:space:]]*ExecStart[[:space:]]*=/ {
                sub(/^[^=]*=[[:space:]]*/, "")
                if (!service || $1!=binary || $2!=role) bad=1
                count++
            }
            END {exit (bad || count+0!=expected)}
        ' "$1" || fail "$standard"
    }
    # All output stays in the shell as a comparison token. Check both the
    # loaded command and the running inode, even on an unmarked manual install.
    native_identity() (
        systemctl is-active --quiet "$unit" || fail '请先检查原服务，脚本不会启动已停止的角色。'
        [ "$(property LoadState)" = loaded ] && [ "$(property FragmentPath)" = "$service" ] &&
            [ "$(property NeedDaemonReload)" = no ] || fail "$standard"
        invocation=$(property InvocationID) || fail "$standard"
        pid=$(property MainPID) || fail "$standard"
        case "$pid" in ''|0*|1|*[!0-9]*) fail "$standard";; esac
        case "$invocation" in *[!a-f0-9]*) fail "$standard";; esac
        [ "${#invocation}" = 32 ] && [ "/proc/$pid/exe" -ef "$bin" ] || fail "$standard"
        tr '\n\000' ' \n' <"/proc/$pid/cmdline" | awk -v binary="$bin" -v role="$role" '
            NR==1 {ok=($0==binary)} NR==2 {ok=ok && $0==role} END {exit (NR<2 || !ok)}
        ' || fail "$standard"
        command_line=$(property ExecStart) || fail "$standard"
        case "$command_line" in
            *'} {'*) fail "$standard";;
            "{ path=$bin ; argv[]=$bin $role "*) ;;
            *) fail "$standard";;
        esac
        managed=no
        for marker in "$config/.installed-hopaxis" "$config/.installed-$unit"; do
            if [ -e "$marker" ] || [ -L "$marker" ]; then managed=yes; fi
        done
        printf '%s:%s|%s\n' "$invocation" "$pid" "$managed"
        verify_component "$bin"
        verify_component "$service"
        verify_commands "$service" 1
        if [ -e "$role_env" ] || [ -L "$role_env" ]; then
            verify_file "$role_env"
            if grep -Eq '^[[:space:]]*HOPAXIS_(ALLOW_UPDATES|UPDATE_BRIDGE)[[:space:]]*=' "$role_env"; then
                fail '服务环境文件已有更新选项，请先按部署说明核对，防止覆盖本机授权。'
            fi
            sha256sum "$role_env" || fail "$standard"
        fi
        if [ -e "$drop" ] || [ -L "$drop" ]; then trusted "$drop"; fi
        paths=$(property DropInPaths) || fail "$standard"
        # Refuse hidden, runtime or not-yet-loaded overrides. Local certificate
        # and onboarding credential settings remain intact.
        for extra in "$drop"/*.conf; do
            if [ ! -e "$extra" ] && [ ! -L "$extra" ]; then continue; fi
            case " $paths " in *" $extra "*) ;; *) fail "$standard";; esac
        done
        set -f
        for extra in $paths; do
            [ "${extra%/*}" = "$drop" ] || fail "$standard"
            verify_file "$extra"
            if [ "$extra" = "$grant" ]; then
                grant_text | cmp -s - "$grant" || fail "文件已有其他内容，请手动检查 $grant"
            else
                verify_commands "$extra" 0
                sha256sum "$extra" || fail "$standard"
            fi
        done
        if [ "$1" = enabled ] || [ "$1" = running ]; then
            case " $paths " in *" $grant "*) ;; *) fail "$changed";; esac
            [ "$(property KillMode)" = mixed ] || fail "$changed"
            property Environment | grep -Eq '(^|[[:space:]])HOPAXIS_ALLOW_UPDATES=1([[:space:]]|$)' || fail "$changed"
            if [ "$1" = running ]; then
                tr '\000' '\n' <"/proc/$pid/environ" | grep -qx HOPAXIS_ALLOW_UPDATES=1 ||
                    fail '重启后的服务没有获得受管更新授权。'
            fi
        elif [ "$1" = present ]; then
            [ -f "$grant" ] || fail "$changed"
        else
            [ ! -e "$grant" ] && [ ! -L "$grant" ] || fail "$changed"
        fi
        [ "$(property InvocationID)" = "$invocation" ] || fail "$changed"
    )
    before=absent
    if [ -e "$grant" ] || [ -L "$grant" ]; then before=present; fi
    original=$(native_identity "$before")
    probe
    printf '将为 %s 启用受管更新，仅重启该服务。程序版本 %s\n' "$unit" "$version"
    [ "$apply" = yes ] || exit 0
    current=$(native_identity "$before")
    [ "$current" = "$original" ] || fail "$changed"
    mkdir -p "$drop"
    trusted "$drop"
    # Keep the staging link until the new effective unit has passed validation.
    # Only undo our own newly added file, never an operator replacement.
    stage=
    cleanup(){
        if [ -n "$stage" ]; then
            if [ ! -L "$grant" ] && [ "$stage" -ef "$grant" ] && grant_text | cmp -s - "$grant"; then
                rm -f "$grant"
                systemctl daemon-reload || :
            fi
            rm -f "$stage"
        fi
    }
    trap cleanup EXIT
    trap 'exit 1' HUP INT TERM
    if [ "$before" = absent ]; then
        stage=$(mktemp "$drop/.hopaxis-update.XXXXXXXX")
        grant_text >"$stage"
        chmod 0644 "$stage"
        ln "$stage" "$grant" || fail "$changed"
    fi
    systemctl daemon-reload
    current=$(native_identity enabled)
    [ "$current" = "$original" ] || fail "$changed"
    systemctl try-restart "$unit"
    # Type=exec can report active and then exit during initialization.
    # Confirm a new invocation of the same installation, including its grant.
    sleep 1
    restarted=$(native_identity running) || fail '原生服务启动未通过核验，请检查本机服务日志。'
    [ "${restarted%%|*}" != "${original%%|*}" ] && [ "${restarted#*|}" = "${original#*|}" ] ||
        fail '未确认原服务已按预期重启，请检查本机服务日志。'
    if [ -n "$stage" ]; then rm -f "$stage"; stage=; fi
    printf '已重启 %s，请检查「更新中心」的服务状态。\n' "$unit"
    exit 0
fi
probe

case "$project" in ''|[-_]*|*[!a-z0-9_-]*) fail '请填写已有项目名。';; esac
[ "${#project}" -le 63 ] || fail '项目名过长。'
case "$file" in /*) ;; *) fail '请使用 Compose 配置的绝对路径。';; esac
case "$file" in *[!a-zA-Z0-9./_-]*|*//*|*/../*|*/./*) fail '配置路径须规范且不含空格。';; esac
[ -f "$file" ] || fail '找不到 Compose 文件。'
trusted "$file"
folder=$(dirname "$file")
if [ -e "$folder/.env" ] || [ -L "$folder/.env" ]; then trusted "$folder/.env"; fi
command -v docker >/dev/null || missing_tool docker
[ -S /var/run/docker.sock ] || fail '只支持本机标准 Docker 套接字。'
unset CDPATH DOCKER_CONTEXT DOCKER_CONFIG DOCKER_TLS_VERIFY DOCKER_TLS DOCKER_CERT_PATH DOCKER_API_VERSION \
      COMPOSE_FILE COMPOSE_PROFILES COMPOSE_PROJECT_NAME COMPOSE_DISABLE_ENV_FILE COMPOSE_ENV_FILES \
      COMPOSE_PATH_SEPARATOR COMPOSE_CONVERT_WINDOWS_PATHS HOPAXIS_PACKAGE_DIR
export DOCKER_HOST=unix:///var/run/docker.sock
cd "$folder"
dc(){ docker compose -p "$project" -f "$file" "$@"; }
cid=$(dc ps -q "$role") || {
    docker compose version >/dev/null 2>&1 || missing_tool compose
    fail '无法核对 Compose 服务，请检查本机 Docker 和项目配置。'
}
printf '%s\n' "$cid" | grep -Eq '^[0-9a-f]{64}$' && [ "${#cid}" -eq 64 ] || fail '仅允许单个正在运行的 Compose 服务。'
base=/var/lib/hopaxis-updates/$project/$role
unit=hopaxis-update-$project-$role.service
overlay=$base/bridge.json
existing=$(docker inspect --format '{{index .Config.Labels "com.docker.compose.project.config_files"}}' "$cid")
case "$existing" in "$file"|"$file,$overlay"|"$file,$overlay,$base/private/image.override.json") ;; *) fail '检测到不同的 Compose 来源或额外叠加文件。请使用手工接入步骤。';; esac
docker exec "$cid" "$container_bin" "$role" --help 2>&1 | grep -q -- '-update-bridge' || fail '该容器版本尚无更新中心，请先手工换到新镜像。'
printf '将为项目 %s 的 %s 接入宿主机更新服务。仅首次接入需重建该容器。\n' "$project" "$role"
[ "$apply" = yes ] || exit 0
mkdir -p "$base"
trusted "$base"
if [ -e "$base/source.env" ] || [ -L "$base/source.env" ]; then trusted "$base/source.env"; fi
if [ ! -d "$base/mailbox" ]; then
    mkdir "$base/mailbox"
    chown 65532:65532 "$base/mailbox"
fi
[ ! -L "$base/mailbox" ] && [ "$(stat -c %u:%a "$base/mailbox")" = 65532:700 ] || fail '更新通信目录权限异常。'
mkdir -p "$base/private"
trusted "$base/private"
bridge_config() {
    printf '{"services":{"%s":{"environment":{"HOPAXIS_UPDATE_BRIDGE":"/run/hopaxis-update"%s},"volumes":["%s/mailbox:/run/hopaxis-update"]}}}\n' "$role" "$1" "$base"
}
# Preserve an existing explicit opt-in from panel_github.py. Enrollment
# itself must never grant GitHub access or accept arbitrary extra fields.
saved=$base/private/bridge.before-github.json
if [ "$role" = controller ] && [ "$project" = hopaxis-panel ] &&
   [ "$existing" = "$file,$overlay,$base/private/image.override.json" ] &&
   [ -f "$saved" ] && [ -f "$overlay" ]; then
    trusted "$saved"
    trusted "$overlay"
    online=',"HOPAXIS_MIRROR_ONLY":"0","HOPAXIS_SUMS_VERSION":"v2.6.1"'
    bridge_config '' | cmp -s - "$saved" || fail '原通信配置备份不符。'
    if ! bridge_config '' | cmp -s - "$overlay"; then
        bridge_config "$online" | cmp -s - "$overlay" || fail '更新通信配置已自定义，未改动。'
    fi
else
    bridge_config '' | materialize "$overlay"
fi
printf '%s\n' '[Unit]' 'Description=HopAxis local image update service' 'After=docker.service' 'Requires=docker.service' \
    '[Service]' 'Type=exec' 'UMask=0077' 'Environment=DOCKER_HOST=unix:///var/run/docker.sock' \
    "EnvironmentFile=-$base/source.env" "WorkingDirectory=$folder" \
    "ExecStart=$bin update-host --project $project --service $role --file $file --file $overlay --state $base/private --bridge $base/mailbox" \
    'Restart=on-failure' 'RestartSec=10s' 'PrivateTmp=true' 'NoNewPrivileges=true' \
    '[Install]' 'WantedBy=multi-user.target' | materialize "/etc/systemd/system/$unit"
if [ "$existing" = "$file" ]; then
    "$bin" update-host --check-setup --project "$project" --service "$role" --file "$file" \
      --file "$overlay" --state "$base/private" --bridge "$base/mailbox" ||
        fail '当前服务与计划配置不匹配，未重建容器。请核对 .env、启动命令、镜像、角色和挂载。'
    [ "$(dc ps -q "$role")" = "$cid" ] || fail '检查期间服务已被替换，未重建容器。'
    dc -f "$overlay" up -d --no-deps --no-build --pull never "$role"
fi
systemctl daemon-reload
systemctl enable --now "$unit"
systemctl is-active --quiet "$unit"
printf '更新服务 %s 已启动，请在面板核实。后续手动重建须同时保留通信和版本覆盖文件。\n' "$unit"
