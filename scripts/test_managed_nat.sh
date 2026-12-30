#!/bin/sh
# 只在无端口发布的内部 Docker 网络中测试。只授予临时路由器 NET_ADMIN。
set -eu
cd "$(dirname "$0")/.."
case "$(docker info --format '{{.Architecture}}')" in
  arm64|aarch64) arch=arm64 ;;
  amd64|x86_64) arch=amd64 ;;
  *) echo '需要 amd64 或 arm64 Docker 引擎' >&2; exit 1 ;;
esac
work=$(mktemp -d "${TMPDIR:-/tmp}/hopaxis-gate.XXXXXXXX")
name=$(basename "$work" | tr '[:upper:]' '[:lower:]')
cleanup() {
  for item in node client echo other; do docker rm -f "$name-$item" >/dev/null 2>&1 || :; done
  docker network rm "$name" >/dev/null 2>&1 || :
  if [ "$image" = "$name:test" ];then docker image rm "$image" >/dev/null 2>&1 || :; fi
  rm -rf "$work"
}
image=${HOPAXIS_TEST_NETFILTER_IMAGE:-$name:test}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
if [ "$image" = "$name:test" ]; then
  docker build -t "$image" - <<'EOF'
FROM alpine:3.24
RUN apk add --no-cache iptables nftables
EOF
fi
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go test -p 2 -c -o "$work/test" ./internal/driver
docker network create --internal "$name" >/dev/null
for item in node client echo other;do
  set --
  if [ "$item" = node ];then set -- --cap-add NET_ADMIN --sysctl net.ipv4.ip_forward=1;fi
  docker run --rm --network "$name" -d --name "$name-$item" --read-only --tmpfs /tmp:rw,nosuid,nodev,noexec,size=32m --cap-drop ALL "$@" \
    -v "$work/test:/test:ro" -e HOPAXIS_TEST_ISOLATED_NAT=yes "$image" sleep 155 >/dev/null
done
address() { docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$name-$1"; }
client=$(address client)
router=$(address node)
echoip=$(address echo)
docker exec -e NAT_ROLE=echo "$name-echo" /test -test.run '^TestIsolatedNAT$' -test.timeout=150s >"$work/echo.log" 2>&1 &
run_test(){
  docker exec -e NAT_ADDR="$router" -e NAT_CLIENT="$client" -e NAT_ECHO="$echoip" -e NAT_DRIVER="$engine" -e NAT_ROLE="$2" \
    -e NAT_PRIVATE_TCP="${tcp:-}" -e NAT_PRIVATE_UDP="${udp:-}" "$name-$1" /test -test.run '^TestIsolatedManagedNAT$' -test.v -test.timeout=45s
}
for engine in nftables iptables;do
  docker exec "$name-node" rm -f /tmp/nat-ready /tmp/nat-stop
  run_test node nat &
  pid=$!
  for _ in $(seq 1 30);do
    if docker exec "$name-node" test -f /tmp/nat-ready; then break; fi
    if ! kill -0 "$pid" 2>/dev/null;then wait "$pid"; exit 1;fi
    sleep 0.3
  done
  set -- $(docker exec "$name-node" cat /tmp/nat-ready)
  tcp=$1;udp=$2
  run_test other deny
  run_test client allow
  docker exec "$name-node" touch /tmp/nat-stop
  wait "$pid"
  run_test client deny
done
