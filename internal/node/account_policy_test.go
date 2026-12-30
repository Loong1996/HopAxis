package node

import (
	"reflect"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestAccountDeadlineDowngradeAndRestart(t *testing.T) {
	dir := t.TempDir()
	n := meterNode(t, dir)
	all := []string{spec.AccountLimitFeature, spec.AccountSessionFeature, spec.AccountPolicyFeature}
	r := spec.AccountLimit{Pool: "pool", Entries: []string{"entry"}, MaxIPs: 2, AccountThresholds: spec.AccountThresholds{Expires: 1, ActiveBytes: 4096}}
	if e := n.accountLimitReply(spec.Reply{Features: all, AccountLimits: []spec.AccountLimit{r}}); e != nil {
		t.Fatal(e)
	}
	if e := n.db.Close(); e != nil {
		t.Fatal(e)
	}
	n.db = nil
	n = meterNode(t, dir)
	if e := n.loadAccountLimits(); e != nil {
		t.Fatal(e)
	}
	if e := n.accountLimitReply(spec.Reply{Features: all[:2]}); e != nil || !reflect.DeepEqual(n.accountLimits, []spec.AccountLimit{r}) {
		t.Fatal("legacy heartbeat erased deadline", e)
	}
	var report spec.Report
	n.features = all
	n.accountLimitReport(&report)
	if !slices.Contains(report.Status.Drivers, spec.AccountPolicyFeature) || !report.AccountLimits.Pools[0].Paused || report.AccountLimits.Pools[0].ActiveBytes != 4096 {
		t.Fatal("wrong receipt")
	}
	if e := n.accountLimitReply(spec.Reply{Features: all}); e != nil || len(n.accountLimits) != 0 {
		t.Fatal("authorized clear failed")
	}
}
