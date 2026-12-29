#!/bin/sh
# Build on the developer's machine. Only the temporary router container
# receives NET_ADMIN, and no ports are published on the host.
set -eu
cd "$(dirname "$0")"/../../..
arch=$(docker info --format '{{.Architecture}}')
case "$arch" in
    aarch64|arm64) arch=arm64 ;;
    x86_64|amd64) arch=amd64 ;;
    armv7l) arch=armv7 ;;
    *) echo "Unsupported Docker architecture $arch" >&2; exit 1 ;;
esac
tmp=$(mktemp -d /tmp/hopaxis-test.XXXXXXXX)
name=$(basename "$tmp" | tr '[:upper:]' '[:lower:]')
image=$name:tools
cleanup() {
    for role in nat echo client other; do
        docker rm -f "$name-$role" >/dev/null 2>&1 || true
    done
    docker network rm "$name" >/dev/null 2>&1 || true
    docker image rm "$image" >/dev/null 2>&1 || true
    rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

mkdir -p "$tmp/tests"
if [ -n "${HOPAXIS_TEST_BIN:-}" ]; then
    cp "$HOPAXIS_TEST_BIN/gost" "$HOPAXIS_TEST_BIN/realm" "$tmp/tests/"
else
    sh scripts/fetch-drivers.sh "$arch" "$tmp/tests"
fi
export CGO_ENABLED=0 GOOS=linux GOARCH=$arch
if [ "$arch" = armv7 ]; then export GOARCH=arm GOARM=7; fi
go test -c -o "$tmp/tests/driver.test" ./internal/driver
docker build -t "$image" - <<'EOF'
FROM alpine:3.24
RUN apk add --no-cache socat nginx nginx-mod-stream iptables nftables
EOF
docker run --rm --network=none -v "$tmp/tests:/tests:ro" -e HOPAXIS_TEST_BIN=/tests -e HOPAXIS_TEST_ADAPTERS=yes "$image" /tests/driver.test -test.v -test.timeout=60s

docker network create --internal "$name" >/dev/null
for role in nat echo client other; do
    set --
    if [ "$role" = nat ]; then set -- --cap-add NET_ADMIN --sysctl net.ipv4.ip_forward=1; fi
    docker run --rm -d --network "$name" --name "$name-$role" "$@" \
        -v "$tmp/tests:/tests:ro" -e HOPAXIS_TEST_ISOLATED_NAT=yes "$image" sleep 120 >/dev/null
done
address() { docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$name-$1"; }
router=$(address nat)
source=$(address client)
target=$(address echo)
run_role() {
    docker exec -e NAT_DRIVER="$engine" -e NAT_ADDR="$router" -e NAT_CLIENT="$source" -e NAT_ECHO="$target" \
        -e NAT_ROLE="$2" "$name-$1" /tests/driver.test -test.v -test.run '^TestIsolatedNAT$' -test.timeout=50s
}
engine=nftables
run_role echo echo >"$tmp/echo.log" 2>&1 &
for engine in nftables iptables; do
docker exec "$name-nat" rm -f /tmp/nat-ready /tmp/nat-stop
run_role nat nat &
router_pid=$!
for _ in $(seq 20); do
    if docker exec "$name-nat" test -f /tmp/nat-ready; then break; fi
    if ! kill -0 "$router_pid" 2>/dev/null; then wait "$router_pid"; exit 1; fi
    sleep 1
done
docker exec "$name-nat" test -f /tmp/nat-ready
run_role client allow
run_role other deny
docker exec "$name-nat" touch /tmp/nat-stop
wait "$router_pid"
run_role client deny
done
