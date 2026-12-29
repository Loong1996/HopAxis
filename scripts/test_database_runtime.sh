#!/bin/sh
# Every test gets a new empty primary. Both engines and the Linux test binary
# share a private loopback. No host paths, network ports or operator DSNs.
set -eu
cd "$(dirname "$0")/.."
work=$(mktemp -d)
pg=
my=
cleanup() {
    if [ -n "$my" ]; then docker rm -fv "$my" >/dev/null || :; fi
    if [ -n "$pg" ]; then docker rm -fv "$pg" >/dev/null || :; fi
    rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
arch=$(docker version --format '{{.Server.Arch}}')
GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go test -c -o "$work/runtime.test" ./internal/control
pw=$(openssl rand -hex 20)
pg=$(docker run -d --network none -e POSTGRES_PASSWORD="$pw" postgres:17-alpine)
my=$(docker run -d --network "container:$pg" -e MYSQL_ROOT_PASSWORD="$pw" mysql:8.4)
docker cp "$work/runtime.test" "$pg:/tmp/runtime.test"
attempt=0
until docker exec "$pg" pg_isready -q -h 127.0.0.1 -U postgres &&
      docker exec -e MYSQL_PWD="$pw" "$my" mysql -h127.0.0.1 -uroot -e 'SELECT 1' >/dev/null 2>&1
do
    attempt=$((attempt + 1))
    [ "$attempt" -lt 90 ] || { echo "等待测试数据库启动超时" >&2; exit 1; }
    sleep 1
done

check() {
    engine=$1
    n=0
    failed=0
    for test in ExternalDBPrimary Discovery NodeCapabilitiesAndLegacyRestart ReplayAndRevocation CommerceSettlement CommercePortalIsolation \
        CommittedVersionAndConcurrency CancelAndCompensateUnknown HTTPNodeIdentityIsIndependentOfAdminSessions \
        ObserveAuthorizedWorkflow ExternalDBPluginRevoke ExternalDBConstraints NoticeDNSAndModuleAccess PortalFactorsAndAccountBinding LatencyScheduleBindsToRevision \
        NoticeChannelAPI NoticePartialRetryAndRecovery AdminFactorLifecycle AdminFactorConcurrentLogin \
        CommerceAccountSwitch CommerceStaleOfferRevision DNSReferenceGuard TelegramCommandHook \
        SelfServiceIsolationAndReclaim ExternalTransportPlan MeteredLifecycle MeteredLateReportsAndUTC \
        StaffAccess StaffFactorAndRevoke DispatchQuotaLifecycle CommerceRenewalOptIn CommerceRenewalPack \
        RolloutCursorRollback ObserveTraceAuthorization TelegramUserBindingAndScope TelegramUserConfirmRule DiscordBindingAndQueries \
        ThemeMarket BulletinPortal BulletinWindow SourceStatsPrivacy TicketLegacyPagination PluginMultipleSignedSources \
        TargetPolicyAuthorityAndStalePlan TargetPolicyStopRestoreAndRollback \
        AppModes AppLifecycle DNSGroupsEndToEnd NICLimitRequiresCapabilityAndReportedInterface \
        MemberRolloutRecoveryAndIsolation MemberRolloutFailureAndCompensation AccountLimitsHTTPAndMultiNodeQuota \
        CommercePeriodPurchase CommercePeriodRefund CommerceRenewalTieredPack \
        CustomerNoticePortal CommerceReports CheckinOrder TicketToolsIsolation StaffOperationLifecycle AccountAcceptanceRenewalNotice AccountAcceptanceMeteredPause \
        AccountAcceptanceRenewalConfirmation/renew_then_purchase AccountAcceptanceRenewalConfirmation/pack_then_stop
    do
        n=$((n+1))
        db="runtime_$n"
        echo "[$engine] Test$test"
        if [ "$engine" = mysql ]; then
            docker exec -e MYSQL_PWD="$pw" "$my" mysql -uroot -e "CREATE DATABASE $db"
            dsn="root:$pw@tcp(127.0.0.1:3306)/$db?timeout=5s"
        else
            docker exec "$pg" createdb -U postgres "$db"
            dsn="postgres://postgres:$pw@127.0.0.1:5432/$db?sslmode=disable&connect_timeout=5"
        fi
        docker exec -e TEST_DSN="$dsn" -e HOPAXIS_DB_DRIVER="$engine" -e HOPAXIS_RUNTIME_TEST="$test" "$pg" sh -ec '
            umask 077
            export HOPAXIS_DB_DSN_FILE="/tmp/$HOPAXIS_DB_DRIVER.dsn"
            printf "%s\n" "$TEST_DSN" > "$HOPAXIS_DB_DSN_FILE"
            /tmp/runtime.test -test.timeout=45s -test.run "^Test$HOPAXIS_RUNTIME_TEST$"
        ' || failed=1
        # Catch a skipped test, a renamed fixture or accidental SQLite fallback.
        query="SELECT count(*) FROM versions"
        if [ "$engine" = mysql ]; then
            docker exec -e MYSQL_PWD="$pw" "$my" mysql -uroot "$db" -e "$query" >/dev/null || failed=1
        else
            docker exec "$pg" psql -U postgres -d "$db" -c "$query" >/dev/null || failed=1
        fi
        if [ "$n" = 1 ] && [ "$failed" = 1 ]; then return 1; fi
    done
    return "$failed"
}
check mysql &
mysql_pid=$!
check postgres &
pg_pid=$!
result=0
wait "$mysql_pid" || result=1
wait "$pg_pid" || result=1
exit "$result"
