package control

import (
	"context"
	"database/sql"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const carrierKey = "carrier-checks/v1"

type carrierConfig struct {
	Signature, Protocol, Issue string
	Minutes                    int
	Next                       int64
}
type carrierBook struct {
	Version int64
	Enabled map[string]carrierConfig
	History []carrierSummary
	Pending *carrierSummary
}
type carrierRequest struct {
	Action    string            `json:"action"`
	Branch    string            `json:"branch,omitempty"`
	Version   int64             `json:"version,omitempty"`
	Revision  int64             `json:"revision,omitempty"`
	Signature string            `json:"signature,omitempty"`
	Protocol  string            `json:"protocol,omitempty"`
	Mode      string            `json:"mode,omitempty"`
	Minutes   int               `json:"minutes,omitempty"`
	Profile   spec.SpeedProfile `json:"profile,omitempty"`
	Confirm   bool              `json:"confirm,omitempty"`
	Ticket    string            `json:"ticket,omitempty"`
	ID        string            `json:"id,omitempty"`
}
type carrierView struct {
	Version  int64            `json:"version"`
	Revision int64            `json:"revision"`
	Branches []carrierBranch  `json:"branches"`
	Active   *carrierSummary  `json:"active,omitempty"`
	History  []carrierSummary `json:"history"`
}

func loadCarriers(db persist.DB) (carrierBook, error) {
	var b carrierBook
	e := tgLoad(db, carrierKey, &b)
	if b.Enabled == nil {
		b.Enabled = map[string]carrierConfig{}
	}
	if b.History == nil {
		b.History = []carrierSummary{}
	}
	return b, e
}
func (b *carrierBook) next() int64 {
	next := healthNever
	for _, setting := range b.Enabled {
		if setting.Minutes > 0 {
			next = min(next, setting.Next)
		}
	}
	return next
}
func (b *carrierBook) save(tx *sql.Tx) error {
	if len(b.History) > 80 {
		b.History = b.History[:80]
	}
	return persist.Save(tx, carrierKey, b)
}
func init() {
	register(module{App: "observe", Run: carrierTimer, Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /observe/carriers", s.carrierRead)
		s.adminRoute(m, "POST /observe/carriers", s.carrierAction)
	}})
}
func (s *Server) carrierRead(r *http.Request) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f := s.carrier.active; f != nil && r != nil && r.URL.Query().Get("live") == f.summary.ID {
		snapshot := f.summary
		snapshot.Steps = slices.Clone(snapshot.Steps)
		return carrierView{Active: &snapshot}, nil
	}
	c, e := newCarrierCatalog(s.db)
	if e != nil {
		return nil, e
	}
	b, e := loadCarriers(s.db)
	if e != nil {
		return nil, e
	}
	branches := c.branches()
	if branches == nil {
		branches = []carrierBranch{}
	}
	for i := range branches {
		item := &branches[i]
		if setting, ok := b.Enabled[item.ID]; ok {
			item.Enabled = setting.Signature == item.Signature
			item.Next, item.Schedule, item.IntervalStatus = setting.Next, setting.Minutes, setting.Issue
			item.ScheduledProtocol = setting.Protocol
			if !item.Enabled {
				item.IntervalStatus = "changed"
			}
		}
		for k := range b.History {
			r := &b.History[k]
			if r.Branch == item.ID && r.Signature == item.Signature {
				item.Last = r
				break
			}
		}
	}
	view := carrierView{Version: b.Version, Revision: c.cur.Revision, Branches: branches, History: b.History}
	if f := s.carrier.active; f != nil {
		copy := f.summary
		copy.Steps = slices.Clone(copy.Steps)
		view.Active = &copy
	}
	return view, nil
}
func (s *Server) carrierAction(r *http.Request) (any, error) {
	var in carrierRequest
	if e := decode(r, &in); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if in.Action == "stop" {
		f := s.carrier.active
		if f == nil || in.ID == "" || f.summary.ID != in.ID {
			return nil, problem(409, "测速已结束或任务已变更")
		}
		return nil, s.finishCarrier("cancelled", now)
	}
	if in.Action == "start" {
		review := s.carrier.ticket
		s.carrier.ticket = nil
		if review == nil || review.Session != sshSession(r) || !now.Before(review.Until) || !in.Confirm || !identity.Matches(review.Token, identity.Hash(in.Ticket)) {
			return nil, problem(409, "测速确认已失效，请重新核对所选路径")
		}
		in = review.Command
		in.Action = "start"
	}
	var output any
	var launch *carrierFlight
	var review *carrierReview
	e := s.db.Update(func(tx *sql.Tx) error {
		book, e := loadCarriers(tx)
		if e != nil {
			return e
		}
		c, e := newCarrierCatalog(tx)
		if e != nil {
			return e
		}
		if in.Revision != c.cur.Revision || in.Version != book.Version {
			return problem(409, "服务或路径已更新，请刷新后重试")
		}
		if in.Action == "disable" {
			if _, ok := book.Enabled[in.Branch]; !ok {
				return problem(404, "未找到该承载检查授权")
			}
			if s.carrier.active != nil && s.carrier.active.summary.Branch == in.Branch {
				return problem(409, "请先停止本次任务")
			}
			delete(book.Enabled, in.Branch)
			book.Version++
			if e = book.save(tx); e != nil {
				return e
			}
			return audit(tx, "admin", "carrier_disable", in.Branch)
		}
		branches := c.branches()
		idx := slices.IndexFunc(branches, func(v carrierBranch) bool { return v.ID == in.Branch })
		if idx < 0 {
			return problem(404, "所选承载分支不存在")
		}
		branch := branches[idx]
		if in.Signature == "" || in.Signature != branch.Signature || !branch.Runtime || !branch.Approved {
			return problem(409, "承载路径已变更、参与节点未就绪或缺少本机许可")
		}
		switch in.Action {
		case "enable":
			if !in.Confirm || in.Minutes != 0 && (in.Minutes < 5 || in.Minutes > 1440) || in.Protocol != "tcp" && in.Protocol != "udp" || branch.Path.Protocol != "both" && branch.Path.Protocol != in.Protocol {
				return problem(422, "请确认协议和检测授权，手动检测填 0，定时检测间隔为 5–1440 分钟")
			}
			if len(book.Enabled) >= 512 && book.Enabled[in.Branch].Signature == "" {
				return problem(409, "已启用的检测路径达到上限")
			}
			cfg := carrierConfig{Signature: branch.Signature, Protocol: in.Protocol, Minutes: in.Minutes}
			if cfg.Minutes > 0 {
				cfg.Next = now.Unix() + int64(cfg.Minutes*60)
			}
			book.Enabled[in.Branch] = cfg
			book.Version++
			if e = book.save(tx); e != nil {
				return e
			}
			return audit(tx, "admin", "carrier_enable", in.Branch+"/"+memberHash(cfg))
		case "preview", "start":
			if book.Enabled[in.Branch].Signature != branch.Signature {
				return problem(403, "请先授权本承载分支的独立检测")
			}
			if s.carrier.active != nil || book.Pending != nil {
				return problem(409, "已有承载检测，请等待结束")
			}
			summary, e := in.summary(branch, now)
			if e != nil {
				return e
			}
			if in.Action == "preview" {
				token := identity.Random()
				review = &carrierReview{Session: sshSession(r), Token: identity.Hash(token), Until: now.Add(90 * time.Second), Command: in}
				output = map[string]any{"ticket": token, "until": review.Until, "summary": summary, "path": branch.Path}
				return audit(tx, "admin", "carrier_preview", in.Branch+"/"+memberHash(in))
			}
			launch, e = s.queueCarrier(tx, &book, branch, summary, "admin")
			if e == nil {
				output = summary
			}
			return e
		default:
			return problem(400, "未知承载检查操作")
		}
	})
	if e == nil {
		s.carrier.ticket = review
		s.carrier.next = 0
		if launch != nil {
			s.carrier.active = launch
		}
	}
	return output, e
}
func (s *Server) queueCarrier(tx *sql.Tx, b *carrierBook, branch carrierBranch, summary carrierSummary, actor string) (*carrierFlight, error) {
	now := time.Now().UTC()
	if d, e := active(tx); e != nil || d.Job.ID != "" {
		return nil, problem(409, "已有线路作业，请等待节点确认")
	}
	if legacy, e := expireProbe(tx, now); e != nil || len(legacy.Commands) > 0 {
		return nil, problem(409, "请等待现有独立通道任务完成")
	}
	ability := "diagnosis"
	if summary.Mode == "speed" {
		ability = "speed"
	}
	ids := make([]string, 0, len(branch.Path.Nodes))
	for _, n := range branch.Path.Nodes {
		ids = append(ids, n.ID)
	}
	if e := featureCheck(tx, ability, ids...); e != nil {
		return nil, e
	}
	f, e := newCarrierFlight(tx, branch, summary)
	if e != nil {
		return nil, e
	}
	b.Pending = &summary
	if e = b.save(tx); e != nil {
		return nil, e
	}
	if e = audit(tx, actor, "carrier_"+summary.Mode, summary.ID+"/"+summary.Branch); e != nil {
		return nil, e
	}
	for id := range f.commands {
		persist.Notify(tx, "task", id)
	}
	return f, nil
}
func (s *Server) finishCarrier(reason string, now time.Time) error {
	f := s.carrier.active
	s.carrier.active = nil
	s.carrier.next = 0
	return s.db.Update(func(tx *sql.Tx) error {
		b, e := loadCarriers(tx)
		if e != nil {
			return e
		}
		if b.Pending == nil {
			return nil
		}
		out := *b.Pending
		if f != nil && f.summary.ID == out.ID {
			out = f.summary
		} else {
			reason = "interrupted"
		}
		out.Finished = &now
		out.Status = "failed"
		out.Code = reason
		if reason == "ok" {
			out.Status = "succeeded"
			out.Code = ""
		}
		if reason == "cancelled" {
			out.Status = "cancelled"
		}
		for k := range out.Steps {
			step := &out.Steps[k]
			if step.Phase != "done" && step.Phase != "failed" {
				if reason == "ok" {
					step.Phase = "confirmed"
				} else {
					step.Phase = "stopped"
				}
			}
			persist.Notify(tx, "task", step.Node)
		}
		b.History = append([]carrierSummary{out}, b.History...)
		b.Pending = nil
		if e = b.save(tx); e != nil {
			return e
		}
		return audit(tx, "system", "carrier_"+out.Status, out.ID+"/"+reason)
	})
}

func carrierTimer(ctx context.Context, s *Server) {
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.carrier.active != nil {
			_ = s.finishCarrier("interrupted", time.Now().UTC())
		}
		s.carrier.ticket = nil
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			s.carrierTick(now.UTC())
		}
	}
}
func (s *Server) carrierTick(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f := s.carrier.active; f != nil {
		fail := ""
		if !now.Before(f.summary.Expires) {
			fail = "timeout"
		}
		if fail == "" {
			for id := range f.commands {
				last := f.last[id]
				if last.IsZero() && now.Sub(f.summary.Created) > 18*time.Second || !last.IsZero() && now.Sub(last) > 10*time.Second {
					fail = "offline"
					break
				}
			}
		}
		if fail == "" {
			var revision int64
			if s.db.QueryRow("SELECT revision FROM versions ORDER BY revision DESC LIMIT 1").Scan(&revision) != nil || revision != f.summary.Revision {
				fail = "changed"
			}
		}
		// Store only validated summary data. An interrupted controller can
		// recover the partial curve but must never reissue temporary secrets.
		if fail == "" && f.summary.Profile.Extended() && (f.summary.Upload != nil || f.summary.Download != nil) && now.Sub(f.checkpoint) >= 4*time.Second {
			if err := s.db.Update(func(tx *sql.Tx) error {
				book, e := loadCarriers(tx)
				if e != nil {
					return e
				}
				if book.Pending == nil || book.Pending.ID != f.summary.ID {
					return problem(409, "测速任务已变化")
				}
				book.Pending = &f.summary
				return book.save(tx)
			}); err != nil {
				fail = "interrupted"
			} else {
				f.checkpoint = now
			}
		}
		if fail != "" {
			_ = s.finishCarrier(fail, now)
		}
		return
	}
	if s.carrier.next > now.Unix() {
		return
	}
	b, e := loadCarriers(s.db)
	if e != nil {
		s.carrier.next = now.Unix() + 15
		return
	}
	if b.Pending != nil {
		_ = s.finishCarrier("interrupted", now)
		return
	}
	s.carrier.next = b.next()
	if s.carrier.next > now.Unix() {
		return
	}
	var pending *carrierFlight
	var next int64
	e = s.db.Update(func(tx *sql.Tx) error {
		b, e := loadCarriers(tx)
		if e != nil {
			return e
		}
		c, e := newCarrierCatalog(tx)
		if e != nil {
			return e
		}
		choices := c.branches()
		for id, setting := range b.Enabled {
			if setting.Minutes == 0 || setting.Next > now.Unix() {
				continue
			}
			i := slices.IndexFunc(choices, func(v carrierBranch) bool { return v.ID == id })
			setting.Next = now.Unix() + int64(setting.Minutes*60)
			setting.Issue = ""
			if i < 0 || choices[i].Signature != setting.Signature {
				setting.Minutes = 0
				setting.Issue = "changed"
			} else if !choices[i].Approved || !choices[i].Runtime {
				setting.Issue = "not_ready"
			} else {
				q := carrierRequest{Mode: "probe", Protocol: setting.Protocol, Revision: c.cur.Revision}
				summary, e := q.summary(choices[i], now)
				if e != nil {
					return e
				}
				pending, e = s.queueCarrier(tx, &b, choices[i], summary, "system")
				if e != nil {
					if _, ok := e.(*fail); !ok {
						return e
					}
					setting.Issue = "busy"
					setting.Next = now.Add(time.Minute).Unix()
				}
			}
			b.Enabled[id] = setting
			break
		}
		next = b.next()
		return b.save(tx)
	})
	if e != nil {
		s.carrier.next = now.Unix() + 10
		return
	}
	s.carrier.next = next
	s.carrier.active = pending
}
