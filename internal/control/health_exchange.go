package control

import (
	"database/sql"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type healthHandler struct {
	admit  func(*Server, *sql.Tx, string, healthJob, *healthBook) (bool, error)
	result func(*Server, *sql.Tx, string, healthJob, spec.HealthResult, *healthBook) error
}

var healthHandlers = map[string]healthHandler{}

func (s *Server) healthTick(now int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.appEnabled("observe") {
		return
	}
	remaining := 64
	for id, when := range s.health.next {
		if when > now || s.carrierMember(id) {
			continue
		}
		if remaining == 0 {
			return
		}
		remaining--
		var at int64
		var running bool
		err := s.db.Update(func(tx *sql.Tx) error {
			b, e := readHealth(tx, id)
			if e != nil {
				return e
			}
			if b.due() <= now {
				st, e := status(tx, id)
				if e != nil {
					return e
				}
				if e = s.healthAdvance(tx, id, st, &b, nil, nil, now); e != nil {
					return e
				}
			}
			at, running = b.due(), b.Active != nil
			return nil
		})
		if err == nil {
			s.health.memo(id, at, running)
		} else {
			s.journal.failure("health")
			s.health.set(id, now+2)
		}
	}
}
func (s *Server) healthExchange(tx *sql.Tx, node string, r spec.Report, reply *spec.Reply) error {
	if !slices.Contains(r.Status.Drivers, spec.HealthFeature) {
		return nil
	}
	reply.Features = append(reply.Features, spec.HealthFeature)
	if slices.Contains(r.Status.Drivers, spec.CarrierFeature) {
		reply.Features = append(reply.Features, spec.CarrierFeature)
	}
	now := time.Now().Unix()
	if r.HealthChecks == nil && (s.carrierMember(node) || s.health.next[node] > now && !s.health.running[node]) {
		return nil
	}
	b, e := readHealth(tx, node)
	if e != nil {
		return e
	}
	// Only the last committed schedule is cached. An attempted change
	// clears this hint even if a later step in the heartbeat rolls back.
	s.health.memo(node, b.due(), b.Active != nil)
	st := r.Status
	st.Online = true
	return s.healthAdvance(tx, node, st, &b, r.HealthChecks, reply, now)
}

func (s *Server) healthAdvance(tx *sql.Tx, node string, st spec.NodeStatus, b *healthBook, report *spec.HealthReport, reply *spec.Reply, now int64) error {
	dirty := false
	var answer spec.HealthCommand
	if report != nil && report.Manifest != nil {
		incoming := *report.Manifest
		if !healthManifestValid(incoming) {
			incoming = spec.HealthManifest{State: "invalid"}
		}
		answer.Known = incoming.Fingerprint()
		if b.Authority == "" || answer.Known != b.Manifest.Fingerprint() {
			for i := range b.Checks {
				c := &b.Checks[i]
				was := b.permits(c.healthCheckSpec)
				if was != (incoming.State == "ready" && incoming.Policy.PermitsService(c.Managed, c.Endpoint)) {
					if e := clearHealthAlert(tx, node, *c); e != nil {
						return e
					}
					c.invalidate(node)
					// Replacing a local allow list never re-enables a check.
					c.Enabled = false
				}
			}
			b.Version++
			b.Manifest = incoming
			b.Authority = identity.Random()
			dirty = true
			if len(b.Checks)+len(b.Queue) > 0 {
				if e := audit(tx, "node:"+node, "health_permission", incoming.State+"/"+answer.Known); e != nil {
					return e
				}
			}
		}
	}
	unavailable := ""
	if !slices.Contains(st.Drivers, spec.HealthFeature) {
		unavailable = "unsupported"
	} else if !st.Online || st.Diverged {
		unavailable = "no_report"
	}
	if reply != nil && (reply.Target != nil || reply.Kernels != nil || reply.Maintenance != nil || reply.Probe != nil) {
		unavailable = "busy"
	}
	if a := b.Active; a != nil {
		allowed, e := s.healthAdmit(tx, node, *a, b)
		if e != nil {
			return e
		}
		var completed *spec.HealthResult
		cause := unavailable
		if now >= a.Task.Expires {
			cause = "no_report"
		}
		if !allowed {
			cause = "authorization"
		}
		if cause != "" {
			completed = &spec.HealthResult{ID: a.Task.ID, State: "unavailable", Code: cause}
		} else if report != nil && report.Result != nil && report.Result.ID == a.Task.ID {
			completed = report.Result
		}
		if completed != nil {
			if e = s.healthComplete(tx, node, b, *a, *completed, now); e != nil {
				return e
			}
			if completed.State != "running" || a.Task.Scope == "service" {
				b.Active = nil
			}
			dirty = true
		}
	}
	if b.Active == nil && unavailable != "busy" && !s.carrierMember(node) {
		for len(b.Queue) > 0 && b.Active == nil {
			j := b.Queue[0]
			b.Queue = b.Queue[1:]
			dirty = true
			allowed, e := s.healthAdmit(tx, node, j, b)
			if e != nil {
				return e
			}
			cause := unavailable
			if !allowed {
				cause = "authorization"
			} else if j.Task.Expires <= now {
				cause = "expired"
			}
			if cause != "" {
				if e = s.healthComplete(tx, node, b, j, spec.HealthResult{ID: j.Task.ID, State: "unavailable", Code: cause}, now); e != nil {
					return e
				}
				continue
			}
			b.Active = &j
		}
		if b.Active == nil {
			for {
				var c *healthCheck
				for i := range b.Checks {
					current := &b.Checks[i]
					if current.Enabled && (current.Managed == "" || b.ManagedAfter <= now) && current.Next <= now && (c == nil || current.Next < c.Next) {
						c = current
					}
				}
				if c == nil {
					break
				}
				cause := unavailable
				if !b.permits(c.healthCheckSpec) {
					cause = "authorization"
				}
				if cause == "" && c.Managed != "" {
					allowed, e := managedHealthAllowed(tx, node, c.healthCheckSpec)
					if e != nil {
						return e
					}
					if !allowed {
						cause = "authorization"
					}
				}
				var protected []string
				if cause == "" {
					var e error
					protected, e = s.healthProtected(tx)
					if e != nil {
						return e
					}
					if healthEndpointProtected(c.Endpoint, protected) {
						cause = "authorization"
					}
				}
				task := spec.HealthTask{ID: identity.Random(), Scope: "service", Policy: b.Manifest.Fingerprint(), TimeoutMS: c.TimeoutMS,
					Managed: c.Managed, Endpoint: c.Endpoint, Expected: c.Expected, Expires: now + 35 + int64(c.TimeoutMS/1000), Protected: protected}
				j := healthJob{Task: task, Check: c.ID, Binding: c.Config, Manual: c.Requested}
				c.Requested = false
				dirty = true
				if cause != "" {
					c.record(now, j, spec.HealthResult{State: "unavailable", Code: cause})
					if e := emitHealthSample(tx, node, *c); e != nil {
						return e
					}
					continue
				}
				if c.Managed != "" {
					b.ManagedAfter = now + 10
				}
				b.Active = &j
				break
			}
		}
		if b.Active != nil && reply == nil {
			persist.Notify(tx, "task", node)
		}
	}
	if b.Active != nil && reply != nil {
		if b.Active.Issued == 0 {
			if b.Active.Task.Scope == "station" || b.Active.Task.Scope == "iperf3" {
				if e := stationProgress(s, tx, node, *b.Active, spec.HealthResult{State: "issued"}, b); e != nil {
					return e
				}
			}
			b.Active.Issued = now
			if b.Active.Task.Managed != "" {
				b.ManagedAfter = now + 10
			}
			if b.Active.Task.Scope == "public" {
				protected, e := s.healthProtected(tx)
				if e != nil {
					return e
				}
				b.Active.Task.Protected = protected
			}
			if b.Active.Task.Scope == "rule" {
				if e := diagnosisProgress(tx, *b.Active, spec.HealthResult{State: "issued"}); e != nil {
					return e
				}
			}
			dirty = true
		}
		task := b.Active.Task
		answer.Task = &task
	}
	if reply != nil && (answer.Known != "" || answer.Task != nil) {
		reply.HealthChecks = &answer
	}
	if dirty {
		return b.save(tx, s, node)
	}
	return nil
}

func (s *Server) healthAdmit(tx *sql.Tx, node string, j healthJob, b *healthBook) (bool, error) {
	if j.Task.Scope != "rule" && j.Task.Policy != b.Manifest.Fingerprint() {
		return false, nil
	}
	if j.Task.Scope == "service" {
		c := b.find(j.Check)
		if c == nil || !c.Enabled || c.Config != j.Binding || c.Managed != j.Task.Managed || c.Endpoint != j.Task.Endpoint || !b.permits(c.healthCheckSpec) {
			return false, nil
		}
		if c.Managed != "" {
			if ok, e := managedHealthAllowed(tx, node, c.healthCheckSpec); e != nil || !ok {
				return false, e
			}
		}
		hosts, e := s.healthProtected(tx)
		return !healthEndpointProtected(c.Endpoint, hosts), e
	}
	if h := healthHandlers[j.Task.Scope]; h.admit != nil {
		return h.admit(s, tx, node, j, b)
	}
	return false, nil
}
func (s *Server) healthComplete(tx *sql.Tx, node string, b *healthBook, j healthJob, r spec.HealthResult, now int64) error {
	if j.Task.Scope != "public" {
		r.DNS = ""
	}
	if j.Task.Scope != "service" {
		if h := healthHandlers[j.Task.Scope]; h.result != nil {
			return h.result(s, tx, node, j, r, b)
		}
		return nil
	}
	c := b.find(j.Check)
	if c == nil || c.Config != j.Binding || !c.Enabled {
		return nil
	}
	web := c.Endpoint.Kind == "http" || c.Endpoint.Kind == "https"
	valid := r.LatencyMS >= 0 && r.LatencyMS <= int64(c.TimeoutMS)+2000 && len(r.Hops) == 0 && r.Region == "" && r.Bytes == 0 && r.DurationMS == 0
	switch r.State {
	case "ok":
		valid = valid && r.Code == "reachable" && r.HTTP == c.Expected
	case "failed":
		valid = valid && (r.Code == "status" && web && r.HTTP != c.Expected && r.HTTP >= 100 && r.HTTP <= 599 || r.HTTP == 0 && slices.Contains([]string{"timeout", "network", "refused", "certificate"}, r.Code) && (r.Code != "certificate" || c.Endpoint.Kind == "https"))
	case "unavailable":
		valid = valid && r.HTTP == 0 && slices.Contains([]string{"cancelled", "unsupported", "permission", "family", "no_report", "authorization", "busy", "expired"}, r.Code)
	default:
		valid = false
	}
	if !valid {
		r = spec.HealthResult{State: "unavailable", Code: "invalid"}
	}
	c.record(now, j, r)
	if e := emitHealthSample(tx, node, *c); e != nil {
		return e
	}
	if transition := c.History[len(c.History)-1].Transition; transition != "" {
		return audit(tx, "node:"+node, "health_"+transition, c.ID+"/"+j.Task.ID+"/"+r.Code)
	}
	return nil
}
