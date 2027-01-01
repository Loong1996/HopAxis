(
set +x +v +a
set -efu
umask 077
PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin
LC_ALL=C
export PATH LC_ALL
unset CDPATH ENV BASH_ENV HOPAXIS_SUMS_FILE HOPAXIS_INSTALL_TRACE HOPAXIS_CA_FILE HOPAXIS_PANEL_CA HOPAXIS_PANEL_ORIGIN
ha_signature= ha_release_key=
download_root=
pin_url=
other_arch_source=
host_strict=0
case ${HOPAXIS_MIRROR_ONLY:-} in
  0) ;;
  '') if [ -n "${HOPAXIS_MIRRORS:-}" ]; then host_strict=1; fi ;;
  *) host_strict=1 ;;
esac
#HA_PARAMS
die(){ printf '%s\n' "$*" >&2; exit 1; }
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
[ "$(uname -s)" = Linux ] || die '仅支持 Linux。'
[ "$(id -u)" = 0 ] || die '请先用 sudo -i 进入 root 终端，再粘贴本命令。'
case "$(uname -m)" in x86_64|amd64) arch=amd64;; aarch64|arm64) arch=arm64;; armv7l|armv7) arch=armv7;; *) die '仅支持 amd64、arm64、armv7。';; esac
case ",$archs," in
  *,"$arch",*) :;;
  *)
    [ -n "$other_arch_source" ] && [ -z "$offline" ] || die "此安装包没有已核验的 $arch 文件，请回面板准备对应架构。"
    # Change sources only for an uncovered architecture, never when a
    # selected mirror fails integrity checks or is temporarily unavailable.
    official=$other_arch_source
    download_root=
    export HOPAXIS_PANEL_ORIGIN= HOPAXIS_MIRRORS= HOPAXIS_MIRROR_ONLY=0
    ;;
esac
if [ "$host_strict" = 1 ] && [ "$HOPAXIS_MIRROR_ONLY" = 0 ]; then
  die '本机已禁止回源，请使用已核验的镜像或离线目录。'
fi
for t in mktemp awk flock wc od sed sleep sha256sum mkdir rm rmdir grep stat cp mv cut tr df date install tar gzip stty; do command -v "$t" >/dev/null || missing_tool "$t"; done
if [ "$deploy" = native ]; then
  [ -d /run/systemd/system ] && command -v systemctl >/dev/null || die '未运行 systemd。请改用 Docker 或选择已安装程序手动启动。'
  systemctl --system show --property=Version --value >/dev/null 2>&1 || die '无法连接系统服务管理器，请核对 systemd 和 root 权限。'
else
  command -v docker >/dev/null || missing_tool docker
  [ -S /var/run/docker.sock ] || die 'Docker 未启动。systemd 宿主机可执行 systemctl enable --now docker'
fi
clock=$(date +%s)
[ "$clock" -ge 1704067200 ] && [ "$clock" -le 4102444800 ] || die '系统时钟异常，请校时后再验证证书。'
[ "$clock" -ge "$((issued-86400))" ] || die '系统时间比面板早一天以上，请核对时间。'
df -Pk /tmp | awk -v need="$space" 'END {exit !($4+0 >= need)}' || die "请为 /tmp 预留至少 $space KiB。"
client=local
if [ -z "$offline" ]; then
  if command -v curl >/dev/null; then client=curl
  elif command -v wget >/dev/null && wget --version 2>/dev/null | grep -q 'GNU Wget' && command -v timeout >/dev/null; then client=wget
  else missing_tool 'curl 或 GNU wget'; fi
  if [ -n "$HOPAXIS_CA_FILE" ]; then
    [ -r "$HOPAXIS_CA_FILE" ] && [ -s "$HOPAXIS_CA_FILE" ] || die '请先通过可信渠道将下载站 CA 放在指定的绝对路径。'
  elif [ -z "$download_root" ] && [ ! -s /etc/ssl/certs/ca-certificates.crt ] && [ ! -s /etc/pki/tls/certs/ca-bundle.crt ] && [ ! -s /etc/ssl/ca-bundle.pem ] && [ ! -s /etc/ssl/cert.pem ]; then
    missing_tool ca-certificates
  fi
fi
work=$(mktemp -d /tmp/hopaxis-first.XXXXXXXX)
progress(){
  [ -n "$HOPAXIS_INSTALL_TRACE" ] || return 0
  phase=$1; shift
  if [ -n "${HOPAXIS_PANEL_CA:-}" ] && [ "$panel" = "$HOPAXIS_PANEL_ORIGIN" ]; then
    if [ "$client" = curl ]; then set -- --cacert "$HOPAXIS_PANEL_CA"; else set -- --ca-certificate="$HOPAXIS_PANEL_CA"; fi
  fi
  case "$client" in
    curl) curl -q -fsS "$@" --proto '=https' --max-redirs 0 --max-time 2 --data-binary "$HOPAXIS_INSTALL_TRACE $phase" "$panel/api/v2/installation-stage" -o /dev/null;;
    wget) timeout 3 wget --no-config --no-netrc --no-hsts --output-file=/dev/null "$@" -q --max-redirect=0 --timeout=2 -t 1 --post-data="$HOPAXIS_INSTALL_TRACE $phase" "$panel/api/v2/installation-stage" -O /dev/null;;
  esac >/dev/null 2>&1 || :
}
cleanup(){
  rc=$?
  [ "$rc" = 0 ] || progress failed
  for part in SHA256SUMS join-node.sh partial controller-ca.pem signed.key signed.sig signed.pub; do
    if [ -f "$work/$part" ]; then rm "$work/$part"; fi
  done
  rmdir "$work" 2>/dev/null || :
}
trap cleanup EXIT
trap 'exit 1' INT TERM HUP
cd "$work"
if [ -n "$download_root" ]; then
  printf '%s\n' "$download_root" >controller-ca.pem
  export HOPAXIS_PANEL_CA="$work/controller-ca.pem"
fi
get(){
  ca=$HOPAXIS_CA_FILE
  if [ -n "${HOPAXIS_PANEL_CA:-}" ]; then
    case "$1" in "$HOPAXIS_PANEL_ORIGIN"/*) ca=$HOPAXIS_PANEL_CA;; esac
  fi
  case "$client" in
    curl)
      set -- "$1" "$2"
      if [ -n "$ca" ]; then set -- "$@" --cacert "$ca"; fi
      url=$1; max=$2; shift 2
      curl -q -fsSL --globoff --proto '=https' --proto-redir '=https' --max-redirs "$max" --connect-timeout 6 --max-time 45 --max-filesize 4194304 "$@" "$url" -o partial;;
    wget)
      url=$1; max=$2; shift 2
      if [ -n "$ca" ]; then set -- --ca-certificate="$ca"; fi
      # Under timeout, GNU Wget can treat its process group as background
      # and create wget-log files that prevent cleanup of the private directory.
      (ulimit -f 8192; timeout 48 wget --no-config --no-netrc --no-hsts --append-output=/dev/stderr -nv --https-only --max-redirect="$max" --timeout=12 --tries=1 "$@" "$url" -O partial);;
  esac
}
fetch(){
  file=$1; expected=$2
  if [ -n "$offline" ]; then
    [ -f "$offline/$file" ] && [ ! -L "$offline/$file" ] || die "离线包缺少 $file，请使用包含接入脚本的新版本。"
    cp "$offline/$file" partial
    printf '%s  partial\n' "$expected" | sha256sum -c - >/dev/null || die "离线 $file 摘要不符。"
    mv partial "$file"; return
  fi
  saved=$IFS; IFS=,; set -- $HOPAXIS_MIRRORS; IFS=$saved
  if [ "$HOPAXIS_MIRROR_ONLY" = 0 ]; then set -- "$@" "$official"; fi
  for root in "$@"; do
    max=0
    if [ -n "$official" ] && [ "$root" = "$official" ]; then max=10; fi
    for try in 1 2; do
      printf '下载 %s · %s · 第 %s 次\n' "$file" "$root" "$try" >&2
      : >partial
      if get "$root/$HOPAXIS_VERSION/$file" "$max" && [ -s partial ]; then
        if printf '%s  partial\n' "$expected" | sha256sum -c - >/dev/null 2>&1; then mv partial "$file"; return; fi
        printf '%s 摘要不符，弃用该来源的文件。\n' "$file" >&2
        break
      fi
    done
  done
  die "没有取得可信 $file，请检查可达性、证书、版本和清单摘要。"
}
progress download
if [ -n "$pin_url" ]; then
  [ "$HOPAXIS_MIRROR_ONLY" = 0 ] && [ -n "$official" ] && [ -z "$HOPAXIS_MIRRORS$offline$HOPAXIS_SUMS_SHA256" ] ||
    die '下载策略与官方清单来源不匹配。'
  printf '正在获取 %s 的官方清单摘要\n' "$HOPAXIS_VERSION" >&2
  get "$pin_url" 0 || die '无法取得同版发布摘要，请核对网络或使用面板缓存。'
  HOPAXIS_SUMS_SHA256=$(awk 'NR!=1 || length($0)!=64 || $0~/[^0-9a-f]/{exit 1} {print} END{if(NR!=1)exit 1}' partial) ||
    die '官方清单摘要格式无效。'
  export HOPAXIS_SUMS_SHA256
fi
fetch SHA256SUMS "$HOPAXIS_SUMS_SHA256"
progress verify
if [ -n "$ha_release_key${HOPAXIS_RELEASE_KEY:-}" ]; then
  command -v openssl >/dev/null || missing_tool openssl
  if [ -n "$ha_release_key" ] && [ -n "${HOPAXIS_RELEASE_KEY:-}" ] && [ "$ha_release_key" != "$HOPAXIS_RELEASE_KEY" ]; then
    die '管理面板和本机要求的发布签名公钥不一致。'
  fi
  key=${ha_release_key:-$HOPAXIS_RELEASE_KEY}
  if [ -z "$ha_signature" ]; then
    if [ -n "$offline" ]; then
      [ -f "$offline/SHA256SUMS.sig" ] && [ ! -L "$offline/SHA256SUMS.sig" ] &&
        [ "$(wc -c <"$offline/SHA256SUMS.sig")" -le 128 ] || die '离线包缺少有效的 SHA256SUMS.sig。'
      ha_signature=$(cat "$offline/SHA256SUMS.sig")
    else
      saved=$IFS; IFS=,; set -- $HOPAXIS_MIRRORS; IFS=$saved
      if [ "$HOPAXIS_MIRROR_ONLY" = 0 ]; then set -- "$@" "$official"; fi
      for root in "$@"; do
        if get "$root/$HOPAXIS_VERSION/SHA256SUMS.sig" 0 && [ "$(wc -c <partial)" -le 128 ]; then
          ha_signature=$(cat partial)
          break
        fi
      done
    fi
  fi
  # RFC 8410 Ed25519 SubjectPublicKeyInfo header followed by the 32-byte public key.
  printf '%s' "$key" | openssl base64 -d -A > signed.pub
  printf '%s' "$ha_signature" | openssl base64 -d -A > signed.sig
  [ "$(wc -c < signed.pub)" -eq 32 ] && [ "$(wc -c < signed.sig)" -eq 64 ] &&
    [ "$(openssl base64 -A <signed.pub)" = "$key" ] && [ "$(openssl base64 -A <signed.sig)" = "$ha_signature" ] ||
    die '签名或公钥不是有效的 Ed25519 Base64。'
  { printf '\060\052\060\005\006\003\053\145\160\003\041\000'; cat signed.pub; } >signed.key
  openssl pkeyutl -verify -rawin -pubin -inkey signed.key -keyform DER -sigfile signed.sig -in SHA256SUMS >/dev/null ||
    die 'SHA256SUMS 签名校验失败，未启动安装器。'
fi
sum=$(awk '{sub(/\r$/,"");sub(/^\*/,"",$2);sub(/^\.\//,"",$2)} $2=="join-node.sh"{if(++n>1||NF!=2||length($1)!=64||$1~/[^0-9a-fA-F]/)exit 1;print tolower($1)}END{if(n!=1)exit 1}' SHA256SUMS) || die '受信清单缺少唯一的 join-node.sh，请在面板准备支持一键接入的版本。'
fetch join-node.sh "$sum"
printf '接入脚本已校验 · %s · %s\n' "$HOPAXIS_VERSION" "$arch"
export HOPAXIS_SUMS_FILE="$work/SHA256SUMS"
#HA_JOIN
)
