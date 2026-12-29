#!/bin/sh
# Install the Docker image matching the Docker daemon (including remote contexts).
set -eu
umask 077
LC_ALL=C
export LC_ALL
fail() { printf '%s\n' "$*" >&2; exit 1; }
offline=
case "$#" in
    0) ;;
    1) case "$1" in
        -h|--help)
            printf '%s\n' 'Usage: sh load-image.sh [--offline DIRECTORY]' \
                'Use HOPAXIS_VERSION, HOPAXIS_MIRRORS, HOPAXIS_MIRROR_ONLY, HOPAXIS_SUMS_FILE or HOPAXIS_SUMS_SHA256.'
            exit 0 ;;
        *) fail 'Usage: sh load-image.sh [--offline DIRECTORY]' ;;
    esac ;;
    2) [ "$1" = --offline ] && [ -d "$2" ] || fail 'Expected --offline and a trusted directory.'
       offline=$(CDPATH= cd -P -- "$2" && pwd -P) ;;
    *) fail 'Usage: sh load-image.sh [--offline DIRECTORY]' ;;
esac

# Shared download policy. Keep these standalone release scripts in sync.
version=${HOPAXIS_VERSION:-v2.1.0}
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

case "$(docker info --format '{{.Architecture}}')" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    armv7l|armv7) arch=armv7 ;;
    *) echo 'Unsupported Docker architecture' >&2; exit 1 ;;
esac
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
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

name="hopaxis-docker-linux-$arch.tar.gz"
checked "$name" 1073741824
docker load -i "$work/$name"
tag="ghcr.io/loong1996/hopaxis:${version#v}"
if [ "$version" = dev ]; then tag=hopaxis:dev; fi
docker image inspect "$tag" --format '{{.Os}}/{{.Architecture}} {{.Id}}'
