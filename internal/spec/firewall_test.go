package spec

import "testing"

func TestHostPermitDoesNotChangeAssignmentIdentity(t *testing.T) {
	a := Assignment{Generation: 4, Operation: "job", Listeners: []Listener{{ID: "ingress", Driver: "iptables", Port: 31000, Target: "198.51.100.5:8080"}}}
	before := ConfigurationDigest(a)
	a.Host = &HostPermit{Instance: "local", Peer: "enrolled", Generation: 4, Signature: []byte("receipt"), Until: 42}
	if before == "" || before != ConfigurationDigest(a) || a.Host == nil {
		t.Fatal("delivery credentials changed configuration identity")
	}
	a.Listeners[0].Target = "198.51.100.6:8080"
	if before == ConfigurationDigest(a) {
		t.Fatal("changed destination was invisible")
	}
}
