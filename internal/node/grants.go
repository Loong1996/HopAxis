package node

import (
	"github.com/Loong1996/HopAxis/v2/internal/nodegrant"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"slices"
)

// localPermissions is a compact, versioned display hint for the primary
// administrator. Only flags are included, never addresses, paths or keys.
// Actual operation checks use individual capabilities, not this hint.
func (n *Node) localPermissions() string {
	o := n.o
	actions := kernelPermissions(o)
	bbr := nodegrant.Enabled(nodegrant.BBR)
	flags := [...]bool{
		nodegrant.Enabled(nodegrant.Support),
		o.UpdateAllowed || o.Updates || o.UpdateBridge != "",
		nodegrant.Enabled(nodegrant.Stream),
		nodegrant.Enabled(nodegrant.ManagedWG),
		nodegrant.Enabled(nodegrant.ForwardxWG),
		nodegrant.Enabled(nodegrant.Mimic),
		nodegrant.Enabled(nodegrant.Ingress),
		o.Driver.EnableNFT, o.Driver.EnableIPTables,
		bbr, bbr && nodegrant.Enabled(nodegrant.BBRPersist),
		slices.Contains(actions, "install"), slices.Contains(actions, "upgrade"), slices.Contains(actions, "remove"),
		o.AllowManagementRelays,
	}
	bits := [len(flags)]byte{}
	for i, ok := range flags {
		bits[i] = '0'
		if ok {
			bits[i] = '1'
		}
	}
	return spec.NodePermissions + string(bits[:])
}
