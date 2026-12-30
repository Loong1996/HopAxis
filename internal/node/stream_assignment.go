package node

import (
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"slices"
)

// The live driver receives the material; the ordinary saved assignment never
// contains a plaintext private key. Local identity is required for recovery.
func streamAssignment(a spec.Assignment, key string, seal bool) (spec.Assignment, error) {
	if !slices.ContainsFunc(a.Listeners, func(l spec.Listener) bool {
		return l.Stream != nil && l.Stream.Material != nil && l.Stream.Material.PrivateKey != ""
	}) {
		return a, nil
	}
	a.Listeners = slices.Clone(a.Listeners)
	for i := range a.Listeners {
		l := &a.Listeners[i]
		if l.Stream == nil || l.Stream.Material == nil || l.Stream.Material.PrivateKey == "" {
			continue
		}
		x := *l.Stream
		m := *x.Material
		convert := identity.OpenMaterial
		if seal {
			convert = identity.SealMaterial
		}
		value, e := convert(key, "stream/node/"+l.NodeID+"/"+x.Ref+"/"+l.ID, m.PrivateKey)
		if e != nil {
			return spec.Assignment{}, e
		}
		m.PrivateKey = value
		x.Material = &m
		l.Stream = &x
	}
	return a, nil
}
