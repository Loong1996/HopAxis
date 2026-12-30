package control

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type powerEvent struct {
	At        int64  `json:"at"`
	Stage     string `json:"stage"`
	Reason    string `json:"reason,omitempty"`
	Request   string `json:"request,omitempty"`
	Reading   uint64 `json:"reading,omitempty"`
	Threshold uint64 `json:"threshold"`
	Period    string `json:"period"`
}

func (p *powerPolicy) record(now time.Time) {
	v := powerEvent{At: now.Unix(), Stage: p.Stage, Reason: p.Reason, Threshold: p.Threshold, Reading: p.LastRaw, Period: p.Period}
	if p.Challenge != nil {
		v.Request = p.Challenge.ID
		v.Reading = p.Challenge.Reading
	}
	p.History = append(p.History, v)
	if len(p.History) > 64 {
		p.History = p.History[len(p.History)-64:]
	}
}

func (p *powerPolicy) reconcilePower(sample spec.PowerReport, fp string, now time.Time) string {
	if !p.awaitingRecovery() || fp != p.Identity || p.Stage == "reconnected" {
		return ""
	}
	prior := p.Stage
	if sample.Receipt == p.Challenge.ID && (prior == "issued" || prior == "claimed" || prior == "unknown") {
		switch sample.Outcome {
		case "accepted":
			p.Stage = "accepted"
			p.Reason = "本机适配器已受理，实际电源状态仍须外部核实"
		case "failed":
			p.Stage = "failed"
			p.Reason = "本机许可变化或适配器失败，本期不再尝试"
		case "claimed":
			p.Stage = "claimed"
			p.Reason = "本机已登记执行，结果未确认，本期不再尝试"
		}
	}
	if prior != p.Stage {
		return "power_" + p.Stage
	}
	if sample.Boot != p.Boot && powerSampleValid(sample, now) {
		p.Stage = "reconnected"
		p.Reason = "已观测到新启动标识和有效采样，请核对实际开机原因和业务恢复情况"
		return "power_reconnected"
	}
	if prior == "issued" && now.Unix() > p.Challenge.Expires {
		p.Stage = "unknown"
		p.Reason = "已过执行期限，回执未确认，须在带外控制台核对"
		return "power_unknown"
	}
	return ""
}

func powerAddressConflict(db persist.DB, id string) (bool, error) {
	b, e := recoveryPolicies(db)
	if e != nil {
		return false, e
	}
	for _, p := range b {
		if p != nil && (p.Rule.Node == id || p.Rule.Executor == id) && (p.Rule.Mode == "auto" || p.pending()) {
			return true, nil
		}
	}
	return false, nil
}

func acknowledgePower(tx *sql.Tx, c powerCommand, now time.Time) error {
	book, e := powerLoad(tx)
	if e != nil {
		return e
	}
	p := book[c.Node]
	if !p.awaitingRecovery() || now.Unix() <= p.Challenge.Expires || c.Review == "" || c.Review != p.recoveryReview(c.Node) || c.Confirm != "RECOVER "+c.Node {
		return problem(409, "请等待指令过期，核对执行记录并重新确认")
	}
	p.Stage = "resolved"
	p.Reason = "管理员已核实并结案，策略保持关闭，本期不可重发"
	p.Enabled = false
	p.Version++
	p.record(now)
	if e = persist.Save(tx, powerBookKey, book); e != nil {
		return e
	}
	return audit(tx, "admin", "power_resolved", c.Node+" "+p.Challenge.ID+" "+p.Period)
}
func (p *powerPolicy) recoveryReview(id string) string {
	return memberHash([]any{id, p.Version, p.Challenge.ID, p.Stage, p.ClaimedUntil})
}

// An offline machine may never report again. Timeout is ambiguous and
// consumes the claim. An authenticated receipt may still resolve it later.
func (s *Server) reconcileMissingPower(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		book, e := powerLoad(tx)
		if e != nil {
			return e
		}
		changed := false
		for id, p := range book {
			if !p.awaitingRecovery() || p.Stage != "issued" || now.Unix() <= p.Challenge.Expires {
				continue
			}
			p.Stage = "unknown"
			p.Reason = "执行期限已过，回执未确认，请通过带外控制台核实"
			p.Version++
			p.record(now)
			if e = audit(tx, "system", "power_unknown", id+" "+p.Challenge.ID); e != nil {
				return e
			}
			changed = true
		}
		if changed {
			return persist.Save(tx, powerBookKey, book)
		}
		return nil
	})
}
func runPowerRecovery(ctx context.Context, s *Server) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if err := s.reconcileMissingPower(now); err != nil && ctx.Err() == nil {
				_ = audit(s.db, "system", "power_reconcile_failed", "请检查存储")
			}
		}
	}
}

func (p *powerPolicy) awaitingRecovery() bool {
	return p != nil && p.Challenge != nil && p.ClaimedUntil != "" && slices.Contains([]string{"issued", "claimed", "accepted", "failed", "unknown", "reconnected"}, p.Stage)
}
