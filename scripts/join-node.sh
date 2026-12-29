#!/bin/sh
# Verify this script and its release manifest independently before running.
# The only secret input is through the terminal. Never source an env file.
set +x +v +a
set -eu
umask 077
PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin
LC_ALL=C
export PATH LC_ALL
unset CDPATH DOCKER_CONTEXT DOCKER_HOST DOCKER_CONFIG DOCKER_CERT_PATH DOCKER_TLS_VERIFY DOCKER_TLS \
    DOCKER_API_VERSION DOCKER_DEFAULT_PLATFORM DOCKER_AUTH_CONFIG \
    DBUS_SYSTEM_BUS_ADDRESS SYSTEMD_BUS_ADDRESS SYSTEMD_HOST SYSTEMD_MACHINE \
    HOPAXIS_SUMS_FILE secret
DOCKER_HOST=unix:///var/run/docker.sock
export DOCKER_HOST

fail() { printf '%s\n' "$*" >&2; exit 1; }
usage() {
    printf '%s\n' \
        'sh join-node.sh native|docker --id ID --controller https://主机:端口 --fingerprint SHA256' \
        'sh join-node.sh retry|repair|upgrade' \
        '选项  --compose（仅 Docker 新机，推荐，更新需另行授权）、--proxy（隐藏输入管理代理）' \
        '      --drivers（原生安装外置驱动）、--offline 发布目录' \
        '在线时指定 HOPAXIS_VERSION 和 HOPAXIS_SUMS_SHA256。国内站使用单个 HOPAXIS_MIRRORS 和 HOPAXIS_MIRROR_ONLY=1。' \
        'retry 仅在原机首次登记失败后使用。repair、upgrade 复用已有配置，须先停机。'
}
mode=${1:-}
case "$mode" in
    -h|--help|'') usage; exit 0 ;;
    native|docker|retry|repair|upgrade) shift ;;
    *) usage >&2; exit 2 ;;
esac
id= controller= fingerprint= offline= proxy=0 drivers=0 compose=0
while [ "$#" -gt 0 ]; do
    case "$1" in
        --id|--controller|--fingerprint|--offline)
            [ "$#" -ge 2 ] && [ -n "$2" ] || fail '选项缺少值。'
            case "$1" in
                --id) id=$2 ;;
                --controller) controller=$2 ;;
                --fingerprint) fingerprint=$2 ;;
                --offline) offline=$(cd -P -- "$2" && pwd -P) || fail '无法打开离线目录。' ;;
            esac
            shift ;;
        --proxy) proxy=1 ;;
        --drivers) drivers=1 ;;
        --compose) [ "$mode" = docker ] && [ "$compose" = 0 ] || fail '--compose 仅限 Docker 新机安装。'; compose=1 ;;
        *) fail '未知选项。令牌和代理只能在提示后输入。' ;;
    esac
    shift
done

hex() { [ "${#1}" -eq 64 ] || return 1; case "$1" in *[!0-9a-fA-F]*) return 1 ;; esac; }
hash() { sum=$(sha256sum <"$1") || exit 1; printf '%s\n' "${sum%% *}"; }
valid_origin() {
    case "$1" in *[[:space:][:cntrl:]]*) return 1 ;; esac
    printf '%s\n' "$1" | awk '
        /^https:\/\/([a-zA-Z0-9_.-]+|\[[a-fA-F0-9:]+\])(:[0-9]+)?$/ {
            if (match($0, /:[0-9]+$/)) {
                port=substr($0,RSTART+1)
                if(length(port)>5 || port+0<1 || port+0>65535) exit 1
            }
            ok=1
        }
        END{if(!ok) exit 1}'
}
version=${HOPAXIS_VERSION:-}
pin=${HOPAXIS_SUMS_SHA256:-}
mirror=${HOPAXIS_MIRRORS:-}
strict=${HOPAXIS_MIRROR_ONLY:-0}
case "$mode" in
    native|docker)
        case "$id" in ''|[!a-zA-Z0-9]*|*[!a-zA-Z0-9_.-]*) fail '节点 ID 无效。' ;; esac
        [ "${#id}" -le 64 ] || fail '节点 ID 太长。'
        valid_origin "$controller" || fail '请只提供 HTTPS 管理地址和端口，不含路径、账号或查询参数。'
        hex "$fingerprint" || fail '指纹须为 64 位十六进制。'
        [ "$mode" != docker ] || [ "$drivers" = 0 ] || fail '镜像已内置驱动。' ;;
    *)
        [ -z "$id$controller$fingerprint" ] || fail '请保留原机配置，换机需要全新数据目录。'
        [ "$mode" != upgrade ] || [ "$proxy" = 0 ] || fail '升级不修改管理连接。' ;;
esac

if [ "$mode" != retry ]; then
    if [ "$version" != dev ]; then
        case "$version" in ''|*[!v0-9.]*) fail '请指定 HOPAXIS_VERSION。' ;; esac
        printf '%s\n' "$version" | grep -Eq '^v2\.[0-9]{1,4}\.[0-9]{1,4}$' || fail '版本格式为 v2.x.y。'
    fi
    [ -z "$pin" ] || hex "$pin" || fail '清单摘要无效。'
    pin=$(printf '%s' "$pin" | tr A-F a-f)
    if [ -z "$offline" ]; then
        [ -n "$pin" ] || fail '在线下载需要可信 SHA256SUMS 摘要。'
        case "$strict" in
            0)
                [ "$version" != dev ] && [ -z "$mirror" ] || fail '使用开发版或国内镜像必须指定 HOPAXIS_MIRROR_ONLY=1。'
                base=https://github.com/Loong1996/HopAxis/releases/download/$version
                redirects=10 ;;
            1)
                case "$mirror" in *[[:space:][:cntrl:]]*|*/../*|*/..|*/./*|*/.) fail '无效的镜像地址。' ;; esac
                host=${mirror#https://}
                host=${host%%/*}
                valid_origin "https://$host" && printf '%s\n' "$mirror" | grep -Eq '^https://([a-zA-Z0-9_.-]+|\[[a-fA-F0-9:]+\])(:[0-9]+)?(/[a-zA-Z0-9_.~/-]*)?$' ||
                    fail '只允许单个国内 HTTPS 镜像根目录。'
                if printf '%s\n' "${host%%:*}" | grep -Eiq '(^|\.)(github\.com|githubusercontent\.com|ghcr\.io)\.*$'; then
                    fail '严格镜像禁止 GitHub 地址。'
                fi
                base=${mirror%/}/$version
                redirects=0 ;;
            *) fail 'HOPAXIS_MIRROR_ONLY 无效。' ;;
        esac
    fi
fi
[ "$(uname -s)" = Linux ] && [ "$(id -u)" = 0 ] || fail '请在 Linux 上以 root 运行。'
[ -t 0 ] && [ -t 2 ] || fail '需要交互式 SSH 终端。'
config=/etc/hopaxis
project=hopaxis-node
folder=$config/compose-node
file=$folder/compose.yaml
volume=$project-data
unit=hopaxis-node.service
drop=/etc/systemd/system/$unit.d
token=
restore_tty=
work=$(mktemp -d /tmp/hopaxis-join.XXXXXXXX)
cleanup() {
    if [ -n "$restore_tty" ]; then stty "$restore_tty" || :; fi
    if [ -n "$token" ] && [ -f "$token" ] && [ ! -L "$token" ]; then : >"$token"; fi
    rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 1' INT TERM HUP

if [ "$mode" = docker ]; then
    # Use only the local daemon and system-installed CLI plugins, also in load-image.sh.
    [ -S /var/run/docker.sock ] || fail '请确认本机 Docker 已启动，使用标准本机套接字。'
    DOCKER_CONFIG=$work/docker
    mkdir "$DOCKER_CONFIG"
    export DOCKER_CONFIG
fi

confirm() {
    printf '请输入 %s 确认，其他输入取消\n' "$1" >&2
    IFS= read -r answer && [ "$answer" = "$1" ] || fail '已取消。'
}
read_private() {
    restore_tty=$(stty -g)
    stty -echo
    printf '%s\n' "$1" >&2
    IFS= read -r secret || fail '已取消。'
    stty "$restore_tty"
    restore_tty=
    printf '\n' >&2
    case "$secret" in ''|*[[:space:][:cntrl:]]*) fail '隐藏输入不能为空或带空白字符。' ;; esac
}
read_proxy() {
    read_private '请输入管理代理（HTTP、HTTPS、SOCKS5、SOCKS5H 的无凭据地址和端口，或 direct、system）'
    case "$secret" in
        system|direct) ;;
        http://*|https://*|socks5://*|socks5h://*)
            printf '%s\n' "$secret" | grep -Eq ':[0-9]+$' || fail '代理地址必须包含端口。'
            valid_origin "https://${secret#*://}" || fail '管理代理地址无效，请勿包含账号或密码。' ;;
        *) fail '不支持的管理代理。' ;;
    esac
    printf '%s\n' "$secret" >"$work/proxy"
    unset secret
}
read_token() {
    read_private '粘贴本次签发的一次性登记令牌（隐藏输入）'
    case "$secret" in *[!A-Za-z0-9]*) fail '请使用单机登记令牌。' ;; esac
    [ "${#secret}" -ge 20 ] && [ "${#secret}" -le 128 ] || fail '登记令牌长度无效。'
    printf '%s\n' "$secret" >"$work/token"
    unset secret
}
fetch() {
    if [ -n "$offline" ]; then
        [ -f "$offline/$1" ] && [ ! -L "$offline/$1" ] || fail '离线目录缺少常规发布文件。'
        cp "$offline/$1" "$work/$1"
    else
        curl -q -fsSL --globoff --proto '=https' --proto-redir '=https' --max-redirs "$redirects" \
            --connect-timeout 15 --max-time 90 --retry 2 --max-filesize 4194304 "$base/$1" -o "$work/$1"
    fi
}
checked_script() {
    digest=$(awk -v name="$1" '
        {sub(/\r$/,""); sub(/^\*/,"",$2); sub(/^\.\//,"",$2)}
        $2==name {if(++n>1 || NF!=2 || length($1)!=64 || $1~/[^0-9a-fA-F]/) exit 1; print tolower($1)}
        END{if(n!=1)exit 1}' "$work/SHA256SUMS") || fail '安装脚本清单缺项或重复。'
    fetch "$1"
    [ "$(hash "$work/$1")" = "$digest" ] || fail '安装器 SHA-256 校验失败。'
    grep -Fq HOPAXIS_MIRROR_ONLY "$work/$1" && grep -Fq HOPAXIS_SUMS_SHA256 "$work/$1" ||
        fail '需要支持清单校验与镜像隔离的新版安装器。'
}
install_release() {
    printf '%s\n' '1/3　校验发行清单与安装器'
    fetch SHA256SUMS
    actual=$(hash "$work/SHA256SUMS")
    hex "$actual" && { [ -z "$pin" ] || [ "$pin" = "$actual" ]; } || fail '清单 SHA-256 校验失败。'
    HOPAXIS_SUMS_FILE=$work/SHA256SUMS
    HOPAXIS_SUMS_SHA256=$actual
    export HOPAXIS_SUMS_FILE HOPAXIS_SUMS_SHA256
    if [ "$mode" = docker ]; then
        script=load-image.sh
        set --
    else
        script=install.sh
        set -- node
        if [ "$drivers" = 1 ]; then set -- "$@" --drivers; fi
        if [ "$mode" = upgrade ]; then set -- "$@" --upgrade; fi
    fi
    if [ -n "$offline" ]; then set -- "$@" --offline "$offline"; fi
    checked_script "$script"
    printf '%s\n' '2/3　逐项核验并安装'
    sh "$work/$script" "$@"
}
absent() { [ ! -e "$1" ] && [ ! -L "$1" ] || fail '发现已有配置或数据，禁止覆盖。请使用全新主机，或在原机修复。'; }
private_config() {
    [ -d "$config" ] && [ ! -L "$config" ] && [ "$(stat -c '%u:%a' "$config")" = 0:700 ] ||
        fail '请确认 /etc/hopaxis 为 root 所有且权限为 0700。'
}
stopped() {
    state=$(systemctl --system show "$unit" --property=ActiveState --value)
    case "$state" in inactive|failed) ;; *) fail '请先确认本机 Node 已停止。' ;; esac
}
fresh() {
    for path in "$config/node.env" "$config/node-proxy" "$config/enrollment-token" \
        /var/lib/hopaxis/node /var/lib/private/hopaxis/node "$drop/30-onboarding.conf" "$folder"; do absent "$path"; done
    [ ! -L "$drop" ] || fail '拒绝符号链接配置目录。'
    if [ "$mode" = docker ]; then
        existing=$(docker container ls --all --quiet --filter 'name=^/hopaxis-node$')
        [ -z "$existing" ] || fail '发现同名容器，请先核对原服务与数据卷。'
    fi
    if [ "$compose" = 1 ]; then
        for path in "$config"/docker-node.* "$config/node.token" "/etc/systemd/system/$unit" "$drop" \
            "/var/lib/hopaxis-updates/$project" "/etc/systemd/system/hopaxis-update-$project-node.service"; do
            absent "$path"
        done
        label="label=com.docker.compose.project=$project"
        containers=$(docker container ls --all --quiet --filter "$label")
        networks=$(docker network ls --quiet --filter "$label")
        volumes=$(docker volume ls --quiet --filter "$label")
        named=$(docker volume ls --quiet --filter "name=^$volume$")
        [ -z "$containers$networks$volumes$named" ] || fail 'Compose 项目或数据卷已存在，禁止复用。'
    fi
}
compose_cli() (
    # Do not read a caller's .env, COMPOSE_* options or alternate Docker context.
    cd "$1" || exit 1
    shift
    exec env -i PATH="$PATH" LC_ALL=C HOME="$work" DOCKER_CONFIG="$DOCKER_CONFIG" \
        DOCKER_HOST="$DOCKER_HOST" COMPOSE_DISABLE_ENV_FILE=1 docker compose "$@"
)
dc() { compose_cli "$folder" -p "$project" -f "$file" "$@"; }
check_volume() {
    # create is idempotent by name. Only accept the local volume with this install's marker.
    found=$(docker volume inspect --format '{{.Name}} {{.Driver}} {{.Scope}} {{if .Options}}custom{{else}}default{{end}} {{index .Labels "io.hopaxis.install"}}' "$volume")
    [ "$found" = "$volume local local default $marker" ] || fail '数据卷来源不符，禁止复用。'
}
check_defaults() {
    defaults=$(docker "$1" inspect --format '{{range .Config.Env}}{{println .}}{{end}}' "$2")
    printf '%s\n' "$defaults" | awk '/^HOPAXIS_DATA=\/data$/ {n++;next} /^HOPAXIS_/ {exit 1} END{if(n!=1) exit 1}' ||
        fail '镜像或容器的数据目录或权限选项不符。'
}
check_compose() {
    [ ! -L "$file" ] && [ "$(hash "$file")" = "$original" ] || fail 'Compose 配置已改变。'
    check_volume
    # Inspect only public metadata. Check the exact immutable container before
    # supplying its credential, and again after starting it by ID.
    found=$(docker container inspect --format '{{.Id}} {{.State.Status}} {{.Image}} {{.Config.User}}
{{index .Config.Labels "com.docker.compose.project"}} {{index .Config.Labels "com.docker.compose.service"}} {{index .Config.Labels "com.docker.compose.project.working_dir"}} {{index .Config.Labels "com.docker.compose.project.config_files"}}
{{.HostConfig.Privileged}} {{.HostConfig.ReadonlyRootfs}} {{.HostConfig.NetworkMode}} {{.HostConfig.RestartPolicy.Name}}
{{len .Config.Entrypoint}} {{index .Config.Entrypoint 0}} {{len .Config.Cmd}}{{range .Config.Cmd}} {{.}}{{end}}
{{len .Mounts}} {{range .Mounts}}{{if eq .Destination "/data"}}{{.Type}} {{.Name}} {{.RW}}{{end}}{{end}}
{{range .Mounts}}{{if eq .Destination "/run/secrets/token"}}{{.Type}} {{.Source}} {{.RW}}{{end}}{{end}}
{{range .Mounts}}{{if eq .Destination "/run/secrets/proxy"}}{{.Type}} {{.Source}} {{.RW}}{{end}}{{end}}' "$cid")
    [ "$found" = "$cid $1 $image 65532:65532
$project node $folder $file
false true host unless-stopped
1 /usr/local/bin/hopaxis 13 node --data /data --id $id --controller $controller --fingerprint $fingerprint --token-file /run/secrets/token --proxy-file /run/secrets/proxy
3 volume $volume true
bind $token false
bind $folder/proxy false" ] || fail 'Compose 容器状态、来源、镜像、角色或挂载与新建配置不符。'
    check_defaults container "$cid"
    users=$(docker container ls --all --quiet --no-trunc --filter "volume=$volume")
    [ "$users" = "$cid" ] || fail '数据卷没有由新建容器独占。'
}
start_compose() {
    fresh
    # Reserve a new, root-only directory, even if two installers raced.
    mkdir -m 0700 "$folder"
    token=$folder/token
    : >"$work/empty"
    install -m 0600 -o 65532 -g 65532 "$work/empty" "$token"
    install -m 0400 -o 65532 -g 65532 "$work/proxy" "$folder/proxy"
    # JSON is a subset of YAML. All substitutions below use validated public
    # values or fixed paths. Never put a token, proxy or socket in the config.
    cat >"$file" <<EOF
{
  "services": {
    "node": {
      "image": "$tag", "pull_policy": "never", "container_name": "$project",
      "command": ["node", "--data", "/data", "--id", "$id", "--controller", "$controller",
                  "--fingerprint", "$fingerprint", "--token-file", "/run/secrets/token",
                  "--proxy-file", "/run/secrets/proxy"],
      "restart": "unless-stopped", "network_mode": "host", "stop_grace_period": "30s",
      "read_only": true, "cap_drop": ["ALL"], "security_opt": ["no-new-privileges:true"],
      "volumes": [
        {"type": "volume", "source": "data", "target": "/data"},
        {"type": "bind", "source": "$token", "target": "/run/secrets/token", "read_only": true, "bind": {"create_host_path": false}},
        {"type": "bind", "source": "$folder/proxy", "target": "/run/secrets/proxy", "read_only": true, "bind": {"create_host_path": false}}
      ]
    }
  },
  "volumes": {"data": {"external": true, "name": "$volume"}}
}
EOF
    original=$(hash "$file")
    dc config -q
    marker=${work##*.}
    created=$(docker volume create --driver local --label "io.hopaxis.install=$marker" "$volume")
    [ "$created" = "$volume" ] || fail '未能新建独立数据卷。'
    check_volume
    dc create --no-recreate --no-build --pull never node
    cid=$(dc ps --all -q node)
    hex "$cid" || fail '请核实项目下只有一个新建的 Node 容器。'
    check_compose created
    cat "$work/token" >"$token"
    rm -f "$work/token"
    docker container start "$cid" >/dev/null
    running=$(dc ps -q node)
    [ "$running" = "$cid" ] || fail '未找到唯一运行的新建 Node 容器。'
    check_compose running
}
update_hint() {
    printf '项目 %s，服务 node，数据卷 %s，配置 %s。默认未授权更新。\n' "$project" "$volume" "$file"
    if [ "$version" = dev ]; then
        printf '%s\n' '开发版仅用于测试。换到支持更新中心的正式版后再授权。'
    else
        printf '%s\n' '如需授权更新，请确认心跳并备份。宿主机需要 systemd。' \
            '用干净的 root 终端进入已核验的同版正式 Linux 离线包目录。缺少宿主机程序时先运行 sh ./install.sh --offline .' \
            '先执行下方预检命令。' \
            "sh ./setup-updates.sh docker node --project $project --file $file" \
            '仅在维护窗口确认授权后，对预检命令追加 --apply。首次授权会重建节点，断开现有连接。'
    fi
}
managed() {
    [ -f "$1" ] && [ ! -L "$1" ] && [ -f "$config/.installed-${1##*/}" ] &&
        [ "$(hash "$1")" = "$(cat "$config/.installed-${1##*/}")" ] || fail '安装文件已更改或缺少校验记录。'
}
if [ "$mode" = native ] || [ "$mode" = docker ]; then
    if [ "$compose" = 1 ]; then
        if [ -e "$config" ] || [ -L "$config" ]; then private_config; fi
        compose_cli "$work" version >/dev/null || fail '需要系统安装的 Docker Compose 插件。'
    fi
    fresh
    deployment=$mode
    if [ "$compose" = 1 ]; then deployment="Docker Compose · $project/node"; fi
    printf '新机接入 %s · %s · %s · %s\n控制器公钥指纹 %s\n' "$deployment" "$version" "$id" "$controller" "$fingerprint" >&2
    printf '%s\n' '请用可信的控制器启动日志核对完整指纹，然后输入指纹末 8 位。' >&2
    suffix=$(printf '%s' "$fingerprint" | cut -c57-64)
    IFS= read -r check && [ "$check" = "$suffix" ] || fail '指纹未确认。'
else
    private_config
    [ -s "$config/node.env" ] && [ ! -L "$config/node.env" ] || fail '缺少现有 node.env，禁止重建身份。'
    [ -f "$config/enrollment-token" ] && [ ! -L "$config/enrollment-token" ] && [ ! -s "$config/enrollment-token" ] ||
        fail '请先核查并清空旧登记文件，保留 0600 的空文件。'
    stopped
    printf '保留原节点配置和私有数据，执行 %s %s。操作完成后启动 Node。\n' "$mode" "$version" >&2
    confirm "$mode $unit"
fi
if [ "$mode" = native ] && [ -e "/etc/systemd/system/$unit" ]; then stopped; fi
if [ "$mode" != retry ]; then install_release; fi
printf '%s\n' '3/3　检查程序版本、凭据和本机启动状态'
printf '%s\n' system >"$work/proxy"
if [ "$proxy" = 1 ]; then read_proxy; fi

if [ "$mode" = docker ]; then
    tag=ghcr.io/loong1996/hopaxis:${version#v}
    if [ "$version" = dev ]; then tag=hopaxis:dev; fi
    image=$(docker image inspect "$tag" --format '{{.Id}}')
    [ "$image" != "${image#sha256:}" ] && hex "${image#sha256:}" || fail 'Docker 镜像 ID 无效。'
    if [ "$compose" = 1 ]; then
        meta=$(docker image inspect --format '{{.Os}} {{.Config.User}} {{len .Config.Entrypoint}} {{index .Config.Entrypoint 0}} {{index .Config.Labels "org.opencontainers.image.source"}} {{index .Config.Labels "org.opencontainers.image.version"}}' "$image")
        [ "$meta" = "linux 65532:65532 1 /usr/local/bin/hopaxis https://github.com/Loong1996/HopAxis $version" ] ||
            fail 'Docker 镜像来源、版本或入口不匹配。'
        check_defaults image "$image"
    fi
    actual=$(docker run --pull never --rm --network none --read-only --cap-drop ALL --security-opt no-new-privileges "$image" version)
    [ "$actual" = "$version" ] || fail 'Docker 镜像版本不匹配。'
    if [ ! -d "$config" ]; then absent "$config"; install -d -m 0700 "$config"; fi
    private_config
    fresh
    read_token
    if [ "$compose" = 1 ]; then
        start_compose
    else
        secrets=$(mktemp -d "$config/docker-node.XXXXXXXX")
        token=$secrets/token
        install -m 0600 -o 65532 -g 65532 "$work/token" "$token"
        install -m 0400 -o 65532 -g 65532 "$work/proxy" "$secrets/proxy"
        rm -f "$work/token"
        cid=$(docker run --pull never -d --name hopaxis-node --restart unless-stopped --network host \
            --read-only --cap-drop ALL --security-opt no-new-privileges --mount type=volume,dst=/data \
            --mount "type=bind,src=$token,dst=/run/secrets/token,readonly" \
            --mount "type=bind,src=$secrets/proxy,dst=/run/secrets/proxy,readonly" \
            "$image" node --data /data --id "$id" --controller "$controller" --fingerprint "$fingerprint" \
            --token-file /run/secrets/token --proxy-file /run/secrets/proxy)
        hex "$cid" && [ "$(docker container inspect "$cid" --format '{{.State.Running}}')" = true ] ||
            fail '容器尚未运行，请检查本机日志。'
    fi
    printf '%s\n' '容器已运行。请等面板收到心跳后回车，清空令牌文件。退出也会清空。' >&2
    IFS= read -r answer
    if [ "$compose" = 1 ]; then
        : >"$token"
        update_hint
    fi
else
    private_config
    managed /usr/local/bin/hopaxis
    managed /etc/systemd/system/$unit
    if [ "$mode" != retry ]; then
        [ "$(/usr/local/bin/hopaxis version)" = "$version" ] || fail '实际版本与发布版本不符。'
    fi
    stopped
    if [ "$mode" = native ]; then
        fresh
        overrides=$(systemctl --system show "$unit" --property=DropInPaths --value)
        [ -z "$overrides" ] || fail '发现已有 systemd 覆盖项，请先人工核实。'
        read_token
        printf 'HOPAXIS_NODE_ID=%s\nHOPAXIS_CONTROLLER=%s\nHOPAXIS_FINGERPRINT=%s\n' \
            "$id" "$controller" "$fingerprint" >"$work/node.env"
        printf '%s\n' '[Service]' 'LoadCredential=manager-proxy:/etc/hopaxis/node-proxy' \
            'Environment=HOPAXIS_PROXY_FILE=%d/manager-proxy' >"$work/proxy.conf"
        fresh
        if [ ! -d "$drop" ]; then install -d -m 0755 "$drop"; fi
        install -m 0644 "$work/proxy.conf" "$drop/30-onboarding.conf"
        install -m 0600 "$work/node.env" "$config/node.env"
        install -m 0600 "$work/proxy" "$config/node-proxy"
        systemctl --system daemon-reload
    else
        if [ "$mode" = retry ]; then read_token; fi
        if [ "$proxy" = 1 ]; then
            [ -f "$drop/30-onboarding.conf" ] && [ ! -L "$config/node-proxy" ] ||
                fail '只有通过向导配置的节点可修改首次接入代理。'
            install -m 0600 "$work/proxy" "$config/node-proxy"
        fi
    fi
    stopped
    if [ "$mode" = native ] || [ "$mode" = retry ]; then
        token=$config/enrollment-token
        install -m 0600 "$work/token" "$token"
        rm -f "$work/token"
    fi
    if [ "$mode" = native ]; then systemctl --system enable "$unit"; fi
    systemctl --system start "$unit"
    systemctl --system is-active --quiet "$unit" || fail '服务尚未运行，请检查本机状态。'
    # Type=exec has already loaded a private copy via LoadCredential.
fi
printf '%s\n' '本机进程已启动。只有控制器收到本机的认证心跳才能确认在线，请在面板核对接入进度。'
