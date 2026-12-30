package node

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type powerAdapter interface {
	inspect(time.Time) spec.PowerReport
	powerOff(context.Context, spec.PowerChallenge) error
}
type powerRecord struct{ ID, Period, Reset, Outcome string }
type nodePower struct {
	nextRecovery    time.Time
	recoveryPending bool
	adapter         powerAdapter
	offer           *spec.PowerChallenge
	last            powerRecord
}

func (n *Node) loadPower() error {
	if l, err := n.recoveryLedger(); err == nil {
		n.power.recoveryPending = l.Pending != nil
	}
	n.power.adapter = localPower(n)
	if n.power.adapter == nil {
		return nil
	}
	e := persist.Load(n.db, spec.PowerFeature, &n.power.last)
	if errors.Is(e, sql.ErrNoRows) {
		return nil
	}
	return e
}
func (n *Node) powerReport(r *spec.Report, now time.Time) {
	n.advertiseRecovery(r, now)
	x := &n.power
	if x.adapter == nil || len(r.Status.Drivers) >= spec.MaxNodeCapabilities {
		return
	}
	r.Status.Drivers = append(r.Status.Drivers, spec.PowerFeature)
	if !n.negotiated(spec.PowerFeature) {
		return
	}
	p := x.adapter.inspect(now)
	if v, ok := n.meter.previous["host/"+p.Interface]; ok && !v.Unavailable && !v.Incomplete && !n.backlog && r.Status.MeterError == "" && r.Status.Error == "" {
		p.Sample = n.meter.when.Unix()
	}
	if x.offer != nil && x.offer.Expires > now.Unix() && x.offer.Boot == p.Boot && x.offer.Permit == p.Permit {
		if p.Sample > 0 && p.State == "eligible" && p.Interface == x.offer.Interface {
			p.Ready = x.offer.ID
		}
	}
	p.Receipt = x.last.ID
	p.Outcome = x.last.Outcome
	r.Power = &p
}
func (n *Node) powerReply(ctx context.Context, reply spec.Reply, now time.Time) error {
	n.pollRecovery(ctx, reply, now)
	x := &n.power
	if x.adapter == nil || !n.negotiated(spec.PowerFeature) {
		return nil
	}
	p := reply.Power
	ready := x.offer
	x.offer = nil
	if p == nil || reply.Diverged || reply.Target != nil || reply.Maintenance != nil || reply.Kernels != nil || reply.Plugin != nil && reply.Plugin.Command != nil || n.backlog || n.lastError != "" || n.batchError != "" || ctx.Err() != nil {
		return nil
	}
	grant := x.adapter.inspect(now)
	start, e := time.Parse(time.DateOnly, p.Period)
	if e != nil {
		return nil
	}
	end, e := time.Parse(time.DateOnly, p.Reset)
	if e != nil || now.Before(start) || !now.Before(end) || end.Sub(start) > 32*24*time.Hour ||
		p.Node != n.o.ID || p.Threshold < grant.Minimum || p.Threshold == 0 || p.Reading < p.Threshold || len(p.ID) != 26 ||
		grant.State != "eligible" || p.Interface != grant.Interface || p.Permit != grant.Permit || p.Boot != grant.Boot || p.Boot == "" ||
		p.Expires <= now.Unix() || p.Expires > now.Unix()+30 || p.Expires > end.Unix() || now.Sub(n.meter.when) > 15*time.Second || now.Before(n.meter.when) ||
		x.last.Reset > p.Period || x.last.ID == p.ID {
		return nil
	}
	if !p.Execute {
		held := *p
		x.offer = &held
		n.communication.quick = true
		return nil
	}
	expected := *p
	expected.Execute = false
	if ready == nil || *ready != expected {
		return nil
	}
	// Persist a one-way claim before invoking the fixed local adapter. Even an
	// interrupted attempt consumes this billing period, including after boot.
	x.last = powerRecord{ID: p.ID, Period: p.Period, Reset: p.Reset, Outcome: "claimed"}
	if e = persist.Save(n.db, spec.PowerFeature, x.last); e != nil {
		return e
	}
	if e = x.adapter.powerOff(ctx, *p); e != nil {
		x.last.Outcome = "failed"
	} else {
		x.last.Outcome = "accepted"
	}
	n.communication.quick = true
	return persist.Save(n.db, spec.PowerFeature, x.last)
}
