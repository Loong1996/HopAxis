package node

import (
	"reflect"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestAccountLimitsPersistAndNegotiate(t *testing.T) {
	dir := t.TempDir()
	n := meterNode(t, dir)
	policies := []spec.AccountLimit{{Pool: "a", Entries: []string{"entry-a"}, Paused: true}}
	send := func(rules []spec.AccountLimit) error {
		return n.accountLimitReply(spec.Reply{Features: []string{spec.AccountLimitFeature}, AccountLimits: rules})
	}
	if err := send(policies); err != nil {
		t.Fatal(err)
	}
	var r spec.Report
	n.accountLimitReport(&r)
	if r.AccountLimits != nil {
		t.Fatal("sent new report to legacy controller")
	}
	n.features = []string{spec.AccountLimitFeature}
	n.accountLimitReport(&r)
	if r.AccountLimits == nil || !r.AccountLimits.Pools[0].Paused || r.AccountLimits.Pools[0].Entries != 0 {
		t.Fatal("missing pending receipt")
	}
	if err := send([]spec.AccountLimit{policies[0], {Pool: "b", Entries: []string{"entry-a"}}}); err == nil {
		t.Fatal("duplicate ownership accepted")
	}
	if err := n.accountLimitReply(spec.Reply{}); err != nil || !reflect.DeepEqual(n.accountLimits, policies) {
		t.Fatal("legacy reply erased active limits")
	}
	if err := n.db.Close(); err != nil {
		t.Fatal(err)
	}
	n.db = nil
	n = meterNode(t, dir)
	if err := n.loadAccountLimits(); err != nil || !reflect.DeepEqual(n.accountLimits, policies) {
		t.Fatal("lost policy on restart", err)
	}
	if err := send(nil); err != nil || n.driver.AccountLimitReport() != nil {
		t.Fatal("clear ignored", err)
	}
	if err := n.loadAccountLimits(); err != nil || len(n.accountLimits) > 0 {
		t.Fatal("clear was not persisted", err)
	}
}
