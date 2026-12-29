#!/bin/sh
# Install HopAxis files only. Start each role explicitly after reviewing its configuration.
set -eu
umask 077
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH
version=${HOPAXIS_VERSION:-v2.0.0}
roles=
offline=
upgrade=0
drivers=0
fail() { printf '%s\n' "$*" >&2; exit 1; }
while [ "$#" -gt 0 ]; do
    case "$1" in
        controller|node|both) [ -z "$roles" ] || fail 'Specify one role or both.'; roles=$1 ;;
        --drivers) drivers=1 ;;
        --upgrade) upgrade=1 ;;
        --offline) [ "$#" -gt 1 ] && [ -d "$2" ] || fail 'Expected a trusted release directory.'; offline=$(cd "$2" && pwd -P); shift ;;
        --help|-h)
            printf '%s\n' 'Usage: sudo sh install.sh [controller|node|both] [--drivers] [--upgrade] [--offline DIRECTORY]' \
               'Default: install only /usr/local/bin/hopaxis. No services are started or stopped.'; exit 0 ;;
        *) fail "Unknown argument: $1" ;;
    esac
    shift
done
[ "$(uname -s)" = Linux ] && [ "$(id -u)" = 0 ] || fail 'Run this installer as root on Linux.'
case "$version" in ''|*[!v0-9.]*) fail 'Invalid version.' ;; esac
printf '%s\n' "$version" | grep -Eq '^v2\.[0-9]+\.[0-9]+$' || fail 'Expected HOPAXIS_VERSION=v2.x.y.'
case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    arm64|aarch64) arch=arm64 ;;
    armv7l) arch=armv7 ;;
    *) fail 'Linux amd64, arm64 and armv7 are supported.' ;;
esac
if [ -n "$roles" ]; then
    command -v systemctl >/dev/null || fail 'Install only the binary on systems without systemd.'
    revision=$(systemctl --version | awk 'NR==1 {print $2}')
    [ "$revision" -ge 247 ] || fail 'These units require systemd 247 or newer.'
fi
base=https://github.com/Loong1996/HopAxis/releases/download/$version
binary=hopaxis-linux-$arch
work=$(mktemp -d /tmp/hopaxis-install.XXXXXXXX)
staged=
trap 'rm -rf "$work"; if [ -n "$staged" ]; then rm -f "$staged"; fi' EXIT
trap 'exit 1' HUP INT TERM

fetch() {
    if [ -n "$offline" ]; then
        cp "$offline/$1" "$work/$1"
    else
        curl -q -fsSL --proto '=https' --proto-redir '=https' --retry 3 --connect-timeout 15 \
            --max-time 300 --max-filesize 67108864 -o "$work/$1" "$base/$1"
    fi
}
hash() { sha256sum < "$1" | awk '{print $1}'; }
checked() {
    expected=$(awk -v n="$1" 'NF==2 && ($2==n || $2=="*"n || $2=="./"n || $2=="*./"n) {count++; h=$1} END{if(count!=1) exit 1; print h}' "$work/SHA256SUMS") || fail "Missing or duplicate checksum for $1"
    fetch "$1"
    [ -n "$expected" ] && [ "$expected" = "$(hash "$work/$1")" ] || fail "Checksum verification failed for $1"
}
fetch SHA256SUMS
checked "$binary"
mv "$work/$binary" "$work/hopaxis"
case "$roles" in
    both) roles='controller node' ;;
esac
for role in $roles; do checked "hopaxis-$role.service"; done
if [ "$drivers" = 1 ]; then
    if [ -n "$offline" ]; then
        mkdir -p "$work/drivers/$arch"
        for file in realm gost LICENSE.realm LICENSE.gost; do
            checked "drivers/$arch/$file"
            mv "$work/drivers/$arch/$file" "$work/$file"
        done
    else
        checked fetch-drivers.sh
        sh "$work/fetch-drivers.sh" "$arch" "$work"
    fi
fi

# Validate the entire update before replacing any file. A local edit must
# never be silently overwritten, even when --upgrade is explicitly supplied.
config=/etc/hopaxis
[ ! -L "$config" ] || fail "$config is a symlink."
if [ ! -d "$config" ]; then install -d -m 0700 "$config"; fi
[ "$(stat -c '%u:%a' "$config")" = 0:700 ] || fail "$config must be root-owned, mode 0700."
mkdir "$work/checks"
change=0
component() {
    src=$1
    target=$2/$1
    record=$config/.installed-$1
    if [ "$stage" = check ]; then
        [ ! -L "$2" ] && [ ! -L "$target" ] && [ ! -L "$record" ] || fail "Refusing symlink $target or its installation metadata."
        digest=$(hash "$work/$src")
        [ "${#digest}" -eq 64 ] || fail "Cannot checksum $src"
        if [ -e "$target" ]; then
            [ -f "$target" ] && [ -f "$record" ] && [ "$(hash "$target")" = "$(cat "$record")" ] || fail "Unmanaged or edited file $target. Review before installing."
            if [ "$(cat "$record")" = "$digest" ]; then return; fi
            [ "$upgrade" = 1 ] || fail "$target differs from this release. Stop both HopAxis roles and use --upgrade."
            change=1
        fi
        printf '%s\n' "$digest" >"$work/checks/$src"
    elif [ -e "$work/checks/$src" ]; then
        if [ ! -d "$2" ]; then install -d -m 0755 "$2"; fi
        staged=$(mktemp "$2/.hopaxis-XXXXXXXX")
        install -m "$3" "$work/$src" "$staged"
        mv -f "$staged" "$target"
        staged=$(mktemp "$config/.record-XXXXXXXX")
        install -m 0600 "$work/checks/$src" "$staged"
        mv -f "$staged" "$record"
        staged=
        printf 'Installed %s\n' "$target"
    fi
}
components() {
    component hopaxis /usr/local/bin 0755
    for role in $roles; do component "hopaxis-$role.service" /etc/systemd/system 0644; done
    if [ "$drivers" = 1 ]; then
        for file in realm gost; do
            component "$file" /usr/local/lib/hopaxis 0755
            component "LICENSE.$file" /usr/local/lib/hopaxis 0644
        done
    fi
}
stage=check
components
if [ "$change" = 1 ]; then
    for proc in /proc/[0-9]*/exe; do
        if [ "$proc" -ef /usr/local/bin/hopaxis ]; then fail 'Stop the running HopAxis processes before upgrading.'; fi
    done
    if [ -d /run/systemd/system ]; then
        for unit in hopaxis-controller.service hopaxis-node.service; do
            state=$(systemctl show "$unit" --property=ActiveState --value)
            case "$state" in inactive|failed) ;; *) fail "Stop $unit before upgrading." ;; esac
        done
    fi
fi
stage=install
components
if [ -n "$roles" ] && [ -d /run/systemd/system ]; then systemctl daemon-reload; fi
printf 'HopAxis %s (%s). No service started. See https://github.com/Loong1996/HopAxis/blob/%s/docs/linux.md\n' "$version" "$arch" "$version"
