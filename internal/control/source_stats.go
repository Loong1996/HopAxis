package control

import (
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const maxSourceRecords = 32768

type sourceKey struct {
	ip            netip.Addr
	node, service string
}
type sourceRecord struct {
	sourceKey
	hour  int64
	owner string
}
type sourceCounters struct {
	RX uint64 `json:"rx"`
	TX uint64 `json:"tx"`
}

type sourceStats struct {
	geo            geoCache
	gapAt          int64
	owners         sourceOwners
	ticketRevision map[string]int64
	mu             sync.Mutex
	session        string
	tickets        map[string]string
	records        map[sourceRecord]sourceCounters
	limitedAt      int64
	hours          int
	revision       int64
	listeners      map[string]map[string]string
}

func (a *sourceStats) stop() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.session = ""
	a.tickets, a.records, a.listeners = nil, nil, nil
	a.owners, a.ticketRevision = sourceOwners{}, nil
	a.limitedAt, a.revision, a.gapAt = 0, 0, 0
}

func (a *sourceStats) prune(hour int64) {
	cutoff := hour - int64(a.hours)
	for k := range a.records {
		if k.hour <= cutoff {
			delete(a.records, k)
		}
	}
	if a.gapAt <= cutoff {
		a.gapAt = 0
	}
	if a.limitedAt <= cutoff {
		a.limitedAt = 0
	}
}

// Called under Server.mu only after a successful, authenticated exchange.
// Never let this optional diagnostic interfere with deploying a revision.
func (s *Server) sourceExchange(r spec.Report, reply *spec.Reply) {
	if !slices.Contains(r.Status.Drivers, spec.SourceFeature) {
		return
	}
	a := &s.sources
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.session == "" || !s.appEnabled("sources") {
		return
	}
	id := r.Status.ID
	if s.heartbeat != nil && s.heartbeat.entries != nil && !s.heartbeat.entries[id] {
		delete(a.tickets, id)
		delete(a.ticketRevision, id)
		return
	}
	prev := a.tickets[id]
	if a.ticketRevision == nil {
		a.ticketRevision = map[string]int64{}
	}
	prevRevision := a.ticketRevision[id]
	if s.heartbeat != nil {
		a.ticketRevision[id] = s.heartbeat.revision
	}
	p := &spec.SourcePolicy{Session: a.session, Ticket: identity.Random()}
	reply.Sources, a.tickets[id] = p, p.Ticket
	b := r.Sources
	if b == nil {
		return
	}
	if prev == "" || b.Ticket != prev || len(b.Rows) > spec.MaxSourceRows || s.heartbeat == nil || prevRevision != s.heartbeat.revision {
		a.gapAt = time.Now().Unix() / 3600
		return
	}
	if a.listeners == nil || a.revision != s.heartbeat.revision {
		cur, err := current(s.db)
		if err != nil {
			return
		}
		a.owners, err = sourceOwnerIndex(s.db, cur)
		if err != nil {
			a.gapAt = time.Now().Unix() / 3600
			return
		}
		a.listeners = make(map[string]map[string]string)
		for _, l := range cur.Plan.Listeners {
			if l.Role != "entry" || l.Driver == "iptables" || l.Driver == "nftables" {
				continue
			}
			if a.listeners[l.NodeID] == nil {
				a.listeners[l.NodeID] = make(map[string]string)
			}
			a.listeners[l.NodeID][l.ID] = l.ServiceID
		}
		a.revision = s.heartbeat.revision
	}
	hour := time.Now().Unix() / 3600
	if b.Limited {
		a.limitedAt = hour
	}
	for _, row := range b.Rows {
		svc := a.listeners[id][row.Listener]
		ip, err := netip.ParseAddr(row.IP)
		if err != nil || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() || ip.Is4In6() || svc == "" ||
			row.RX > 1<<48 || row.TX > 1<<48 || row.RX+row.TX == 0 {
			a.gapAt = hour
			continue
		}
		owner, e := a.owners.account(s.db, svc, row.Listener, id)
		if e != nil {
			a.gapAt = hour
			continue
		}
		key := sourceRecord{sourceKey{ip, id, svc}, hour, owner}
		v, ok := a.records[key]
		if !ok && len(a.records) >= maxSourceRecords {
			a.limitedAt = hour
			continue
		}
		v.RX += row.RX
		v.TX += row.TX
		a.records[key] = v
	}
}
