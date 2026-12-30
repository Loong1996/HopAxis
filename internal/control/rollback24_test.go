package control

import (
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
)

func TestV24AccountReaderBoundary(t *testing.T) {
	s, _ := fixture(t)
	settlementCheck(t, guardRollback(s.db, "v2.3.0"))
	r := accountLimitRule{Account: "test", Enabled: true, Direction: "total", ResetDay: 1, Cycle: "monthly", MultiplierMilli: 1000}
	for _, x := range []accountAccess{{MaxPorts: 3}, {NoCreate: true}, {AccountThresholds: spec.AccountThresholds{Expires: 100}}, {Tunnels: []string{"wireguard"}}} {
		r.accountAccess = x
		settlementCheck(t, r.validate())
		settlementCheck(t, persist.Save(s.db, accountLimitKey, map[string]accountLimitRule{"test": r}))
		settlementCheck(t, guardRollback(s.db, "v2.4.0"))
		if guardRollback(s.db, "v2.3.0") == nil {
			t.Fatal(x)
		}
	}
	settlementCheck(t, persist.Save(s.db, accountLimitKey, map[string]accountLimitRule{}))
	settlementCheck(t, guardRollback(s.db, "v2.3.0"))
	settlementCheck(t, persist.Save(s.db, meteredStockKey, map[string]meteredPolicy{"demo": {Double: true}}))
	if guardRollback(s.db, "v2.3.0") == nil {
		t.Fatal("old charging policy")
	}
	settlementCheck(t, persist.Save(s.db, meteredStockKey, map[string]meteredPolicy{}))
	settlementCheck(t, persist.Save(s.db, selfMeterKey, selfMeterBook{Seats: map[string]*selfSeat{"seat": {Direction: "total2"}}}))
	if guardRollback(s.db, "v2.3.0") == nil {
		t.Fatal("old seat accounting")
	}
}
