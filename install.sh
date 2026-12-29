#!/bin/sh
# Install HopAxis files only. Start each role explicitly after reviewing its configuration.
set -eu
umask 077
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH
# Verify this script independently before running it as root. See docs/china-install.md.
LC_ALL=C
export LC_ALL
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
        --offline) [ "$#" -gt 1 ] && [ -d "$2" ] || fail 'Expected a trusted release directory.'; offline=$(CDPATH= cd -P -- "$2" && pwd -P); shift ;;
        --help|-h)
            printf '%s\n' 'Usage: sudo sh install.sh [controller|node|both] [--drivers] [--upgrade] [--offline DIRECTORY]' \
               'Use trusted --offline files or HOPAXIS_MIRRORS=https://host/path,... with' \
               'HOPAXIS_SUMS_FILE or HOPAXIS_SUMS_SHA256. Set HOPAXIS_MIRROR_ONLY=1 to prohibit fallback.' \
               'Default: install only /usr/local/bin/hopaxis. No services are started or stopped.'; exit 0 ;;
        *) fail "Unknown argument: $1" ;;
    esac
    shift
done
[ "$(uname -s)" = Linux ] && [ "$(id -u)" = 0 ] || fail 'Run this installer as root on Linux.'
# Shared download policy. Keep these standalone release scripts in sync.
version=${HOPAXIS_VERSION:-v2.0.0}
mirror_only=${HOPAXIS_MIRROR_ONLY:-0}
if [ "$version" = dev ]; then
    [ -n "$offline" ] || [ "$mirror_only" = 1 ] || fail 'Use --offline or a pinned mirror in mirror-only mode for a dev build.'
else
    case "$version" in *[!v0-9.]*) fail 'Invalid HOPAXIS_VERSION.' ;; esac
    printf '%s\n' "$version" | grep -Eq '^v2\.[0-9]+\.[0-9]+$' || fail 'Expected HOPAXIS_VERSION=v2.x.y.'
fi
mirrors=
redirects=10
if [ -z "$offline" ]; then
    case "$mirror_only" in
        0) ;;
        1) redirects=0 ;;
        *) fail 'Expected HOPAXIS_MIRROR_ONLY=0 or 1.' ;;
    esac
    if [ -n "${HOPAXIS_MIRRORS:-}" ]; then
        mirrors=$(printf '%s\n' "$HOPAXIS_MIRRORS" | awk -F, -v strict="$mirror_only" '
            NR != 1 {exit 1}
            {
                for (i=1; i<=NF; i++) {
                    gsub(/^[ \t]+|[ \t]+$/, "", $i)
                    if ($i !~ /^https:\/\/([a-zA-Z0-9_.-]+|\[[a-fA-F0-9:]+\])(:[0-9]+)?(\/[a-zA-Z0-9_.~\/-]*)?$/) exit 1
                    host=tolower(substr($i, 9))
                    sub(/[:\/].*$/, "", host)
                    sub(/[.]+$/, "", host)
                    if (strict && host ~ /(^|[.])(github[.]com|githubusercontent[.]com|ghcr[.]io)$/) exit 1
                    sub(/\/+$/, "", $i)
                    print $i
                }
            }') || fail 'Invalid HOPAXIS_MIRRORS. Use comma-separated HTTPS mirror roots.'
    fi
    [ "$mirror_only" = 0 ] || [ -n "$mirrors" ] || fail 'Set HOPAXIS_MIRRORS or use --offline.'
fi

hash() (
    if command -v sha256sum >/dev/null 2>&1; then
        line=$(sha256sum <"$1") || exit 1
    else
        line=$(shasum -a 256 <"$1") || exit 1
    fi
    printf '%s\n' "${line%% *}"
)
# $1 mirror path, $2 official URL, $3 expected digest, $4 output, $5 byte limit,
# $6 optional alternate mirror path for cached upstream driver archives.
# Only the official endpoint can supply a manifest without a pinned digest.
download() (
    set -f
    urls=
    if [ -n "$3" ]; then
        for root in $mirrors; do
            urls="$urls $root/$1"
            if [ -n "${6:-}" ]; then urls="$urls $root/$6"; fi
        done
    fi
    if [ "$mirror_only" = 0 ]; then urls="$urls $2"; fi
    for url in $urls; do
        rm -f "$4" || exit 1
        if curl -q -fsSL --globoff --proto '=https' --proto-redir '=https' \
            --max-redirs "$redirects" --retry 3 --retry-connrefused --connect-timeout 15 \
            --max-time 300 --max-filesize "$5" -o "$4" "$url" && [ -s "$4" ]; then
            if [ -z "$3" ] || [ "$(hash "$4")" = "$3" ]; then exit 0; fi
            printf 'SHA-256 mismatch: %s\n' "$url" >&2
        fi
    done
    rm -f "$4"
    printf 'No verified download for %s\n' "$1" >&2
    exit 1
)
# End shared download policy.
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
binary=hopaxis-linux-$arch
work=$(mktemp -d /tmp/hopaxis-install.XXXXXXXX)
staged=
trap 'rm -rf "$work"; if [ -n "$staged" ]; then rm -f "$staged"; fi' EXIT
trap 'exit 1' HUP INT TERM

# Shared release verification for install.sh and load-image.sh.
base=https://github.com/Loong1996/HopAxis/releases/download/$version
sums=$work/SHA256SUMS
pin=${HOPAXIS_SUMS_SHA256:-}
if [ -n "$pin" ]; then
    case "$pin" in *[!a-fA-F0-9]*) fail 'Invalid HOPAXIS_SUMS_SHA256.' ;; esac
    [ "${#pin}" = 64 ] || fail 'Expected a 64-digit HOPAXIS_SUMS_SHA256.'
    pin=$(printf '%s' "$pin" | tr A-F a-f)
fi
if [ -n "${HOPAXIS_SUMS_FILE:-}" ]; then
    [ -f "$HOPAXIS_SUMS_FILE" ] || fail 'HOPAXIS_SUMS_FILE must be a trusted local file.'
    cat <"$HOPAXIS_SUMS_FILE" >"$sums"
elif [ -n "$offline" ]; then
    cp "$offline/SHA256SUMS" "$sums"
else
    [ "$mirror_only" = 0 ] || [ -n "$pin" ] || fail 'Mirror-only mode requires HOPAXIS_SUMS_SHA256 or HOPAXIS_SUMS_FILE.'
    download "$version/SHA256SUMS" "$base/SHA256SUMS" "$pin" "$sums" 4194304
fi
[ -z "$pin" ] || [ "$(hash "$sums")" = "$pin" ] || fail 'SHA256SUMS digest mismatch.'

checksum() {
    awk -v n="$1" '
        {sub(/\r$/, ""); sub(/^\*/, "", $2); sub(/^\.\//, "", $2)}
        $2 == n {
            if (++count > 1 || NF != 2 || length($1) != 64 || $1 ~ /[^a-fA-F0-9]/) exit 1
            print tolower($1)
        }
    ' "$sums" || fail "Invalid or duplicate checksum for $1"
}
checked() {
    expected=$(checksum "$1") || exit 1
    [ -n "$expected" ] || fail "Missing checksum for $1"
    if [ -n "$offline" ]; then
        cp "$offline/$1" "$work/$1" || fail "Cannot copy $1"
        [ -s "$work/$1" ] && [ "$(hash "$work/$1")" = "$expected" ] || fail "Checksum verification failed for $1"
    else
        download "$version/$1" "$base/$1" "$expected" "$work/$1" "${2:-67108864}"
    fi
}
# End shared release verification.
checked "$binary"
mv "$work/$binary" "$work/hopaxis"
case "$roles" in
    both) roles='controller node' ;;
esac
for role in $roles; do checked "hopaxis-$role.service"; done
if [ "$drivers" = 1 ]; then
    bundle=hopaxis-offline-linux.tar.gz
    if [ "$version" = dev ]; then bundle=hopaxis-dev-linux.tar.gz; fi
    realm_sum=$(checksum "drivers/$arch/realm")
    bundle_sum=$(checksum "$bundle")
    if [ -n "$realm_sum" ]; then
        # Extracted offline tree, or a mirror with a separately trusted file list.
        mkdir -p "$work/drivers/$arch"
        for file in realm gost LICENSE.realm LICENSE.gost; do
            checked "drivers/$arch/$file"
            mv "$work/drivers/$arch/$file" "$work/$file"
        done
    elif { [ -n "$offline" ] || [ -n "$mirrors" ]; } && [ -n "$bundle_sum" ] && checked "$bundle" 536870912; then
        # Original v2 releases list the complete offline archive, not its members.
        for file in realm gost LICENSE.realm LICENSE.gost; do
            tar -xzOf "$work/$bundle" "hopaxis/drivers/$arch/$file" >"$work/$file"
            [ -s "$work/$file" ] || fail "Empty driver file $file"
        done
    else
        [ -z "$offline" ] || fail 'No verified offline drivers found.'
        checked fetch-drivers.sh
        if [ "$mirror_only" = 1 ]; then
            # Older releases have a direct-only helper. Never launch it in this mode.
            grep -Fq -e '--mirror-only' "$work/fetch-drivers.sh" ||
                fail 'Legacy driver helper. Mirror hopaxis-offline-linux.tar.gz for this release.'
            sh "$work/fetch-drivers.sh" "$arch" "$work" --mirror-only
        else
            sh "$work/fetch-drivers.sh" "$arch" "$work"
        fi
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
