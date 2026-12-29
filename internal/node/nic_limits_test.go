package node

import (
	"runtime"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
)

func TestNICSamplerCapability(t *testing.T) {
	var opt driver.Options
	configureNICLimits(&opt)
	if (opt.ReadInterface != nil) != (runtime.GOOS == "linux") {
		t.Fatal("incorrect platform capability")
	}
	if _, _, err := readInterface("lo"); err == nil {
		t.Fatal("accepted loopback or missing counter as a zero sample")
	}
	opt.ReadInterface = func(string) (uint64, uint64, error) { return 42, 54, nil }
	configureNICLimits(&opt)
	if rx, tx, e := opt.ReadInterface("wan0"); e != nil || rx != 42 || tx != 54 {
		t.Fatal("sampler injection lost")
	}
}
