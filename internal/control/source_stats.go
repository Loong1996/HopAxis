package control

import (
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/hostguard"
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
	daily          map[sourceRecord]sourceCounters
	days           int
	kernel         bool
	kernelEntries  map[string]map[string]bool
	kernelTickets  map[string]time.Time
	expires        int64
	change         uint64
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
	a.clear()
}
func (a *sourceStats) clear() {
	a.daily, a.kernelEntries, a.kernelTickets = nil, nil, nil
	a.days, a.kernel, a.expires = 0, false, 0
	a.change++
	a.session = ""
	a.tickets, a.records, a.listeners = nil, nil, nil
	a.owners, a.ticketRevision = sourceOwners{}, nil
	a.limitedAt, a.revision, a.gapAt = 0, 0, 0
}

func (a *sourceStats) prune(hour int64) {
	if a.expires > 0 && hour >= a.expires {
		a.clear()
		return
	}
	dailyCutoff := (hour/24 - int64(a.days)) * 24
	for k := range a.daily {
		if k.hour <= dailyCutoff {
			delete(a.daily, k)
		}
	}
	cutoff := hour - int64(a.hours)
	for k := range a.records {
		if k.hour <= cutoff {
			delete(a.records, k)
		}
	}
	cutoff = min(cutoff, dailyCutoff+23)
	if a.gapAt <= cutoff {
		a.gapAt = 0
	}
	if a.limitedAt <= cutoff {
		a.limitedAt = 0
	}
}

func (a *sourceStats) add(key sourceRecord, rx, tx uint64) {
	merge := func(rows map[sourceRecord]sourceCounters, k sourceRecord, limit int) {
		v, exists := rows[k]
		if !exists && len(rows) >= limit || ^v.RX < rx || ^v.TX < tx {
			a.limitedAt = key.hour
			return
		}
		rows[k] = sourceCounters{RX: v.RX + rx, TX: v.TX + tx}
	}
	merge(a.records, key, maxSourceRecords)
	if a.days > 0 {
		if a.daily == nil {
			a.daily = map[sourceRecord]sourceCounters{}
		}
		day := key
		day.hour = key.hour / 24 * 24
		merge(a.daily, day, 4*maxSourceRecords)
	}
}

// Called under Server.mu only after a successful, authenticated exchange.
// Never let this optional diagnostic interfere with deploying a revision.
func (s *Server) sourceExchange(r spec.Report, reply *spec.Reply) {
	if !slices.Contains(r.Status.Drivers, spec.SourceFeature) {
		a := &s.sources
		a.mu.Lock()
		delete(a.tickets, r.Status.ID)
		delete(a.kernelTickets, r.Status.ID)
		delete(a.ticketRevision, r.Status.ID)
		a.mu.Unlock()
		return
	}
	a := &s.sources
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.expires > 0 && time.Now().Unix()/3600 >= a.expires {
		a.clear()
	}
	if a.session == "" || !s.appEnabled("sources") {
		return
	}
	id := r.Status.ID
	if s.heartbeat != nil && s.heartbeat.entries != nil && !s.heartbeat.entries[id] {
		delete(a.tickets, id)
		delete(a.ticketRevision, id)
		delete(a.kernelTickets, id)
		return
	}
	kernel := a.kernel && slices.Contains(r.Status.Drivers, hostguard.Conntrack) && r.Status.Error == "" && reply.Target == nil
	previousKernel := time.Now().Before(a.kernelTickets[id])
	if kernel {
		reply.Features = append(reply.Features, hostguard.Conntrack)
		if a.kernelTickets == nil {
			a.kernelTickets = map[string]time.Time{}
		}
		a.kernelTickets[id] = time.Now().Add(15 * time.Second)
	} else {
		delete(a.kernelTickets, id)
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
		a.kernelEntries = map[string]map[string]bool{}
		for _, l := range cur.Plan.Listeners {
			if l.Role != "entry" {
				continue
			}
			if a.listeners[l.NodeID] == nil {
				a.listeners[l.NodeID] = make(map[string]string)
			}
			a.listeners[l.NodeID][l.ID] = l.ServiceID
			if l.Driver == "iptables" || l.Driver == "nftables" {
				if a.kernelEntries[l.NodeID] == nil {
					a.kernelEntries[l.NodeID] = map[string]bool{}
				}
				a.kernelEntries[l.NodeID][l.ID] = true
			}
		}
		a.revision = s.heartbeat.revision
	}
	hour := time.Now().Unix() / 3600
	if b.Limited {
		a.limitedAt = hour
	}
	for _, row := range b.Rows {
		svc := a.listeners[id][row.Listener]
		if a.kernelEntries[id][row.Listener] && (!kernel || !previousKernel) {
			a.gapAt = hour
			continue
		}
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
		a.add(key, row.RX, row.TX)
	}
}
