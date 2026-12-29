package control

import (
	"net/netip"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/dnsupdate"
)

func (d dnsSource) matches(ip netip.Addr, family string) bool {
	return dnsupdate.Public(ip, family) && (!d.bind.IsValid() ||
		d.bind.BitLen() == ip.BitLen() && (d.bind.IsUnspecified() || d.bind == ip))
}

// Only an applied listener for the opposite address family is proof that
// the selected member lacks this family. A stale sample, a failed probe or
// a recovering address must never cause deletion.
func (d dnsSource) missingListener(family string) bool {
	return d.reason == "" && d.bind.IsValid() && d.bind.Is4() != (family == "A")
}

// Each address has its own observation window in all-address mode. Keep a
// disappeared address only during the grace period of its published path.
func (d dnsSource) observeAll(family string, r dnsupdate.Rule, prev []dnsMember, published []dnsAnswer, now time.Time) []dnsMember {
	prior := map[netip.Addr]dnsMember{}
	for _, m := range prev {
		prior[m.Address] = m
	}
	var out []dnsMember
	if d.reason == "" {
		for _, ip := range d.ips {
			if !d.matches(ip, family) {
				continue
			}
			single := d
			single.ips = []netip.Addr{ip}
			out = append(out, single.observe(family, r, prior[ip], published, now))
			delete(prior, ip)
		}
	}
	d.ips = nil
	for _, old := range prev {
		if _, ok := prior[old.Address]; ok && old.Eligible {
			if m := d.observe(family, r, old, published, now); m.Eligible {
				out = append(out, m)
			}
		}
	}
	if len(out) == 0 {
		out = append(out, d.observe(family, r, dnsMember{}, published, now))
	}
	return out
}

func (f *dnsFamily) observeSources(sources []dnsSource, family string, r dnsupdate.Rule, checked, now time.Time) {
	previous := map[string][]dnsMember{}
	// A controller outage must not count as continuous observation.
	if !now.Before(checked) && now.Sub(checked) <= 150*time.Second {
		for _, m := range f.Members {
			previous[m.Node] = append(previous[m.Node], m)
		}
	}
	f.Members = nil
	for _, d := range sources {
		prev := previous[d.node]
		if r.AllAddresses {
			f.Members = append(f.Members, d.observeAll(family, r, prev, f.Published, now)...)
			continue
		}
		var p dnsMember
		if len(prev) > 0 {
			p = prev[0]
		}
		f.Members = append(f.Members, d.observe(family, r, p, f.Published, now))
	}
}

func (f dnsFamily) answers(r dnsupdate.Rule, member string) []dnsAnswer {
	var selected []dnsAnswer
	seen := map[netip.Addr]bool{}
	add := func(m dnsMember) {
		if m.Eligible && (member == "" || member == m.Node) && !seen[m.Address] && len(selected) < max(1, r.MaxAnswers) {
			selected = append(selected, m.dnsAnswer)
			seen[m.Address] = true
		}
	}
	if r.NoFailback && member == "" {
		// Keep the member, but continue honoring its primary IP preferences.
		for _, a := range f.Published {
			for _, m := range f.Members {
				if m.Node == a.Node {
					add(m)
				}
			}
		}
	}
	for _, m := range f.Members {
		add(m)
	}
	return selected
}

func (f *dnsFamily) selectAnswers(sources []dnsSource, family string, r dnsupdate.Rule, checked, now time.Time) []dnsAnswer {
	f.observeSources(sources, family, r, checked, now)
	return f.answers(r, "")
}

type dnsChoice struct {
	member dnsSource
	next   map[string][]dnsAnswer
}

// Elect only one Node for the pair. A family retained by policy from an old
// member is not an active member and cannot win an election on grace alone.
func (x *dnsState) selectDNS(sources []dnsSource, now time.Time) dnsChoice {
	r := x.Rule
	choice := dnsChoice{next: map[string][]dnsAnswer{}}
	ready := map[string]bool{}
	for _, family := range r.Families() {
		f := x.Results[family]
		if r.SameMember {
			f.observeSources(sources, family, r, x.Checked, now)
			for _, m := range f.Members {
				if m.Eligible && (m.Healthy || x.ActiveMember == m.Node) {
					ready[m.Node] = true
				}
			}
		} else {
			choice.next[family] = f.selectAnswers(sources, family, r, x.Checked, now)
		}
		x.Results[family] = f
	}
	if r.SameMember {
		for _, d := range sources {
			if ready[d.node] && (!r.NoFailback || !ready[x.ActiveMember] || d.node == x.ActiveMember) {
				choice.member = d
				for _, family := range r.Families() {
					choice.next[family] = x.Results[family].answers(r, d.node)
				}
				break
			}
		}
	}
	return choice
}

func (f dnsFamily) healthy(next []dnsAnswer) bool {
	return slices.ContainsFunc(f.Members, func(m dnsMember) bool { return m.Healthy && slices.Contains(next, m.dnsAnswer) })
}

func answerIPs(next []dnsAnswer) []netip.Addr {
	ips := make([]netip.Addr, len(next))
	for i, a := range next {
		ips[i] = a.Address
	}
	return ips
}
