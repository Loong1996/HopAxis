#!/bin/sh
# Linux-only branch lab. No host services, public ports or production data.
set -eu
cd "$(dirname "$0")/.."
case "$(docker context inspect --format '{{.Endpoints.docker.Host}}')" in
  unix://*) ;;
  *) echo "需要本地 Docker" >&2; exit 1 ;;
esac
mode=${1:-fxp}
case "$mode" in
 native|vendor|dispatch|shared|account)
  image=alpine:3.24
  case "$mode" in
    native) testname=TestNativeExitDelivery ;;
    vendor) testname=TestVendorExitDelivery ;;
    dispatch) testname=TestEntryDispatchLive ;;
    shared) testname=TestSharedBudgetLive ;;
    account) testname=TestAccountAdmissionLive ;;
  esac
  set -- --env HOPAXIS_LAB_ADMISSION=1
  ;;
 fxp)
  image=alpine:3.24
  testname=TestFXPBranchDelivery
  : "${HOPAXIS_FXP:?指定获授权的本地 FXP 2.2.126 可执行程序}"
  hash=$(shasum -a 256 "$HOPAXIS_FXP" | awk '{print $1}')
  case "$hash" in
    65b00a52a62df1689c1cb69e5828fc5c003c668aa33818babff48f4e17efcca9|ae7e11b102e41d37178bb6be95a4c3dbb8eea097825c970ca96e370789aef961|03b13cb9cb921a2db3e80a5131571f18b26042365a16f2540b334a6ab9e92116|1f9a7e658b0d54f3e119b046e32afff90e20cf7fa4879c544c8d157583e3740a) ;;
    *) echo "运行时摘要不匹配" >&2; exit 1 ;;
  esac
  set -- --mount "type=bind,src=$HOPAXIS_FXP,dst=/fxp,readonly" --env HOPAXIS_FXP=/fxp --env "HOPAXIS_FXP_SHA256=$hash" --env HOPAXIS_FXP_TRUSTED_PEERS=yes --env HOPAXIS_TEST_FXP=yes
  ;;
 forwardxwg)
  image=alpine:3.24
  testname=TestForwardxWGDelivery
  : "${HOPAXIS_FORWARDXWG:?选择已核验的独立兼容程序}"
  : "${HOPAXIS_FORWARDXWG_SHA256:?填写构建时得到的摘要}"
  set -- --mount "type=bind,src=$HOPAXIS_FORWARDXWG,dst=/bridge,readonly" --env "HOPAXIS_FORWARDXWG_SHA256=$HOPAXIS_FORWARDXWG_SHA256" --env HOPAXIS_FORWARDXWG=/bridge --env HOPAXIS_ALLOW_FORWARDXWG=1 --env HOPAXIS_ALLOW_MANAGED_WG=1 --env HOPAXIS_MANAGED_WG_PEERS=127.0.0.2
  ;;
 nginx)
  image=${HOPAXIS_TEST_NGINX_IMAGE:-nginx:stable-alpine}
  testname=TestStreamDelivery
  set -- --env HOPAXIS_ALLOW_STREAM=1 --env HOPAXIS_NGINX=/usr/sbin/nginx
  ;;
 *) echo "未知测试" >&2; exit 1 ;;
esac
id=$(docker image inspect "$image" --format '{{.Id}}')
GOARCH=$(docker image inspect "$id" --format '{{.Architecture}}')
export GOOS=linux CGO_ENABLED=0 GOPROXY=off GONOPROXY=none GOARCH
mkdir -p bin/next-release
tmp=$(mktemp -d "$PWD/bin/next-release/paths.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT
echo "$mode $id $GOARCH"
go test -mod=readonly -p 2 -tags hopaxis_isolated -c -o "$tmp/control.test" ./internal/control
chmod 755 "$tmp/control.test"
docker run --rm --pull=never --network=none --read-only --cap-drop=ALL \
 --security-opt=no-new-privileges --user 65534:65534 --memory=1g --cpus=3 \
 --tmpfs /tmp:rw,nosuid,nodev,noexec,size=160m,mode=1777 \
 --mount "type=bind,src=$tmp/control.test,dst=/control.test,readonly" \
 --env HOPAXIS_PROFILE=full --env GOMAXPROCS=2 --env "CASE=$testname" "$@" --entrypoint /bin/sh "$id" -ec '
    test -z "$(ip route show)"
    test -z "$(ip -6 route show default)"
    test "$(id -u)" = 65534
    if ! /control.test -test.v -test.run="^${CASE}$" -test.timeout=160s >/tmp/report 2>&1; then
       cat /tmp/report; exit 1
    fi
    cat /tmp/report
    grep -q "^--- PASS: $CASE " /tmp/report'
