package control

import (
	"strconv"
	"testing"
	"time"
)

func TestPaymentsAlertLimits(t *testing.T) {
	var a paymentAlerts
	now := time.Unix(1000, 0)
	for i := range 5 {
		if !a.allow(now, false, strconv.Itoa(i)) {
			t.Fatal("failed to reserve failure alert", i)
		}
		a.done()
	}
	if a.allow(now, false, "overflow") || a.allow(now.Add(time.Minute), false, "1") {
		t.Fatal("failure throttling or duplicate suppression failed")
	}
	for i := range 10 {
		if !a.allow(now, true, strconv.Itoa(i)) {
			t.Fatal("failure alerts exhausted receipt quota", i)
		}
		a.done()
	}
	if a.allow(now, true, "overflow") || a.allow(now.Add(time.Minute), true, "1") {
		t.Fatal("receipt throttling or duplicate suppression failed")
	}
	if !a.allow(now.Add(5*time.Minute), false, "1") || len(a.sent) != 1 {
		t.Fatal("expired alert keys were not evicted")
	}
	a.done()
}

func TestPaymentsAlertCapacity(t *testing.T) {
	var a paymentAlerts
	now := time.Unix(1000, 0)
	for i := range 3 {
		if !a.allow(now, false, strconv.Itoa(i)) {
			t.Fatal("missing worker capacity")
		}
	}
	if a.allow(now, false, "extra") || !a.allow(now, true, "receipt") || a.allow(now, true, "overflow") {
		t.Fatal("must cap hook concurrency and reserve capacity for a receipt")
	}
}
