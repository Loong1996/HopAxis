package sshinstall

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

type Environment struct {
	Arch     string `json:"architecture"`
	FreeKiB  int64  `json:"free_kib"`
	Systemd  bool   `json:"systemd"`
	Docker   bool   `json:"docker"`
	Compose  bool   `json:"compose"`
	Resume   bool   `json:"resume"`
	Existing string `json:"existing,omitempty"`
}

// Probe does not change service state, install OS dependencies or read secret
// files. The journal contains the public request; the digest binds retries
// to the exact same mode, host ID, controller and release.
const probe = `set -eu
[ "$(id -u)" = 0 ] && [ "$(uname -s)" = Linux ] || { echo root; exit; }
case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    arm64|aarch64) arch=arm64 ;;
    armv7|armv7l) arch=armv7 ;;
    *) echo architecture; exit ;;
esac
for tool in awk flock mktemp sha256sum wc od sed sleep mkdir rm rmdir cp mv grep stat cut tr df date install tar gzip stty head; do
    command -v "$tool" >/dev/null 2>&1 || { echo tools; exit; }
done
sys=0 docker=0 compose=0
if [ -d /run/systemd/system ] && command -v systemctl >/dev/null &&
   systemctl --system show --property=Version --value >/dev/null 2>&1 &&
   [ "$(systemctl --version | awk 'NR==1 {print $2}')" -ge 247 ]; then sys=1; fi
export DOCKER_HOST=unix:///var/run/docker.sock
DOCKER_CONFIG=$(mktemp -d /tmp/hopaxis-check.XXXXXXXX)
export DOCKER_CONFIG
trap 'rm -rf -- "$DOCKER_CONFIG"' EXIT
trap 'exit 1' HUP TERM INT
if [ -S /var/run/docker.sock ] && command -v docker >/dev/null && docker version >/dev/null 2>&1; then
    docker=1
    if docker compose version >/dev/null 2>&1; then compose=1; fi
fi
journal=/etc/hopaxis/.node-install
request=new manifest=none
if [ -e "$journal" ] || [ -L "$journal" ]; then
    [ ! -L "$journal" ] && [ -d "$journal" ] && [ "$(stat -c '%u:%a' "$journal")" = 0:700 ] &&
        [ ! -e "$journal/online" ] && [ -f "$journal/request" ] && [ ! -L "$journal/request" ] &&
        [ -f "$journal/manifest" ] && [ ! -L "$journal/manifest" ] ||
        { echo existing; exit; }
    request=$(sha256sum "$journal/request" | cut -d' ' -f1)
    manifest=$(head -c 65 "$journal/manifest")
else
    for path in /etc/hopaxis/node.env /etc/hopaxis/node-proxy /etc/hopaxis/enrollment-token /etc/hopaxis/node.token \
        /var/lib/hopaxis/node /var/lib/private/hopaxis/node /etc/hopaxis/compose-node /etc/hopaxis/docker-node.* \
        /etc/systemd/system/hopaxis-node.service.d /lib/systemd/system/hopaxis-node.service \
        /run/systemd/system/hopaxis-node.service /usr/lib/systemd/system/hopaxis-node.service; do
        if [ -e "$path" ] || [ -L "$path" ]; then echo existing; exit; fi
    done
    if [ "$docker" = 1 ]; then
        container=$(docker container ls --all --quiet --filter 'name=^/hopaxis-node$')
        volume=$(docker volume ls --quiet --filter 'name=^hopaxis-node-data$')
        if [ -n "$container$volume" ]; then echo existing; exit; fi
    fi
    for name in /usr/local/bin/hopaxis /etc/systemd/system/hopaxis-node.service; do
        if [ -e "$name" ] || [ -L "$name" ]; then
            record="/etc/hopaxis/.installed-${name##*/}"
            [ -f "$name" ] && [ ! -L "$name" ] && [ -f "$record" ] && [ ! -L "$record" ] &&
                [ "$(sha256sum "$name" | cut -d' ' -f1)" = "$(head -c 65 "$record")" ] ||
                { echo existing; exit; }
            request=partial
        fi
    done
fi
printf 'HOPAXIS_PROBE %s %s %s %s %s %s %s %s\n' "$arch" "$(df -Pk /tmp | awk 'END{print $4}')" \
    "$sys" "$docker" "$compose" "$(date +%s)" "$request" "$manifest"
`

func (c *Connection) Probe(in Install) (Environment, error) {
	var v Environment
	if err := in.validate(); err != nil {
		return v, err
	}
	answer, e := c.probe(probe)
	if e != nil {
		return v, e
	}
	switch answer {
	case "architecture":
		return v, errors.New("仅支持 amd64、arm64、armv7")
	case "root":
		return v, errors.New("需要 Linux 和 root 或 sudo -n 授权")
	case "existing":
		return v, errors.New("已有节点、配置或数据卷，禁止覆盖。请通过节点维护或原机恢复")
	case "tools":
		return v, errors.New("远端缺少 Linux 工具，请从系统源安装 coreutils、util-linux、awk、tar 和 gzip")
	}
	f := strings.Fields(answer)
	if len(f) != 9 || f[0] != "HOPAXIS_PROBE" || (f[1] != "amd64" && f[1] != "arm64" && f[1] != "armv7") {
		return v, errProtocol
	}
	v.Arch = f[1]
	v.FreeKiB, e = strconv.ParseInt(f[2], 10, 64)
	if e != nil || v.FreeKiB < in.reserve() {
		return v, errors.New("远端 /tmp 空间不足，需同时容纳经校验的安装包和安装临时文件")
	}
	v.Systemd = f[3] == "1"
	v.Docker = f[4] == "1"
	v.Compose = f[5] == "1"
	clock, e := strconv.ParseInt(f[6], 10, 64)
	if now := time.Now().Unix(); e != nil || clock < now-300 || clock > now+300 {
		return v, errors.New("远端与控制器时钟相差超过五分钟，请校时后重试")
	}
	switch {
	case in.Mode == "native" && !v.Systemd:
		return v, errors.New("需要正在运行的 systemd 247 或更高版本，可改用 Docker")
	case in.Mode != "native" && !v.Docker:
		return v, errors.New("需要本机 Docker Engine 及标准套接字，请安装或改用原生")
	case in.Mode == "compose" && !v.Compose:
		return v, errors.New("需要 Docker Compose 插件，请安装或选择独立 Docker")
	}
	if f[7] == "partial" {
		v.Existing = "partial"
	}
	if f[7] != "new" && f[7] != "partial" {
		if f[7] != in.journal(v.Arch) || f[8] != in.Digest {
			return v, errors.New("已有未完成的安装，须使用相同 ID、版本、清单、管理地址和部署方式继续")
		}
		v.Resume = true
		v.Existing = "resume"
	}
	return v, nil
}
