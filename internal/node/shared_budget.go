package node

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"time"
)

func (n *Node) sharedUsage(r *spec.Report) {
	if n.driver.SharedActive() {
		r.SharedUsage = n.driver.SharedUsage(time.Now())
	}
}
func (n *Node) sharedReply(reply spec.Reply) error {
	if len(reply.SharedLeases) == 0 {
		return nil
	}
	return n.driver.SetNegotiatedLeases(reply.SharedLeases, time.Now(), n.negotiated(spec.ContinuityFeature))
}
