package node

import "github.com/Loong1996/HopAxis/v2/internal/spec"

func (n *Node) sourceReport(r *spec.Report) {
	r.Status.Drivers = append(r.Status.Drivers, spec.SourceFeature)
	r.Sources = n.driver.SourceReport()
}

func (n *Node) sourceReply(reply spec.Reply) {
	n.driver.SetSourcePolicy(reply.Sources)
}
