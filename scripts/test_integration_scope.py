#!/usr/bin/env python3
"""Run only the cross-platform Go cases for the v2.2.0 integration.

The list is independent of Git so the source bundle and working tree run
the same suite. Linux executors, UI and external primary tests run via the
dedicated scripts in the validation report.
"""
import argparse
from pathlib import Path
import json
import os
import re
import subprocess
import sys
import time

ROOT=Path(__file__).resolve().parents[1]
FILES={
    "assistant":"intents",
    "cli":"merge",
    "commerce/xlsx":"book",
    "control":"""
        account_limits address_recovery administrative_boundary assistant_steps bot_private carrier_checks
        commerce_access commerce_legacy_contract commerce_takeover commerce_bonus commerce_commission commerce_description commerce_plan_edit
        commerce_rollback commerce_session commerce_shared_bonus commerce_statement commerce_vouchers
        communication communication_network cross_channel commerce_inventory commerce_settlement assistant_plan customer_diagnosis entry_gates health_probes
        health_public health_station ingress logical_usage managed_wg merge_accounting merge_flow merge_pages
        merge_recovery merge_source merge_resources node_compatibility ops_daily payments_direct payments_recovery
        plugin_operations plugin_widget power power_notices public_metrics self_product selfservice_accounting
        selfservice_batch selfservice_external selfservice_management selfservice_metered selfservice_relay selfservice_receipts
        selfservice_target_policy shared_budget site site_mobile source_geo stream_reconciliation support_pack ticket_resources
    """,
    "driver":"""
        account_sessions entry_gate managed_wg nat_meter protocol_filter quota_bonus reverse_wg selfservice
        shared_budget source_exit source_stats
    """,
    "geodata":"geodata",
    "ingress":"policy",
    "node":"communication_snapshot communication_recovery communication health ingress power update_compatibility managed_wg",
    "observe":"health_iperf health_public health_station health",
    "payments":"currency_recovery query",
    "persist":"notify",
    "planner":"carrier_checks reverse_wireguard selfservice_protection selfservice_matrix",
    "plugins":"operations live2d",
    "spec":"communication health selfservice",
    "federation":"provider",
}
LINKED={
    "control":"""
        ControllerDowngradeAuthorization SelfServiceIsolationAndReclaim SelfServicePortIsolation
        AccountAcceptanceMeteredPause AccountAcceptanceRenewalConfirmation
        AssistantPlanRecovery AssistantPlanConcurrentConfirm AssistantPlanScopeAndRetention
        MeteredHoldAcrossCatalogSelfServiceAndPurchase MeteredLegacyPauseResumeAndRelease
        SourceStatsPrivacy SourceStatsRetentionAndRanking NodeVersionSelection NodeExpiredMaintenanceCannotSucceed
        NoticeChannelAPI NoticePartialRetryAndRecovery NoticeDailySurvivesLargeBatch
        DispatchQuotaLifecycle DispatchQuotaFixedPaths DispatchQuotaMeterError
        CommittedVersionAndConcurrency CancelAndCompensateUnknown StaffOperationLifecycle
        HTTPSessionsAndKeyScopes PortalFactorsAndAccountBinding SubscriptionGuardSettlement PortalLedgerHistory PortalLedgerIsolation
        TargetPolicyStopRestoreAndRollback PaymentPageAuthorization PaymentLateCouponReuse PaymentPrivilegedCommerceRoutes
    """,
    "dashboard":"EmbeddedRepresentation ConcurrentEmbeddedCompression Dashboard",
    "distribution":"ManifestScopeAndCompatibility OfflineArchiveAndIncorrectArchitecture",
    "managementrelay":"ManagementRelayOpaqueMTLS",
    "node":"""
        ExchangeRenegotiation RetainReceiptsAcrossRollback AccountLimitsPersistAndNegotiate
        MeterRestartUnackedGapReset RetiredListenerKeepsOwnerWhenNetworkUnavailable
        FailedSampleAndDamagedOutbox TemporaryNetworkGap BatchPagination MeterGapIsLocalToRetiredEpoch
        PinnedControllerThroughHTTPSProxy ManagementRelayFailoverRetainsPinAndClientIdentity
    """,
    "persist":"ControllerLiteralCoverage ControllerCatalog",
    "driver":"""
        TargetPoolHashTrustedSource TargetPoolTCPFailoverWithoutReplay ReceiveProxyACLAndTranslate
        LimitsDistinctIPs LimitsSharedTCPUDP EntryExpiry QuotaRetainedAfterRebindAndRestart
        QuotaDirectionAndReset QuotaConcurrentGrants QuotaClosedStorageFailsSafe AdaptiveRealFlowsNoMeter AdaptiveWindows
        ReverseTLSAuthorizationAndReconnect MultihopReverseEntriesReconnectIndependently
    """,
    "planner":"""
        ExitPolicySharedReferences ReversePolicyPlan ResolveResourceGroups MultihopPolicyValidation
        LimitsAreOnlyAssignedToTheirEntries FXPV3ExitIsolation GOSTWGCarrierIsolation
        PublicBindingsCannotOverlap VendorMapping AutomaticAllocationSkipsOtherNodeExternalEndpoint
    """
}


def selected():
    cases=set()
    for pkg,files in FILES.items():
        for name in files.split():
            raw=(ROOT/"internal"/pkg/(name+"_test.go")).read_text()
            names=re.findall(r"^func (Test[A-Za-z0-9_]+)\(",raw,re.M)
            if not names:
                raise ValueError("No scoped tests for "+name)
            cases.update((pkg,n) for n in names)
    for pkg,names in LINKED.items():
        cases.update((pkg,"Test"+n) for n in names.split())
    return cases


def main():
    parser=argparse.ArgumentParser()
    parser.add_argument("--race",action="store_true")
    parser.add_argument("--out",type=Path,default=ROOT/"bin/next-release/scoped")
    args=parser.parse_args()
    args.out.mkdir(parents=True,exist_ok=True)
    label="race" if args.race else "regular"
    cases=selected()
    packages=sorted({p for p,n in cases})
    cmd=["go","test","-mod=readonly","-count=1","-timeout=80m","-p","2","-json"]
    if args.race:
        cmd.append("-race")
    cmd+=["-run","^("+"|".join(sorted({n for p,n in cases}))+")$"]
    cmd+=["./internal/"+x for x in packages]
    env={k:v for k,v in os.environ.items() if not k.startswith(("HOPAXIS_","TEST_DSN","TEST_MERGE_"))}
    env["GOMAXPROCS"]=env.get("GOMAXPROCS","3")
    env["GOPROXY"]="off"
    env["HOPAXIS_TEST_SOURCE_DEADLINE"]="1"
    start=time.monotonic()
    results={}
    print(f"{label}: {len(cases)} top-level checks in {len(packages)} packages", flush=True)
    with (args.out/(label+".log")).open("w") as log:
        proc=subprocess.Popen(cmd,env=env,cwd=ROOT,text=True,stdout=subprocess.PIPE,stderr=subprocess.STDOUT)
        for raw in proc.stdout:
            try:
                event=json.loads(raw)
            except ValueError:
                log.write(raw)
                continue
            pkg=event.get("Package","").split("/internal/")[-1]
            name=event.get("Test","")
            action=event.get("Action")
            if "Output" in event:
                log.write(pkg+" "+event["Output"])
            if action in {"fail","pass","skip"}:
                log.flush()
                if not name or action!="pass":
                    print(pkg,name,action,event.get("Elapsed"),flush=True)
                if name and "/" not in name:
                    results[(pkg,name)]=dict(package=pkg,name=name,state=action,seconds=event.get("Elapsed"))
        status=proc.wait()
    missing=cases-results.keys()
    for pkg,n in missing:
        results[(pkg,n)]=dict(package=pkg,name=n,state="missing")
    failed=[v for v in results.values() if v["state"]!="pass"]
    report={"mode":label,"elapsed_seconds":round(time.monotonic()-start,2),
            "packages":len(packages),"selected":len(cases),"failed_or_missing":len(failed),
            "results":[results[c] for c in sorted(results)]}
    (args.out/(label+".json")).write_text(json.dumps(report,indent=2)+"\n")
    for row in failed:
        print(row["package"],row["name"],row["state"])
    print("Selected",len(cases),"failed/omitted",len(failed),"duration",report["elapsed_seconds"])
    return int(status!=0 or bool(failed))


if __name__=="__main__":
    sys.exit(main())
