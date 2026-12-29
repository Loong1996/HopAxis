package node

import (
	"errors"
	"runtime"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
)

// The driver's 1s monitor runs independently of the controller connection
// and the 5s accounting loop. Read fresh kernel totals without advancing
// accounting baselines, touching Node state or requiring a controller.
func configureNICLimits(o *driver.Options) {
	if runtime.GOOS == "linux" && o.ReadInterface == nil {
		o.ReadInterface = readInterface
	}
}

func readInterface(name string) (uint64, uint64, error) {
	raw, err := network()
	if err != nil {
		return 0, 0, err
	}
	p, ok := raw[name]
	if !ok {
		return 0, 0, errors.New("feedback interface unavailable")
	}
	return p.RX, p.TX, nil
}
