#!/bin/sh
# Every test gets a new empty primary. Both engines and the Linux test binary
# share a private loopback. No host paths, network ports or operator DSNs.
set -eu
umask 077
group=${1:-all}
case "$group" in
    all) suite=all ;;
    integration|v24|continuity) suite=integration ;;
    *) echo 'usage: test_database_runtime.sh [integration|v24|continuity]' >&2; exit 2 ;;
esac
case "${DOCKER_HOST:-$(docker context inspect "$(docker context show)" --format '{{.Endpoints.docker.Host}}')}" in
  unix://*) ;;
  *) echo 'Database tests require a local Docker daemon.' >&2; exit 1 ;;
esac
pull=missing
if [ "$suite" = integration ]; then
    pull=never
    docker image inspect mysql:8.4 postgres:17-alpine >/dev/null
fi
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
GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go test -mod=readonly -p 2 -c -o "$work/runtime.test" ./internal/control
pw=$(openssl rand -hex 20)
pg=$(docker run -d --pull="$pull" --network none -e POSTGRES_PASSWORD="$pw" postgres:17-alpine)
my=$(docker run -d --pull="$pull" --network "container:$pg" -e MYSQL_ROOT_PASSWORD="$pw" mysql:8.4)
docker cp "$work/runtime.test" "$pg:/tmp/runtime.test"
docker exec "$pg" mkdir -p /tmp/acceptance/internal/control
docker cp themes "$pg:/tmp/acceptance/themes"
docker cp plugins "$pg:/tmp/acceptance/plugins"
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
    if [ "$group" = continuity ]; then
        set -- ContinuityPolicyReceiptAndIsolation HAGuardSharedOperations MeterCreditAllocationAndReconciliation \
            MeterCreditSelfCustomerApproval MeterCreditUncertainReturnNeedsReview SelfServiceMeteredSettlement
    elif [ "$group" = v24 ]; then
        set -- MobileCustomer MobileCustomerSharedQuota CustomerProfileDirectory CustomerManagement CustomerRecoveryAndClosure \
            CustomerClosureDependencies CustomerMail CustomerSupportIsolation \
            TicketLifecycleConcurrencyAndLegacyFeedback TicketBatchApprovalAndRollback TicketFullQuotaAndPrivateAttachments TicketPurgeDropsQueuedEvents \
            PaymentVaultLocalOnly PaymentPoliciesAndOwnerQuery PaymentPlanDeadlines PaymentReceiptBeforeSweeper PaymentExpiryCursorNeverClose \
            CommerceTargetBalanceV24 CommerceDiscountV24 CommerceDiscountDirectReleaseV24 CommerceGoogleInvitationV24 CommerceInvitationV24 \
            CommerceAdminPackV24 CommerceSharedPackV24 SelfSelectionPublicRandomOnly SelfSelectionRevokedMoveKeepsHistory \
            V24Storefront V24SubscriptionInventory V24ContractAndDiscount V24ContractRollback V24MeteredFirstRule V24PreciseRate \
            HostInventoryV24 HostResource72Hours HostConnectivityMatrix HostOverviewScope AssistantClientDetails AssistantProductsAndRecovery \
            BulletinDeveloperSignedSource PortalLedgerHistory PortalLedgerIsolation
    elif [ "$suite" = integration ]; then
        set -- CommunicationPulseCacheUsageAndIdentity CommunicationEventsCommitAndReplacement CommunicationPoliciesAndScope \
            CommunicationCapabilitiesSelectedPerNode CommunicationFullReconciliation StreamFullReconciliation \
            EntryGateQuotaAndAdjustment SharedBudgetControllerCommit LogicalUsageDedupAndHistory LogicalUsageFirstUpgradeRetainsOriginalAssignment ManagedWGAuthorization \
            NodeRollingCompatibility ControllerDowngradeAuthorization PublicMonitoringBounds SourceGeoAtomicUpdatesAndFallback \
            SourceGeoPrivacySharedOwnerAndRetention HostCostEndOfMonthAndRetry OpsReportDaily HealthServiceWorkflow \
            AddressRecoveryIntegration AddressRecoveryScopeWithdrawn PowerWarningsAndFreshness PowerWarningDeliveryBound HealthStationApprovalAndRevocation \
            HealthPublicAdministration CustomerDiagnosisScopedLifecycle SupportPackPrivacy \
            SelfProductPurchaseRenewAndStop SelfProductLastSeat SelfServiceDisplayResetAndLateUsage SelfServiceSharedQuotaReset \
            SelfServiceBatchGroupsAndRetry SelfServiceManagedRuleIsolation SelfServiceMeteredSettlement \
            SelfManagementRelayApprovalAndInFlight PortalConcurrentTakeover PortalRegistrationProof PortalPolicyChallenges PortalTemporarySupport PortalSingleSessionAndBot PortalRecoveryAndVerifiedEmail \
            DirectFixedReceiptAndRenewal DirectSelfGrantAndLastSeat PaymentArchiveLateAndRecovery PaymentNoInventedRefund CommerceVoucherBatch \
            PaymentPageAuthorization PaymentLateCouponReuse PaymentPrivilegedCommerceRoutes CommercePlanVersionlessSafety CommercePlanLegacyLabel CommercePlanWrongRowIdentity \
            CommercePlanFutureAndSync CommercePlanStoppedSale CommerceWeightedConcurrentPlans CommerceCommissionPayoutAndDebt \
            CommerceStatementAmounts CommerceStatementPermissions TicketOnlyOwnedReferences TicketPrivateNotifications \
            CrossChannelAdminApply CrossChannelPersonalWrite AssistantStepsOperations AssistantStepsClarifyRenewAndCheckScope \
            SiteSessionsAndRetention ControlledPluginPermissionsAndDelivery IngressPermissionsPreviewAndLease WidgetTrustFrameAndRevocation
    else
        set -- ExternalDBPrimary PanelCertificateUpgrade PortalLedgerHistory PortalLedgerIsolation PaymentsPayPalAccountBinding \
        PaymentsGMPayOrderToLedger/hosted PaymentsGMPayOrderToLedger/inline NoticeRulesSilenceRetryDelete NoticeRulesOverlapAndEdit NoticeRulesNoChannelsRetention \
        Discovery NodeCapabilitiesAndLegacyRestart ReplayAndRevocation DivergedSnapshotPreservesOutbox DashboardRefreshConsistency CommerceSettlement CommercePortalIsolation \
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
        AccountAcceptanceRenewalConfirmation/renew_then_purchase AccountAcceptanceRenewalConfirmation/pack_then_stop \
        InventoryDatabaseLifecycle NodeVersionSelection UpdateCenterAuthority UpdateCenterBackupFence UpdateCenterFactorAndStaleRevision \
        PrimaryIPCatalogHistoryAndBindings DNSSameMemberSwitchAndRetry NoticeRulesAPI NoticeRulesWindowAndHistory \
        OnboardingIdentity OnboardingRestoresAssignmentOnce BatchTaskOperationsAndCancel BatchTaskSharedRelayAndAllocationOrder \
        InstallTraceNeverAuthenticates ManagementRelayPolicyAndSSHBinding KernelReviewAuthorizationAndStatus \
        DiscoveryBindsKeyAndEnrolledIdentity SSHDisabledAndNoCredentialEcho SSHQueueScopeAndCancel SSHRecoveryAndVerifiedEnrollment SSHAuthorityChanges \
        PlanKernelReviewBoundToSessionAndNode QueuedKernelGrantChanges QueuedBuiltinIgnoresLateInventory \
        KernelRequirementsCancelAndReplacement KernelActiveGuardAndExpiry \
        MarketHTTPWorkflow ThemeArchiveLifecycle PluginRuntimeLifecycle AssistantPlanLifecycle TargetPolicyAutoOfflineRetryAndKeep
    fi
    for test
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
        docker exec -e HOPAXIS_DB_SUITE="$suite" -e GOMAXPROCS=2 -e TEST_DSN="$dsn" -e HOPAXIS_DB_DRIVER="$engine" -e HOPAXIS_RUNTIME_TEST="$test" "$pg" sh -ec '
            umask 077
            cd /tmp/acceptance/internal/control
            export HOPAXIS_DB_DSN_FILE="/tmp/$HOPAXIS_DB_DRIVER.dsn"
            printf "%s\n" "$TEST_DSN" > "$HOPAXIS_DB_DSN_FILE"
            if [ "$HOPAXIS_DB_SUITE" = integration ]; then
                # A skip, missing fixture, or an accidental SQLite fallback is a failure.
                if ! /tmp/runtime.test -test.v -test.timeout=90s -test.run "^Test$HOPAXIS_RUNTIME_TEST$" >"/tmp/test-result-$HOPAXIS_DB_DRIVER" 2>&1; then
                    cat "/tmp/test-result-$HOPAXIS_DB_DRIVER";exit 1
                fi
                grep -F -- "--- PASS: Test$HOPAXIS_RUNTIME_TEST " "/tmp/test-result-$HOPAXIS_DB_DRIVER" || { cat "/tmp/test-result-$HOPAXIS_DB_DRIVER";exit 1; }
            else
                /tmp/runtime.test -test.timeout=45s -test.run "^Test$HOPAXIS_RUNTIME_TEST$"
            fi
        ' || failed=1
        # Catch a skipped test, a renamed fixture or accidental SQLite fallback.
        query="SELECT count(*) FROM versions"
        if [ "$engine" = mysql ]; then
            docker exec -e MYSQL_PWD="$pw" "$my" mysql -uroot "$db" -e "$query" >/dev/null || failed=1
        else
            docker exec "$pg" psql -U postgres -d "$db" -c "$query" >/dev/null || failed=1
        fi
        if [ "$n" = 1 ]; then
            if [ "$engine" = mysql ]; then
                cols=$(docker exec -e MYSQL_PWD="$pw" "$my" mysql -N -B -uroot "$db" -e \
                    "SELECT GROUP_CONCAT(column_name ORDER BY seq_in_index) FROM information_schema.statistics WHERE table_schema=database() AND table_name='commerce_orders' AND index_name='commerce_orders_account'") || return 1
                [ "$cols" = "account,rowid" ] || { echo "MySQL order index incomplete"; return 1; }
            else
                idx=$(docker exec "$pg" psql -X -t -A -U postgres -d "$db" -c \
                    "SELECT indexdef FROM pg_indexes WHERE schemaname='public' AND tablename='commerce_orders' AND indexname='commerce_orders_account'") || return 1
                case "$idx" in *"(account, rowid)"*) ;; *) echo "PostgreSQL order index incomplete"; return 1 ;; esac
            fi
            echo "[$engine] verified order index"
            if [ "$failed" = 1 ]; then return 1; fi
        fi
    done
    echo "[$engine] $n cases, failure flag $failed"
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
