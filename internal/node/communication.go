package node

import (
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// communication is owned by the Node loop. Only the network counters and
// the single stream reader have independent synchronization.
type communication struct {
	counter                             managementCounter
	stream                              *streamSession
	hint                                *spec.Communication
	stable                              spec.StableReply
	base                                *spec.PulseBase
	kernel                              *spec.KernelReport
	external                            *spec.ExternalServiceReport
	receipt                             *spec.DeliveryReceipt
	boot, streamState, reason, protocol string
	retry, connected, disconnected      time.Time
	backoff                             time.Duration
	reconnectMS                         int64
	tried, force, quick, source, urgent bool

	nextTraffic, nextReconcile       time.Time
	nextInventory, nextResource      time.Time
	liveUntil, lastActive, lastBatch time.Time

	model           string
	lastOpened      uint64
	interval        int
	idle            bool
	limited         bool
	limitGeneration int64
}

func (c *communication) enabled() bool { return c.hint != nil && c.hint.Policy.Mode != "legacy" }
