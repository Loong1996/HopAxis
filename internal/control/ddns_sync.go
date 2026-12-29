package control

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/dnsupdate"
)

// A provider write may have taken several seconds. Recheck quota, path,
// assignment, listener and public candidates before a destructive operation.
// Never hold a database transaction across an external request.
func (s *Server) confirmDNSClear(r dnsupdate.Rule, choice dnsChoice, missing, active string) error {
	return s.db.Update(func(tx *sql.Tx) error {
		sources, err := s.dnsSources(tx, r, time.Now().UTC())
		if err != nil {
			return err
		}
		for _, d := range sources {
			if d.node != choice.member.node || d.signature != choice.member.signature || !d.missingListener(missing) {
				continue
			}
			if len(choice.next[active]) > 0 && !slices.ContainsFunc(choice.next[active], func(a dnsAnswer) bool {
				return a.Node != d.node || !d.matches(a.Address, active) || !slices.Contains(d.ips, a.Address)
			}) {
				return nil
			}
		}
		return errors.New("活动成员状态已变化，停止清理")
	})
}

// Publish the active family before clearing anything, including an A -> AAAA
// switch. Keep independent successes for retry. A retained old answer never
// counts as proof of a successful publication by the new member.
func (s *Server) publishDNS(ctx context.Context, x *dnsState, choice dnsChoice, credential dnsupdate.Credential, now time.Time, force bool) bool {
	wrote := false
	active, missing := "", ""
	for _, family := range x.Rule.Families() {
		f := x.Results[family]
		f.Note = ""
		next := choice.next[family]
		switch {
		case len(next) == 0 && x.Rule.SameMember && choice.member.missingListener(family):
			missing = family
			f.Error = ""
			f.Note = "活动成员未监听此地址族，保留原记录"
			if f.Cleared {
				f.Note = "已清理本任务在该地址族的旧记录"
			} else if len(f.Published) == 0 {
				f.Note = "活动成员未监听此地址族，无已登记的旧记录"
			}
		case len(next) == 0:
			f.Error = "无可发布的健康地址，保留 DNS 原值"
		case !f.healthy(next):
			f.Error = "故障观察中，保留 DNS 原值"
		case !force && slices.Equal(next, f.Published) && f.Error == "" && !now.Before(f.Last) && now.Sub(f.Last) < 30*time.Minute:
			// Continue observing backups between provider verifications.
			active = family
		default:
			limit, cancel := context.WithTimeout(ctx, 15*time.Second)
			err := dnsupdate.ApplySet(limit, credential, x.Rule, family, answerIPs(next))
			cancel()
			if err != nil {
				f.Error = err.Error()
			} else {
				f.Error = ""
				f.Last = now
				f.Published, f.Cleared = next, false
				wrote = true
				active = family
			}
		}
		x.Results[family] = f
	}
	if !x.Rule.SameMember || active == "" {
		return wrote
	}
	x.ActiveMember = choice.member.node
	f := x.Results[missing]
	if !x.Rule.ClearMissing || missing == "" || len(f.Published) == 0 {
		return wrote
	}
	err := s.confirmDNSClear(x.Rule, choice, missing, active)
	if err == nil {
		limit, cancel := context.WithTimeout(ctx, 15*time.Second)
		err = dnsupdate.ClearMissing(limit, credential, x.Rule, missing, answerIPs(f.Published), answerIPs(choice.next[active]))
		cancel()
	}
	if err != nil {
		f.Error = "未确认清理结果，将重试。" + err.Error()
		f.Note = ""
	} else {
		f.Last, f.Published, f.Cleared = now, nil, true
		f.Note = "已清理本任务在该地址族的旧记录"
		wrote = true
	}
	x.Results[missing] = f
	return wrote
}
