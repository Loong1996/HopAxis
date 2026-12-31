#!/bin/sh
# Only a disposable, networkless Linux guest and the local Go module cache.
set -eu
case "${1:-}" in
    -h|--help) echo "usage: sh scripts/test_native_soak.sh [10..86400 seconds, default 1200]"; exit 0 ;;
esac
duration=${1:-1200}
case "$duration" in *[!0-9]*|0*) echo "invalid duration" >&2; exit 2;; esac
[ "$duration" -ge 10 ] && [ "$duration" -le 86400 ] || exit 2
case "${DOCKER_HOST:-$(docker context inspect "$(docker context show)" --format '{{.Endpoints.docker.Host}}')}" in
    unix://*) ;;
    *) echo "local Docker socket required" >&2; exit 1 ;;
esac
cd "$(dirname "$0")/.."
image=$(docker image inspect alpine:3.24 --format '{{.Id}}')
arch=$(docker version --format '{{.Server.Arch}}')
dir=$(mktemp -d)
name=hopaxis-native-$(basename "$dir"|tr -cd 'a-zA-Z0-9')
cleanup(){
    docker rm -f "$name" >/dev/null 2>&1 || :
    rm -rf "$dir"
}
trap cleanup EXIT
trap 'exit 1' INT HUP TERM
GOOS=linux GOARCH="$arch" CGO_ENABLED=0 GOPROXY=off GONOPROXY=none GOVCS='*:off' go test -trimpath -mod=readonly -p 2 -c -o "$dir/soak" ./internal/driver
chmod 0555 "$dir/soak"
docker run --pull=never --rm --name "$name" --network none --read-only --cap-drop ALL \
    --security-opt no-new-privileges --user 65532:65532 --memory 768m --cpus 4 --pids-limit 128 \
    --ulimit nofile=32768:32768 --tmpfs /tmp:rw,nosuid,noexec,nodev,size=64m,mode=1777 \
    --mount "type=bind,src=$dir/soak,dst=/soak,readonly" -e GOMAXPROCS=2 -e HOPAXIS_NATIVE_SOAK="$duration" \
    "$image" /soak -test.run '^TestNativeSteadyState$' -test.timeout="$((duration+140))s" -test.v
