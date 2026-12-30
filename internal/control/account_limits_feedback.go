package control

import (
	"database/sql"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A missed series cannot prove low utilization. Hold the last decision and
// require clean observations after a restart, counter reset or long silence.
const accountSampleTTL = 15 * time.Second

type accountFeedback struct {
	pool      string
	entries   []string
	sample    spec.AccountSample
	at, start time.Time
	baseline  uint64
}

func (p *accountPool) cap() uint64 {
	if len(p.nodes) == 0 {
		return 0
	}
	rate := 0
	if p.state.Limited && p.rule.Dynamic != nil {
		rate = p.rule.Dynamic.LimitMbps
	}
	if p.state.PausedSince != "" {
		if p.rule.OverMbps == 0 {
			return 0
		}
		rate = selfMinLimit(rate, p.rule.OverMbps)
	}
	if rate == 0 {
		return 0
	}
	return max(1, uint64(rate)*125000/uint64(len(p.nodes)))
}

func (p *accountPool) instruction(id string) spec.AccountLimit {
	return spec.AccountLimit{AccountThresholds: p.rule.AccountThresholds, MaxIPs: p.rule.MaxIPs, MaxConnections: p.rule.MaxConnections, Pool: p.nodes[id].pool, Entries: slices.Clone(p.nodes[id].entries), Paused: p.state.PausedSince != "" && p.rule.OverMbps == 0, BytesPerSecond: p.cap()}
}

func (p *accountPool) confirmed(f *accountFeedback, now time.Time) bool {
	return !f.at.IsZero() && !now.Before(f.at) && now.Sub(f.at) <= accountSampleTTL && f.sample.AccountThresholds == p.rule.AccountThresholds && f.sample.Paused == (p.state.PausedSince != "" && p.rule.OverMbps == 0 || p.rule.expired(now)) && f.sample.BytesPerSecond == p.cap() && f.sample.MaxIPs == p.rule.MaxIPs && f.sample.MaxConnections == p.rule.MaxConnections
}

func (p *accountPool) restartWindow() {
	for _, f := range p.nodes {
		f.start = time.Time{}
	}
}

// Observe non-overlapping per-Node windows. Sum rates over the actual
// heartbeat intervals instead of assuming a clock shared with each Node.
func (p *accountPool) observe(id string, s spec.AccountSample, now time.Time) bool {
	f := p.nodes[id]
	if s.Epoch == "" || s.Entries != len(f.entries) {
		if !f.at.IsZero() {
			p.restartWindow()
		}
		f.at = time.Time{}
		return false
	}
	if !f.at.IsZero() && (!now.After(f.at) || now.Sub(f.at) > accountSampleTTL || s.Epoch != f.sample.Epoch || s.Bytes < f.sample.Bytes) {
		p.restartWindow()
	}
	f.sample, f.at = s, now
	d := p.rule.Dynamic
	if d == nil || p.rule.expired(now) || p.state.PausedSince != "" && p.rule.OverMbps == 0 || len(p.unsupported) > 0 || !p.confirmed(f, now) {
		f.start = time.Time{}
		return false
	}
	seconds := d.TriggerSeconds
	if p.state.Limited {
		seconds = d.ReleaseSeconds
	}
	var mbps float64
	ready, complete := true, true
	for _, n := range p.nodes {
		if !p.confirmed(n, now) {
			p.restartWindow()
			return false
		}
		if n.start.IsZero() {
			ready = false
			continue
		}
		elapsed := n.at.Sub(n.start)
		if elapsed < time.Duration(seconds)*time.Second {
			complete = false
			continue
		}
		mbps += float64(n.sample.Bytes-n.baseline) / 125000 / elapsed.Seconds()
	}
	if ready && !complete {
		return false
	}
	// Start the window only after all Nodes have confirmed the policy. A
	// late first report must never pull earlier traffic into that window.
	for _, n := range p.nodes {
		n.start, n.baseline = n.at, n.sample.Bytes
	}
	if !ready {
		return false
	}
	p.mbps, p.windowAt = mbps, now
	if !p.state.Limited && mbps >= float64(d.TriggerMbps) || p.state.Limited && now.Unix() >= p.state.RecoverAfter && mbps <= float64(d.ReleaseMbps) {
		p.state.Limited = !p.state.Limited
		if p.state.Limited {
			p.state.RecoverAfter = now.Add(time.Duration(p.rule.Cooldown) * time.Second).Unix()
		}
		// Wait until the new cap is acknowledged before measuring recovery.
		p.restartWindow()
		return true
	}
	return false
}

func (s *Server) accountLimitExchange(tx *sql.Tx, r spec.Report, reply *spec.Reply, diverged bool, now time.Time, d deployment, fresh bool) error {
	// Never replay a product assignment to an older, re-enrolled node
	// that cannot apply its product policy.
	if reply.Target != nil && !slices.Contains(r.Status.Drivers, spec.AccountPolicyFeature) && slices.ContainsFunc(reply.Target.Listeners, spec.Listener.UsesProductRate) {
		reply.Target = nil
	}
	var batch *spec.Batch
	if fresh {
		batch = r.Batch
	}
	a, err := s.accountRuntime(tx, now, d, batch, false)
	if err != nil {
		return err
	}
	capable := !diverged && slices.Contains(r.Status.Drivers, spec.AccountLimitFeature)
	if capable {
		if slices.Contains(r.Status.Drivers, spec.AccountPolicyFeature) {
			reply.Features = append(reply.Features, spec.AccountPolicyFeature)
		}
		reply.Features = append(reply.Features, spec.AccountLimitFeature)
	}
	id := r.Status.ID
	ps := a.byNode[id]
	if len(ps) == 0 {
		return nil
	}
	samples := map[string]spec.AccountSample{}
	if capable && r.Status.Error == "" && r.AccountLimits != nil {
		if len(r.AccountLimits.Pools) > spec.MaxServices {
			return problem(400, "账户限速上报超出限制")
		}
		for _, sample := range r.AccountLimits.Pools {
			if _, ok := samples[sample.Pool]; ok || len(sample.Pool) > 128 || len(sample.Epoch) > 128 || sample.IPs < 0 || sample.Connections < sample.IPs || sample.Connections > 36864 || sample.Confirmed < 0 || sample.Confirmed > sample.Connections {
				return problem(400, "账户限速上报格式无效")
			}
			samples[sample.Pool] = sample
		}
	}
	for _, p := range ps {
		if q := p.rule.QuotaBytes; q > 0 && p.state.PausedSince == "" && p.used() >= q-q/10 && reply.Communication != nil {
			reply.Communication.Priority = true
		}
		if p.observe(id, samples[p.nodes[id].pool], now) {
			if err := p.save(tx); err != nil {
				return err
			}
			for node := range p.nodes {
				persist.Notify(tx, "task", node)
			}
			action := "account_rate_release"
			if p.state.Limited {
				action = "account_rate_limit"
			}
			if err := audit(tx, "system", action, p.rule.Account); err != nil {
				return err
			}
		}
		if capable {
			rule := p.instruction(id)
			if !p.rule.supported(r.Status) {
				// A downgraded entry cannot silently provide unlimited sessions.
				rule.AccountThresholds = spec.AccountThresholds{}
				rule.Paused = true
				rule.MaxIPs, rule.MaxConnections, rule.BytesPerSecond = 0, 0, 0
			}
			reply.AccountLimits = append(reply.AccountLimits, rule)
		}
	}
	return nil
}
