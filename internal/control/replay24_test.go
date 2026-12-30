package control

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
)

func TestReplacementPolicyCompatibility(t *testing.T) {
	for _, tc := range []struct {
		listener spec.Listener
		want     string
	}{
		{spec.Listener{NodeLimits: &spec.NodeLimits{BlockHTTP: true, InspectReply: true}}, spec.ResponseFilterFeature},
		{spec.Listener{Driver: "socat", Protocol: "udp"}, spec.SocatUDPFeature},
		{spec.Listener{TargetFamily: "ipv6"}, spec.AddressFamilyFeature},
		{spec.Listener{Limits: &spec.ServiceLimits{ProductRate: spec.ProductRate{RateMode: "shared"}}}, spec.AccountPolicyFeature},
		{spec.Listener{Targets: &spec.TargetPool{ProbeSeconds: 15}}, spec.TargetProbeFeature},
		{spec.Listener{Driver: "fxp-v1", FXP: &spec.FXPLink{Routed: true}}, spec.FXPMultiFeature},
		{spec.Listener{Driver: "nftables-managed"}, "nftables-managed"},
	} {
		caps := []string{"native", "limits-v1", spec.FilterFeature}
		a := spec.Assignment{Listeners: []spec.Listener{tc.listener}}
		if canReplay24(a, caps) || !canReplay24(a, append(caps, tc.want)) {
			t.Fatal(tc.want)
		}
	}
	for _, p := range []*spec.NodeLimits{{InspectReply: true}, {HandshakeMS: 650}, {BlockTLS: true, HandshakeMS: 99}, {BlockHTTP: true, HandshakeMS: 3001}} {
		if p.Validate() == nil {
			t.Fatal("invalid policy", p)
		}
	}
}
