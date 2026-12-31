#!/bin/sh
# Real controller and two or three Node processes. No DNS, ports, or volumes on the host.
set -eu
case "$#:${1-}" in
    0:|1:--rotation) ;;
    *) echo "usage: $0 [--rotation]" >&2; exit 2 ;;
esac
cd "$(dirname "$0")/.."
case "$(docker context inspect --format '{{.Endpoints.docker.Host}}')" in
    unix://*) ;;
    *) echo 'Use a local Docker engine.' >&2; exit 1 ;;
esac
image=$(docker image inspect alpine:3.24 --format '{{.Id}}')
case "$(docker image inspect "$image" --format '{{.Os}}/{{.Architecture}}')" in
    linux/amd64) export GOARCH=amd64 ;;
    linux/arm64) export GOARCH=arm64 ;;
    linux/arm) export GOARCH=arm GOARM=7 ;;
    *) echo 'Unsupported test platform.' >&2; exit 1 ;;
esac
export CGO_ENABLED=0 GOOS=linux GOPROXY=off GONOPROXY=none
mkdir -p bin
root=$(mktemp -d "$PWD/bin/ix-check.XXXXXXXX")
trap 'rm -rf "$root"' EXIT
trap 'exit 1' INT TERM HUP
mkdir -m 755 "$root/qa"
go build -p 2 -mod=readonly -trimpath -o "$root/qa/runner" ./scripts/testdata/ix-sources
go build -p 2 -mod=readonly -trimpath -o "$root/qa/hopaxis" ./cmd/hopaxis
chmod 755 "$root/qa/"*
docker run --rm --pull=never --network none --read-only --cap-drop ALL \
    --security-opt no-new-privileges --user 65534:65534 --dns 127.0.0.1 \
    --tmpfs /tmp:rw,nosuid,nodev,noexec,size=192m,mode=1777 \
    --mount "type=bind,src=$root/qa,dst=/qa,readonly" \
    --env HOPAXIS_IX_ISOLATED=1 --env GOMAXPROCS=3 --entrypoint /bin/sh "$image" -ec '
    test -z "$(ip route show)"
    test -z "$(ip -6 route show default)"
    test -z "$(ls -A /tmp)"
    test "$(cat /proc/sys/net/ipv4/ip_unprivileged_port_start)" -le 53
    grep -q "^nameserver 127[.]0[.]0[.]1$" /etc/resolv.conf
    exec timeout 200 /qa/runner "$@"
' sh "$@"
