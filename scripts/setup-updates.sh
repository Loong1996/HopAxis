#!/bin/sh
# One-time enrollment only. The web application never receives a Docker socket.
# All paths and Compose inputs below must be trusted by the host operator.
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
[ -f "$bin" ] && [ -x "$bin" ] || fail '请先用同一发布包的 install.sh 安装宿主机程序。'
trusted "$bin"
"$bin" update-host --help 2>&1 | grep -q -- '-bridge' || fail '请先手动升级到包含更新中心的版本。'
version=$("$bin" version)
printf '%s\n' "$version" | grep -Eq '^v2\.(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})$' || fail '仅支持正式版。'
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
    unit=hopaxis-$role.service
    systemctl is-active --quiet "$unit" || fail '请先检查原服务，脚本不会启动已停止的角色。'
    service=$(systemctl show "$unit" --property=FragmentPath --value)
    [ -f "$service" ] && grep -Fq "ExecStart=$bin $role " "$service" || fail '只支持由标准安装脚本部署的服务。'
    trusted "$service"
    if [ -e "/etc/hopaxis/$role.env" ] || [ -L "/etc/hopaxis/$role.env" ]; then
        trusted "/etc/hopaxis/$role.env"
        if grep -Eq '^[[:space:]]*HOPAXIS_(ALLOW_UPDATES|UPDATE_BRIDGE)[[:space:]]*=' "/etc/hopaxis/$role.env"; then
            fail '服务环境文件已有更新选项，请先按部署说明核对，防止覆盖本机授权。'
        fi
    fi
    drop=/etc/systemd/system/$unit.d
    printf '将为 %s 启用受管更新，仅重启该服务。程序版本 %s\n' "$unit" "$version"
    [ "$apply" = yes ] || exit 0
    mkdir -p "$drop"
    trusted "$drop"
    printf '%s\n' '[Service]' 'Environment=HOPAXIS_ALLOW_UPDATES=1' 'KillMode=mixed' | materialize "$drop/90-hopaxis-updates.conf"
    systemctl daemon-reload
    systemctl restart "$unit"
    systemctl is-active --quiet "$unit"
    printf '已重启 %s，请检查「更新中心」的服务状态。\n' "$unit"
    exit 0
fi

case "$project" in ''|[-_]*|*[!a-z0-9_-]*) fail '请填写已有项目名。';; esac
[ "${#project}" -le 63 ] || fail '项目名过长。'
case "$file" in /*) ;; *) fail '请使用 Compose 配置的绝对路径。';; esac
case "$file" in *[!a-zA-Z0-9./_-]*|*//*|*/../*|*/./*) fail '配置路径须规范且不含空格。';; esac
[ -f "$file" ] || fail '找不到 Compose 文件。'
trusted "$file"
folder=$(dirname "$file")
if [ -e "$folder/.env" ] || [ -L "$folder/.env" ]; then trusted "$folder/.env"; fi
[ -S /var/run/docker.sock ] || fail '只支持本机标准 Docker 套接字。'
unset CDPATH DOCKER_CONTEXT DOCKER_CONFIG DOCKER_TLS_VERIFY DOCKER_TLS DOCKER_CERT_PATH DOCKER_API_VERSION \
      COMPOSE_FILE COMPOSE_PROFILES COMPOSE_PROJECT_NAME COMPOSE_DISABLE_ENV_FILE COMPOSE_ENV_FILES \
      COMPOSE_PATH_SEPARATOR COMPOSE_CONVERT_WINDOWS_PATHS HOPAXIS_PACKAGE_DIR
export DOCKER_HOST=unix:///var/run/docker.sock
cd "$folder"
dc(){ docker compose -p "$project" -f "$file" "$@"; }
cid=$(dc ps -q "$role")
printf '%s\n' "$cid" | grep -Eq '^[0-9a-f]{64}$' && [ "${#cid}" -eq 64 ] || fail '仅允许单个正在运行的 Compose 服务。'
base=/var/lib/hopaxis-updates/$project/$role
unit=hopaxis-update-$project-$role.service
overlay=$base/bridge.json
existing=$(docker inspect --format '{{index .Config.Labels "com.docker.compose.project.config_files"}}' "$cid")
case "$existing" in "$file"|"$file,$overlay"|"$file,$overlay,$base/private/image.override.json") ;; *) fail '检测到不同的 Compose 来源或额外叠加文件。请使用手工接入步骤。';; esac
docker exec "$cid" "$bin" "$role" --help 2>&1 | grep -q -- '-update-bridge' || fail '该容器版本尚无更新中心，请先手工换到新镜像。'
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
printf '{"services":{"%s":{"environment":{"HOPAXIS_UPDATE_BRIDGE":"/run/hopaxis-update"},"volumes":["%s/mailbox:/run/hopaxis-update"]}}}\n' "$role" "$base" | materialize "$overlay"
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
