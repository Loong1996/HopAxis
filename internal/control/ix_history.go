package control

import (
	"cmp"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A completed lease authenticates all three samples. Keep rotating egresses
// for a bounded overlap. A failed probe must not evict the latest good set.
const ixOverlap = 30 * time.Minute

type ixSeen struct {
	IP string `json:"ip"`
	At int64  `json:"at"`
}
type ixLane struct {
	proof          ixProof
	Next           time.Time
	Failures       int
	Issue          string
	Port, External int
}

func ixNumber(s string) bool { _, err := netip.ParseAddr(s); return err == nil }
func laneIndex(network string) int {
	if strings.HasPrefix(network, "udp") {
		return 1
	}
	return 0
}
func (v *ixState) lane() int {
	switch v.edge.Protocol {
	case "udp":
		return 1
	case "both":
		if v.lanes[1].Next.Before(v.lanes[0].Next) {
			return 1
		}
	}
	return 0
}
func (v *ixState) resetChecks() {
	v.probeAt = time.Time{}
	for i := range v.lanes {
		v.lanes[i].Next = time.Time{}
		v.lanes[i].Failures = 0
	}
}
func (v *ixState) scheduleLane(lane int, issue string, now time.Time) {
	l := &v.lanes[lane]
	v.issue, l.Issue = issue, issue
	if issue == "" {
		l.Failures = 0
		l.Next = now.Add(2 * time.Minute)
	} else {
		l.Failures = min(l.Failures+1, 1000000)
		l.Next = now.Add(min(time.Duration(l.Failures)*20*time.Second, 2*time.Minute))
	}
	v.probeAt = v.lanes[v.lane()].Next
}
func trimSeen(list []ixSeen, now int64) []ixSeen {
	if len(list) == 0 {
		return nil
	}
	list = slices.Clone(list)
	slices.SortFunc(list, func(a, b ixSeen) int {
		if d := cmp.Compare(b.At, a.At); d != 0 {
			return d
		}
		return strings.Compare(a.IP, b.IP)
	})
	out := list[:0]
	for _, x := range list {
		if x.At != list[0].At && now-x.At >= int64(ixOverlap/time.Second) {
			continue
		}
		if !slices.ContainsFunc(out, func(o ixSeen) bool { return o.IP == x.IP }) {
			out = append(out, x)
			if len(out) == spec.MaxIXPeers {
				break
			}
		}
	}
	return out
}
func (r *ixRecord) clearPeer() {
	r.Peer, r.TCP, r.UDP = nil, nil, nil
	r.FromKey, r.ToKey, r.PeerAt = "", "", 0
}
func (r *ixRecord) observe(network, from, to string, ips []string, now time.Time) {
	if from != r.FromKey || to != r.ToKey {
		r.clearPeer()
	}
	lane := &r.TCP
	if laneIndex(network) == 1 {
		lane = &r.UDP
	}
	list := slices.Clone(*lane)
	// A legacy union did not record transport. Keep it only for the overlap.
	if len(r.Peer) > 0 && len(r.TCP) == 0 && len(r.UDP) == 0 {
		for _, ip := range r.Peer {
			list = append(list, ixSeen{ip, r.PeerAt})
		}
	}
	for _, ip := range ips {
		list = append(list, ixSeen{ip, now.Unix()})
	}
	*lane = trimSeen(list, now.Unix())
	r.FromKey, r.ToKey, r.PeerAt = from, to, now.Unix()
	r.combine()
}
func (r *ixRecord) expire(now time.Time, proto string) {
	if len(r.TCP)+len(r.UDP) == 0 {
		return
	}
	before := len(r.TCP) + len(r.UDP)
	if proto == "tcp" {
		r.UDP = nil
	}
	if proto == "udp" {
		r.TCP = nil
	}
	for _, lane := range []*[]ixSeen{&r.TCP, &r.UDP} {
		l := *lane
		if len(l) > 1 && l[0].At != l[len(l)-1].At && now.Unix()-l[len(l)-1].At >= int64(ixOverlap/time.Second) {
			*lane = trimSeen(l, now.Unix())
		}
	}
	if len(r.TCP)+len(r.UDP) != before {
		r.combine()
	}
}
func (r *ixRecord) combine() {
	ips := make([]string, 0, len(r.TCP)+len(r.UDP))
	for _, lane := range [][]ixSeen{r.TCP, r.UDP} {
		for _, x := range lane {
			ips = append(ips, x.IP)
		}
	}
	slices.Sort(ips)
	r.Peer = slices.Compact(ips)
	if len(ips) == 0 {
		r.clearPeer()
	}
}
func ixEqualLane(a, b []ixSeen) bool {
	if len(a) != len(b) {
		return false
	}
	for i, x := range a {
		// Same current/overlap sets need no repeated deployments. Ordering
		// includes most-recent status so a rotation is persisted once.
		if x.IP != b[i].IP || (x.At == a[0].At) != (b[i].At == b[0].At) {
			return false
		}
	}
	return true
}

type ixContact struct {
	last               time.Time
	version, addresses string
	capable            bool
}

func (s *Server) ixContactStatus(st spec.NodeStatus, now time.Time) {
	x := &s.ix
	if len(x.byNode[st.ID]) == 0 {
		return
	}
	prev := x.contacts[st.ID]
	addrs := prev.addresses
	if r := st.Resources; r != nil {
		addrs = strings.Join(r.Addresses, ",") + "|" + strings.Join(r.Public, ",")
	}
	next := ixContact{now, st.Version, addrs, slices.Contains(st.Drivers, spec.IXFeature)}
	x.contacts[st.ID] = next
	if prev.version != next.version || prev.capable != next.capable || prev.addresses != addrs || now.Sub(prev.last) > 20*time.Second {
		s.ixRecheck(st.ID, now, nil, "")
	}
}
func (s *Server) ixRecheck(id string, now time.Time, listener *flowListener, network string) {
	triggered := false
	for _, v := range s.ix.byNode[id] {
		if listener != nil && (listener.Role != "transit" || v.edge.To != id || !slices.Contains(listener.from, v.edge.From) || v.edge.Protocol != "both" && v.edge.Protocol != network) {
			continue
		}
		if now.Before(v.triggerAt) {
			continue
		}
		v.triggerAt = now.Add(15 * time.Second)
		v.resetChecks()
		if listener == nil {
			v.dnsAt = time.Time{}
		}
		triggered = true
	}
	if triggered {
		s.ix.signal(false)
	}
}
