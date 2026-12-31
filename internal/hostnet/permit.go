// Package hostnet defines the controller-to-host approval protocol. A grant
// is never based on a user-supplied script, executable or firewall syntax.
package hostnet

import (
	"crypto"
	"encoding/json"
	"errors"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type message struct {
	Node, Instance, Peer string
	Generation, Until    int64
	Rules                []spec.FirewallRule
	Ingress              *spec.IngressCommand
}

func bytesFor(node string, p *spec.HostPermit, rules []spec.FirewallRule, cmd *spec.IngressCommand) []byte {
	data, _ := json.Marshal(message{node, p.Instance, p.Peer, p.Generation, p.Until, rules, cmd})
	return append([]byte("HopAxis verified network operation v1\x00"), data...)
}

func Issue(key crypto.Signer, node, instance, peer string, gen int64, rules []spec.FirewallRule, cmd *spec.IngressCommand, now time.Time) (*spec.HostPermit, error) {
	if instance == "" || spec.FirewallInstance([]string{instance}) != instance || node == "" || len(peer) != 64 || gen < 0 || cmd != nil && len(rules) != 0 {
		return nil, errors.New("无效的宿主机网络授权")
	}
	p := &spec.HostPermit{Instance: instance, Peer: peer, Generation: gen, Until: now.Add(time.Minute).Unix()}
	var err error
	p.Public, p.Signature, err = identity.SignProof(key, bytesFor(node, p, rules, cmd))
	return p, err
}

// Offline restore is allowed only for the same grant recorded by this host.
// A lease or a fresh change always needs an unexpired controller signature.
func Verify(node, instance, pin string, p *spec.HostPermit, rules []spec.FirewallRule, cmd *spec.IngressCommand, now time.Time, known bool) bool {
	if p == nil || instance == "" || p.Instance != instance || p.Generation < 0 || len(p.Peer) != 64 || p.Until > now.Unix()+75 ||
		((!known || cmd != nil) && p.Until <= now.Unix()) {
		return false
	}
	return identity.VerifyProof(pin, p.Public, p.Signature, bytesFor(node, p, rules, cmd))
}

func Challenge(instance, nonce string) []byte {
	return []byte("HopAxis node to host channel v1\x00" + instance + "\x00" + nonce)
}
