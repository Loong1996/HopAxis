package control

import (
	"crypto/x509"
	"net"
	"net/http"
	"net/netip"
	"net/url"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Bots and internal adapters have no HTTP Host header. Start with approved
// endpoints, concrete certificate identities, public local interfaces and
// the registered management relays for every channel. Never resolve a
// caller-supplied Host or a customer-supplied name on the controller.
func (s *Server) selfManagementHosts(db persist.DB, c spec.Catalog, r *http.Request) ([]string, error) {
	var extra []string
	addURL := func(raw string) {
		if u, e := url.Parse(raw); e == nil && u.Hostname() != "" {
			extra = append(extra, u.Hostname())
		}
	}
	addURL(s.options.Advertise)
	if s.tls != nil {
		for _, cert := range s.tls.Certificates {
			leaf := cert.Leaf
			if leaf == nil && len(cert.Certificate) > 0 {
				leaf, _ = x509.ParseCertificate(cert.Certificate[0])
			}
			if leaf == nil {
				continue
			}
			extra = append(extra, leaf.DNSNames...)
			for _, ip := range leaf.IPAddresses {
				extra = append(extra, ip.String())
			}
		}
	}
	local, e := net.InterfaceAddrs()
	if e != nil {
		return nil, problem(409, "无法核对本机管理地址")
	}
	for _, addr := range local {
		if p, e := netip.ParsePrefix(addr.String()); e == nil && spec.PublicSelfIP(p.Addr()) {
			extra = append(extra, p.Addr().Unmap().String())
		}
	}
	if db != nil {
		policy, e := managementPolicies(db)
		if e != nil {
			return nil, e
		}
		extra = append(extra, selfRelayHosts(policy)...)
	}
	if r != nil {
		extra = append(extra, r.Host)
		if r.TLS != nil {
			extra = append(extra, r.TLS.ServerName)
		}
		if local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
			extra = append(extra, local.String())
		}
	}
	return planner.SelfProtectedHosts(c, extra...), nil
}
