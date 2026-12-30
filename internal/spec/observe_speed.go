package spec

import "time"

// LongSpeedFeature is announced by Nodes after negotiating speed v2.
// All participants (including relays) must support the extended lease.
const LongSpeedFeature = "observe-speed-30-v1"

func (p *SpeedProfile) Extended() bool { return p != nil && p.Seconds > 5 }

// Lease preserves the old dispatch allowance. Reject malformed profiles
// before deriving any duration from them, including on 32-bit Nodes.
func (p *SpeedProfile) Lease(base time.Duration) time.Duration {
	if !p.Extended() || p.Seconds > 30 {
		return base
	}
	return base + time.Duration(2*(p.Seconds-5))*time.Second
}

func (c ProbeCommand) ExtendedSpeed() bool {
	return c.Speed != nil && c.Speed.Profile.Extended()
}
