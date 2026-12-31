package control

import (
	"crypto"
	"errors"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/hostnet"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Sign only previously approved assignments and entry policies for an
// authenticated node. No panel/API endpoint exposes the signed objects.
func (s *Server) permitFirewall(id, peer string, r spec.Report, reply *spec.Reply, now time.Time) error {
	if reply.Target == nil && reply.Ingress == nil {
		return nil
	}
	instance := spec.FirewallInstance(r.Status.Drivers)
	if instance == "" {
		return nil
	}
	if s.tls == nil || len(s.tls.Certificates) == 0 {
		return errors.New("宿主机网络授权缺少签名证书")
	}
	key, _ := s.tls.Certificates[0].PrivateKey.(crypto.Signer)
	var err error
	if a := reply.Target; a != nil {
		a.Host, err = hostnet.Issue(key, id, instance, peer, a.Generation, spec.FirewallRules(a.Listeners), nil, now)
		if err != nil {
			return err
		}
	}
	if reply.Ingress != nil {
		reply.IngressHost, err = hostnet.Issue(key, id, instance, peer, r.Applied, nil, reply.Ingress, now)
	}
	return err
}
