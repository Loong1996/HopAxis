package control

import (
	"database/sql"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type carrierRuntime struct {
	active *carrierFlight
	ticket *carrierReview
	next   int64
}
type carrierFlight struct {
	summary    carrierSummary
	commands   map[string]spec.CarrierCommand
	last       map[string]time.Time
	triggered  bool
	checkpoint time.Time
}
type carrierReview struct {
	Session, Token string
	Until          time.Time
	Command        carrierRequest
}
type carrierStep struct {
	Node  string `json:"node"`
	Phase string `json:"phase"`
	Code  string `json:"code,omitempty"`
}
type carrierSummary struct {
	ID          string            `json:"id"`
	Branch      string            `json:"branch"`
	Signature   string            `json:"signature"`
	Revision    int64             `json:"revision"`
	Mode        string            `json:"mode"`
	Protocol    string            `json:"protocol"`
	Transport   string            `json:"transport"`
	Profile     spec.SpeedProfile `json:"profile"`
	Bytes       int               `json:"bytes_per_direction"`
	Created     time.Time         `json:"created"`
	Expires     time.Time         `json:"expires"`
	Finished    *time.Time        `json:"finished,omitempty"`
	Status      string            `json:"status"`
	Steps       []carrierStep     `json:"steps"`
	Code        string            `json:"code,omitempty"`
	HandshakeMS int64             `json:"handshake_ms"`
	Upload      *spec.Throughput  `json:"upload,omitempty"`
	Download    *spec.Throughput  `json:"download,omitempty"`
}

func (q carrierRequest) summary(branch carrierBranch, now time.Time) (carrierSummary, error) {
	if q.Mode == "probe" {
		q.Profile = spec.SpeedProfile{Mbps: 1, Seconds: 1}
	}
	sample := spec.CarrierCommand{Mode: q.Mode, Protocol: q.Protocol, Profile: q.Profile}
	amount, _, e := sample.Budget()
	if e != nil {
		if e == spec.ErrCarrierPermit {
			return carrierSummary{}, problem(422, "请核对承载协议和模式，TCP 不超过 100 Mbit/s，UDP 不超过 50 Mbit/s")
		}
		return carrierSummary{}, problem(422, e.Error())
	}
	if q.Profile.Extended() && !branch.LongSpeed {
		return carrierSummary{}, problem(409, "超过 5 秒需升级全部承载节点")
	}
	if branch.Path.Protocol != "both" && branch.Path.Protocol != q.Protocol {
		return carrierSummary{}, problem(422, "请核对承载协议、速率与时长，TCP 不超过 100 Mbit/s，UDP 不超过 50 Mbit/s")
	}
	if q.Mode == "probe" {
		amount = 0
	}
	summary := carrierSummary{ID: identity.Random(), Branch: branch.ID, Signature: branch.Signature, Revision: q.Revision, Mode: q.Mode, Protocol: q.Protocol,
		Transport: branch.Transport, Profile: q.Profile, Bytes: amount, Created: now, Expires: now.Add(q.Profile.Lease(38 * time.Second)), Status: "preparing"}
	for _, n := range branch.Path.Nodes {
		summary.Steps = append(summary.Steps, carrierStep{Node: n.ID, Phase: "pending"})
	}
	return summary, nil
}

// Create single-run relay and FXP credentials. These only live in memory;
// the store keeps neither command payloads nor transient server keys.
func prepareCarrierSecrets(plan *spec.Plan) error {
	secrets := map[string]relaySecret{}
	links := map[string]string{}
	tunnel := func(t *spec.Tunnel) error {
		if t == nil || t.WireGuardCarrier() {
			return nil
		}
		if t.RelayID == "" {
			return spec.ErrCarrierPermit
		}
		t.ServerName = "relay.hopaxis.internal"
		secret, ok := secrets[t.RelayID]
		if !ok {
			ca, e := identity.Authority("HopAxis temporary carrier")
			if e != nil {
				return e
			}
			cert, e := ca.Server(t.ServerName, t.ServerName)
			if e != nil {
				return e
			}
			secret = relaySecret{ca.Cert, cert, identity.Random(), identity.Random()}
			secrets[t.RelayID] = secret
		}
		t.Username, t.Password = secret.Username, secret.Password
		if t.Endpoint == "" {
			t.Cert, t.Key = secret.Server.Cert, secret.Server.Key
		} else {
			t.CA = secret.CA
		}
		return nil
	}
	for i := range plan.Listeners {
		l := &plan.Listeners[i]
		if e := tunnel(l.Tunnel); e != nil {
			return e
		}
		for k := range l.RelayChain {
			if e := tunnel(&l.RelayChain[k]); e != nil {
				return e
			}
		}
		if l.FXP != nil {
			id := l.FXP.LinkID
			if id == "" {
				return spec.ErrCarrierPermit
			}
			if links[id] == "" {
				links[id] = identity.Hash(identity.Random() + identity.Random() + identity.Random())
			}
			l.FXP.Key = links[id]
		}
	}
	return nil
}

func newCarrierFlight(tx *sql.Tx, branch carrierBranch, summary carrierSummary) (*carrierFlight, error) {
	p := branch.Path
	var plan spec.Plan
	if p.Driver != "native" {
		var e error
		plan, e = planner.CarrierPlan(p, summary.ID, summary.Protocol, branch.version)
		if e != nil {
			return nil, problem(409, "无法为所选承载建立独立路径，请检查本机许可与模板组合")
		}
		var nodes []string
		for _, point := range p.Nodes {
			nodes = append(nodes, point.ID)
		}
		if e = checkGOSTWGPeers(tx, plan, nodes); e != nil {
			return nil, e
		}
		if e = prepareCarrierSecrets(&plan); e != nil {
			return nil, e
		}
	}
	summary.Steps = slices.Clone(summary.Steps)
	run := &carrierFlight{summary: summary, commands: map[string]spec.CarrierCommand{}, last: map[string]time.Time{}}
	secret := identity.Random() + identity.Random()
	for i, member := range p.Nodes {
		id := member.ID
		a, _, e := heartbeatAssignment(tx, id, healthNever)
		if e != nil {
			return nil, e
		}
		b, e := readHealth(tx, id)
		if e != nil {
			return nil, e
		}
		if b.Active != nil || len(b.Queue) > 0 {
			return nil, problem(409, "参与主机已有服务检查，请等待结束后重试")
		}
		c := spec.CarrierCommand{ID: summary.ID, Path: p.Digest(), WGVersion: branch.version, Mode: summary.Mode, Profile: summary.Profile, Protocol: summary.Protocol, Expires: summary.Expires,
			Generation: a.Generation, Operation: a.Operation, Listeners: planner.CarrierListeners(plan, id)}
		if i == 0 || i == len(p.Nodes)-1 {
			c.Secret = secret
		}
		run.commands[id] = c
	}
	return run, nil
}
func (s *Server) carrierMember(id string) bool {
	run := s.carrier.active
	if run == nil {
		return false
	}
	_, ok := run.commands[id]
	return ok
}
func (f *carrierFlight) accept(id string, v spec.CarrierResult) string {
	if v.ID != f.summary.ID {
		return ""
	}
	i := slices.IndexFunc(f.summary.Steps, func(s carrierStep) bool { return s.Node == id })
	if i < 0 {
		return "invalid"
	}
	step := &f.summary.Steps[i]
	last := len(f.summary.Steps) - 1
	if step.Phase == "done" {
		return ""
	}
	if v.Phase == "failed" {
		step.Phase = "failed"
		step.Code = "runtime"
		if slices.Contains([]string{"runtime", "permission", "not_ready", "connection", "timeout", "cancelled", "expired", "interrupted", "empty"}, v.Code) {
			step.Code = v.Code
		}
		return step.Code
	}
	if v.Code != "" || v.HandshakeMS < 0 || v.HandshakeMS > 38000 || i != 0 && v.HandshakeMS != 0 {
		return "invalid"
	}
	switch v.Phase {
	case "ready":
		if v.Upload != nil || v.Download != nil || step.Phase == "running" {
			return "invalid"
		}
		step.Phase = "ready"
		if !f.triggered && !slices.ContainsFunc(f.summary.Steps, func(v carrierStep) bool { return v.Phase != "ready" }) {
			f.triggered = true
			f.summary.Status = "running"
		}
		return ""
	case "running", "done":
		if !f.triggered || i != 0 && i != last {
			return "invalid"
		}
	default:
		return "invalid"
	}
	if f.summary.Mode == "probe" {
		if v.Upload != nil || v.Download != nil {
			return "invalid"
		}
	} else if v.Upload != nil || v.Download != nil || v.Phase == "done" {
		q := spec.ProbeCommand{Kind: f.summary.Protocol + "-rate", Receive: i == last, Speed: &spec.SpeedBinding{Profile: &f.summary.Profile}}
		old := spec.ProbeResult{Status: step.Phase}
		if i == last {
			old.Upload = f.summary.Upload
		} else {
			old.Download = f.summary.Download
		}
		r := spec.ProbeResult{Status: v.Phase, Upload: v.Upload, Download: v.Download}
		if !validSpeedResult(q, old, r) {
			return "invalid"
		}
		if i == last {
			f.summary.Upload = v.Upload
		} else {
			f.summary.Download = v.Download
		}
	}
	step.Phase = v.Phase
	if i == 0 {
		f.summary.HandshakeMS = v.HandshakeMS
	}
	if f.summary.Steps[0].Phase == "done" && f.summary.Steps[last].Phase == "done" {
		if f.summary.Mode == "speed" && (f.summary.Upload == nil || f.summary.Download == nil) {
			return "invalid"
		}
		return "ok"
	}
	return ""
}
func (s *Server) carrierExchange(r spec.Report, reply *spec.Reply, peer string, now time.Time) {
	node := r.Status.ID
	if !s.appEnabled("observe") {
		return
	}
	capable := slices.Contains(r.Status.Drivers, spec.CarrierFeature)
	f := s.carrier.active
	if f == nil {
		return
	}
	c, ok := f.commands[node]
	if !ok {
		return
	}
	abort := func(reason string) { _ = s.finishCarrier(reason, now) }
	if !capable || c.Profile.Extended() && !slices.Contains(r.Status.Drivers, spec.LongSpeedFeature) || r.Applied != c.Generation || r.Operation != c.Operation || reply.Target != nil || r.Status.Error != "" || reply.Probe != nil ||
		reply.Maintenance != nil || reply.Kernels != nil || reply.HealthChecks != nil && reply.HealthChecks.Task != nil || reply.Plugin != nil && reply.Plugin.Command != nil {
		abort("changed")
		return
	}
	if !now.Before(c.Expires) {
		abort("timeout")
		return
	}
	if m := r.HealthChecks; m != nil && m.Manifest != nil && !slices.ContainsFunc(m.Manifest.Policy.Carriers, func(p spec.CarrierPath) bool { return p.Digest() == c.Path }) {
		abort("permission")
		return
	}
	f.last[node] = now
	started := f.triggered
	if r.Carrier != nil {
		if outcome := f.accept(node, *r.Carrier); outcome != "" {
			abort(outcome)
			return
		}
	}
	if !started && f.triggered {
		s.wakeNode(f.summary.Steps[0].Node)
	}
	if node == f.summary.Steps[0].Node {
		c.Start = f.triggered
	}
	if len(c.Listeners) > 0 {
		a := spec.Assignment{Listeners: slices.Clone(c.Listeners)}
		if e := s.issueStreamMaterial(s.db, &a, peer); e != nil {
			abort("certificate")
			return
		}
		if c.Protocol == "udp" {
			// Nginx only protects TCP branches with TLS. A UDP diagnostic
			// never needs the private key, certificate or server name.
			for i := range a.Listeners {
				if stream := a.Listeners[i].Stream; stream != nil && stream.Material != nil {
					stream.Material.PrivateKey, stream.Material.Certificate, stream.Material.ServerName = "", "", ""
				}
			}
		}
		c.Listeners = a.Listeners
	}
	reply.Carrier = &c
}
