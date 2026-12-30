package control

import (
	"database/sql"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type accountPortView struct {
	Node        string `json:"node,omitempty"`
	IPs         int    `json:"ips"`
	Connections int    `json:"connections"`
	Confirmed   int    `json:"confirmed"`
}
type accountLimitSummary struct {
	Sessions []accountPortView `json:"sessions,omitempty"`
	accountLimitRule
	Email       string    `json:"email,omitempty"`
	Start       string    `json:"start,omitempty"`
	Reset       string    `json:"reset,omitempty"`
	RX          uint64    `json:"rx"`
	TX          uint64    `json:"tx"`
	Used        uint64    `json:"used"`
	Remaining   uint64    `json:"remaining"`
	Paused      bool      `json:"paused"`
	Limited     bool      `json:"limited"`
	Gap         bool      `json:"gap"`
	Pending     bool      `json:"pending"`
	Entries     int       `json:"entries"`
	Missing     int       `json:"missing"`
	Nodes       int       `json:"nodes,omitempty"`
	Confirmed   int       `json:"confirmed,omitempty"`
	WindowMbps  float64   `json:"window_mbps"`
	WindowAt    time.Time `json:"window_at,omitzero"`
	CapPerNode  uint64    `json:"cap_per_node,omitempty"`
	Unsupported []string  `json:"unsupported,omitempty"`
	Offline     []string  `json:"offline,omitempty"`
	MeterError  []string  `json:"meter_error,omitempty"`
}

func (p *accountPool) summary(tx *sql.Tx, cache map[string]spec.NodeStatus, now time.Time, admin bool) (accountLimitSummary, error) {
	row := accountLimitSummary{accountLimitRule: p.rule, Start: p.start, Reset: p.reset, RX: p.rx, TX: p.tx, Used: p.used(), Gap: p.gap,
		Paused: p.rule.expired(now) || p.state.PausedSince != "" && p.rule.OverMbps == 0, Limited: p.cap() > 0 && !p.rule.expired(now), WindowMbps: p.mbps, WindowAt: p.windowAt}
	row.Remaining = p.rule.QuotaBytes - min(row.Used, p.rule.QuotaBytes)
	if admin {
		row.Unsupported = slices.Sorted(maps.Keys(p.unsupported))
		row.Nodes = len(p.nodes)
		row.CapPerNode = p.cap()
	}
	row.Pending = len(p.unsupported) > 0
	for _, id := range slices.Sorted(maps.Keys(p.nodes)) {
		f := p.nodes[id]
		row.Entries += len(f.entries)
		for _, entry := range f.entries {
			if !p.reported[entry] {
				row.Missing++
			}
		}
		st, ok := cache[id]
		if !ok {
			var err error
			st, err = status(tx, id)
			if err != nil {
				return row, err
			}
			cache[id] = st
		}
		if st.MeterError != "" {
			row.Gap = true
			if admin {
				row.MeterError = append(row.MeterError, id)
			}
		}
		supported := p.rule.supported(st)
		if admin && !supported {
			row.Unsupported = append(row.Unsupported, id)
		}
		if admin && !st.Online {
			row.Offline = append(row.Offline, id)
		}
		if !supported || !st.Online || st.Diverged || st.Error != "" || !p.confirmed(f, now) {
			row.Pending = true
		} else {
			if admin {
				row.Confirmed++
			}
			if p.rule.admission() {
				v := accountPortView{IPs: f.sample.IPs, Connections: f.sample.Connections, Confirmed: f.sample.Confirmed}
				if admin {
					v.Node = id
				}
				row.Sessions = append(row.Sessions, v)
			}
		}
	}
	return row, nil
}

func (s *Server) accountLimitView(r *http.Request, admin bool) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var result any
	previous := s.accountLimits
	err := s.db.Update(func(tx *sql.Tx) error {
		var account string
		if !admin {
			var err error
			account, err = commercePrincipal(tx, r)
			if err != nil {
				return err
			}
			if account == "" {
				return problem(401, "请重新登录")
			}
		}
		now := time.Now().UTC()
		d, err := loadDeployment(tx, &s.inflight)
		if err != nil {
			return err
		}
		if _, err = s.heartbeatCatalog(tx); err != nil {
			return err
		}
		a, err := s.accountRuntime(tx, now, d, nil, false)
		if err != nil {
			return err
		}
		cache := map[string]spec.NodeStatus{}
		if !admin {
			rules, e := accountLimitRules(tx)
			if e != nil {
				return e
			}
			rule := rules[account]
			rule.Account = account
			result = accountLimitSummary{accountLimitRule: rule}
			if p := a.pools[account]; p != nil {
				result, err = p.summary(tx, cache, now, false)
			}
			return err
		}
		rules, err := accountLimitRules(tx)
		if err != nil {
			return err
		}
		users, err := commerceRows(tx, "SELECT id,email,enabled,invite,sponsor,cents,created FROM commerce_accounts ORDER BY rowid DESC")
		if err != nil {
			return err
		}
		rows := make([]accountLimitSummary, 0, len(users))
		for _, user := range users {
			id := user["id"].(string)
			rule, exists := rules[id]
			if !exists {
				rule = accountLimitRule{Account: id, Direction: "total", MultiplierMilli: 1000, Cycle: "monthly", ResetDay: 1}
			}
			row := accountLimitSummary{accountLimitRule: rule}
			if p := a.pools[id]; p != nil {
				row, err = p.summary(tx, cache, now, true)
				if err != nil {
					return err
				}
			}
			row.Email = user["email"].(string)
			rows = append(rows, row)
		}
		result = rows
		return nil
	})
	if err != nil {
		s.accountLimits = previous
	}
	return result, err
}

func (s *Server) updateAccountLimit(r accountLimitRule) (accountLimitRule, error) {
	if err := r.validate(); err != nil {
		return r, problem(422, err.Error())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.accountLimits
	err := s.db.Update(func(tx *sql.Tx) error {
		var enabled bool
		var sponsor sql.NullString
		err := tx.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", r.Account).Scan(&enabled, &sponsor)
		if errors.Is(err, sql.ErrNoRows) {
			return problem(404, "未找到账户")
		}
		if err != nil {
			return err
		}
		rules, err := accountLimitRules(tx)
		if err != nil {
			return err
		}
		old := rules[r.Account]
		if r.Version != old.Version {
			return problem(409, "账户额度已更新，请刷新后重试")
		}
		if reflect.DeepEqual(old, r) {
			return nil
		}
		r.Version++
		rules[r.Account] = r
		if err := persist.Save(tx, accountLimitKey, rules); err != nil {
			return err
		}
		d, err := loadDeployment(tx, &s.inflight)
		if err != nil {
			return err
		}
		if r.Enabled && r.restricted() {
			cur, e := current(tx)
			if e != nil {
				return e
			}
			if e = checkAccountCatalog(tx, r.Account, cur.Catalog, cur.Catalog); e != nil {
				return e
			}
			if d.Job.ID != "" {
				if e = checkAccountCatalog(tx, r.Account, cur.Catalog, d.Next.Catalog); e != nil {
					return e
				}
			}
		}
		now := time.Now().UTC()
		a, err := s.accountRuntime(tx, now, d, nil, true)
		if err != nil {
			return err
		}
		if previous != nil && previous.pools[r.Account] != nil {
			for node := range previous.pools[r.Account].nodes {
				persist.Notify(tx, "task", node)
			}
		}
		action := "account_limits_disable"
		if r.Enabled {
			action = "account_limits_update"
		}
		if p := a.pools[r.Account]; p != nil {
			row, e := p.summary(tx, map[string]spec.NodeStatus{}, now, true)
			if e != nil {
				return e
			}
			if len(row.Unsupported) != 0 {
				return problem(409, "节点 "+row.Unsupported[0]+" 无法执行账户策略，请开启入口计量、使用受管驱动并升级节点")
			}
			for node := range p.nodes {
				persist.Notify(tx, "task", node)
			}
		}
		return audit(tx, "admin", action, r.Account)
	})
	if err != nil {
		s.accountLimits = previous
	}
	return r, err
}

func init() { register(module{App: "commerce", Routes: (*Server).accountLimitRoutes}) }

func (s *Server) accountLimitRoutes(mux *http.ServeMux) {
	s.accountDisplayRoutes(mux)
	s.adminRoute(mux, "GET /account-limits", func(r *http.Request) (any, error) {
		return s.accountLimitView(r, true)
	})
	s.adminRoute(mux, "POST /account-limits", func(r *http.Request) (any, error) {
		var rule accountLimitRule
		if err := decode(r, &rule); err != nil {
			return nil, err
		}
		return s.updateAccountLimit(rule)
	})
	mux.HandleFunc("GET /api/v2/portal/account-limits", func(w http.ResponseWriter, r *http.Request) {
		result, err := s.accountLimitView(r, false)
		write(w, result, err)
	})
}
