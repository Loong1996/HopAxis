package spec

const SocatUDPFeature = "socat-udp-v1"

// Requires24 is consulted before restoring any v2.3 assignment reader.
// An older Node must never acknowledge a policy it cannot enforce.
func (l Listener) Requires24() bool {
	return l.UsesAccess() || l.Driver == "socat" && l.Protocol != "tcp"
}
