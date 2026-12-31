#!/bin/sh
# 离线编译，只读挂载测试程序，所有运行期数据随容器销毁。见 docs/linux-isolated.md。
set -eu
cd "$(dirname "$0")/.."
case "$(docker context inspect --format '{{.Endpoints.docker.Host}}')" in
    unix://*) ;;
    *) echo "仅允许本机 Docker Unix socket" >&2; exit 1 ;;
esac

image=alpine:3.24
id=$(docker image inspect "$image" --format '{{.Id}}')
platform=$(docker image inspect "$id" --format '{{.Os}}/{{.Architecture}}')
case "$platform" in
    linux/arm64|linux/amd64) export GOARCH=${platform#*/} ;;
    linux/arm) export GOARCH=arm GOARM=7 ;;
    *) echo "不支持测试镜像架构 $platform" >&2; exit 1 ;;
esac
export GOOS=linux CGO_ENABLED=0 GOPROXY=off GONOPROXY=none
mkdir -p bin/wave-tests/30
tmp=$(mktemp -d "$PWD/bin/wave-tests/30/isolated.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
mkdir -m 755 "$tmp/tests"
echo "$image $id $platform"
go version
go test -mod=readonly -p 2 -tags hopaxis_isolated -c -o "$tmp/tests/" \
    ./internal/control ./internal/driver ./internal/node ./internal/planner \
    ./internal/identity ./internal/wgtunnel ./internal/updater
if [ -n "${HOPAXIS_TEST_BIN:-}" ]; then
    cp "$HOPAXIS_TEST_BIN/realm" "$HOPAXIS_TEST_BIN/gost" "$tmp/tests/"
fi
chmod 755 "$tmp/tests/"*

docker run --rm --pull=never --network=none --read-only --cap-drop=ALL \
    --security-opt=no-new-privileges --user 65534:65534 \
    --tmpfs /tmp:rw,nosuid,nodev,noexec,size=128m,mode=1777 \
    --mount "type=bind,src=$tmp/tests,dst=/qa,readonly" \
    --env HOPAXIS_PROFILE=full --env GOMAXPROCS=2 --entrypoint /bin/sh "$id" -ec '
    uname -srm
    test "$(id -u)" = 65534
    test -z "$(ip route show)"
    test -z "$(ip -6 route show default)"
    for dev in /sys/class/net/*; do
        [ -d "$dev" ] || continue
        [ "$dev" = /sys/class/net/lo ] || test "$(cat "$dev/operstate")" = down
    done
    echo "仅回环，tcp_fastopen=$(cat /proc/sys/net/ipv4/tcp_fastopen 2>/dev/null || echo unavailable)"

    # Go 对没有匹配项的 -test.run 也返回成功，逐一核实每个顶层用例。
    run_suite() {
        pkg=$1
        shift
        pattern=$(IFS="|"; echo "$*")
        if ! "/qa/$pkg.test" -test.v -test.timeout=90s -test.run="^Test($pattern)$" > /tmp/result 2>&1; then
            cat /tmp/result
            exit 1
        fi
        cat /tmp/result
        for testname do
            grep -q "^--- PASS: Test$testname " /tmp/result || exit 1
        done
    }
    run_suite identity PanelCertificateMigration PanelTLSConcurrentRenewal
    run_suite wgtunnel PrivateDial WireGuardPeerPortIsolation WireGuardPeerValidation WireGuardPrivateFile GOSTWGRequiresExistingPeerPorts
    run_suite driver WireGuardPrivateRelay WireGuardMultipleEntriesHopsAndExits GOSTWGCarriers \
        GOSTWGPeerAndStreamRestrictions GOSTWGNeedsExplicitLocalGrant GOSTWGDirectAlternatives
    run_suite control IsolatedLinuxOffline NICLimitRequiresCapabilityAndReportedInterface \
        DispatchQuotaDirection DispatchQuotaWindows DispatchQuotaLifecycle DispatchQuotaFixedPaths \
        DispatchQuotaMeterError QuotaMasksOnlyAuthorizedDynamicExits AppLifecycle
    run_suite planner NICLimitPlanning LimitsAreOnlyAssignedToTheirEntries FixedRelayChain FixedRelayMappingAndPrivateAddresses
    run_suite node LocalStatusLongPathAndRecovery LocalStatusMissingDoesNotSendEmptyToken \
        NICSamplerCapability KernelCounters TemporaryNetworkGap MeterRestartUnackedGapReset \
        AccountLimitsPersistAndNegotiate PluginBBRReadOnly
    run_suite driver NICFeedbackWindows NICDirectionAndBurst NICSharedLoopback NICUnavailable \
        DuplexShapingAcrossListeners UDPShapingIndependentBudgets UDPShapingDropsWholeDatagram \
        LimitsSharedTCPUDP LimitsDistinctIPs QuotaRetainedAfterRebindAndRestart QuotaDirectionAndReset \
        ExclusionUpdateOnLivePolicy FixedRelayBothTransportsRequireEveryHop FixedRelayRejectsIncompleteChain TFO
    if [ -x /qa/realm ]; then
        export HOPAXIS_TEST_BIN=/qa
        run_suite driver LinuxExternal
    else
        echo "未指定 HOPAXIS_TEST_BIN，未测试可选的外置 Realm 和 GOST"
    fi
'

# Recovery fixtures launch short-lived test children from a disposable, size-
# limited filesystem. Never make the regular data directory executable.
docker run --rm --pull=never --network=none --read-only --cap-drop=ALL \
    --security-opt=no-new-privileges --user 65534:65534 \
    --tmpfs /recovery:rw,nosuid,nodev,exec,size=112m,mode=1777 \
    --mount "type=bind,src=$tmp/tests/updater.test,dst=/updater.test,readonly" \
    --mount "type=bind,src=$tmp/tests/node.test,dst=/node.test,readonly" \
    --env TMPDIR=/recovery --env GOMAXPROCS=2 --env HOPAXIS_TEST_RECOVERY_TMPFS=1 \
    --entrypoint /bin/sh "$id" -ec '
    test "$(id -u)" = 65534
    test -z "$(ip route show)"
    set -- UpdateRequiresNegotiatedMaintenance ManagedMirrorUpgradeAndRollback
    pattern=$(IFS="|"; echo "$*")
    if ! /node.test -test.v -test.timeout=90s -test.run="^Test($pattern)$" > /recovery/result 2>&1; then
        cat /recovery/result
        exit 1
    fi
    cat /recovery/result
    for testname do
        grep -q "^--- PASS: Test$testname " /recovery/result || exit 1
    done
    set -- NodeRecordBoundaries NodeProgramPermissionsAndPins NodeCandidateFailure NodeReadyPinsAndRetention \
        NodeStageFromV210 NodeReplacedBase NodeDownloadedChild NodeLowSpace
    pattern=$(IFS="|"; echo "$*")
    if ! /updater.test -test.v -test.timeout=90s -test.run="^Test($pattern)$" > /recovery/result 2>&1; then
        cat /recovery/result
        exit 1
    fi
    cat /recovery/result
    for testname do
        grep -q "^--- PASS: Test$testname " /recovery/result || exit 1
    done
'
