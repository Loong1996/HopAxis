package control

import (
	"database/sql"
	"net/http"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Aggregate in the same transaction as the portal cookie check. No account,
// endpoint, service identifier or notification text is passed to the OS.
type mobileCustomer struct {
	Session    string `json:"session"`
	Now        int64  `json:"now"`
	Active     int    `json:"active"`
	Expires    int64  `json:"expires"`
	Remaining  uint64 `json:"remaining"`
	Quota      uint64 `json:"quota"`
	Incomplete bool   `json:"incomplete"`
}

func init() {
	register(module{App: "commerce", Routes: func(s *Server, mux *http.ServeMux) {
		mux.HandleFunc("GET /api/v2/portal/mobile", s.mobileCustomer)
	}})
}

func (s *Server) mobileCustomer(w http.ResponseWriter, r *http.Request) {
	site, origin := r.Header.Get("Sec-Fetch-Site"), r.Header.Get("Origin")
	if r.Header.Get("X-HopAxis-Portal") != "1" || site != "" && site != "same-origin" ||
		origin != "" && !strings.EqualFold(origin, "https://"+r.Host) ||
		r.Header.Get(supportHeader) != "" || supportMode(r) != nil {
		write(w, nil, problem(403, "仅允许本人同源访问"))
		return
	}
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		write(w, nil, problem(400, "此接口不接受参数"))
		return
	}
	c, err := r.Cookie(commerceCookie)
	if err != nil || len(c.Value) < 32 {
		write(w, nil, problem(401, "请先登录用户中心"))
		return
	}
	var out mobileCustomer
	err = s.mobileSnapshot(r, c.Value, &out)
	write(w, out, err)
}

func (s *Server) mobileSnapshot(r *http.Request, cookie string, out *mobileCustomer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		user, err := commercePrincipal(tx, r)
		if err != nil {
			return err
		}
		if user == "" || user == "admin" {
			return problem(401, "请先登录用户中心")
		}
		out.Session = identity.Hash("mobile/portal/v1/" + cookie)[:32]
		return out.load(tx, user, time.Now().UTC(), s.accountLimits)
	})
}

// Quotas may be per entry or shared across a self-service subscription.
// Keep the most depleted reported allowance. Do not add independent budgets.
func (out *mobileCustomer) offer(remaining, quota uint64) {
	if quota == 0 || quota > maxPackQuota || remaining > quota {
		out.Incomplete = true
		return
	}
	if out.Quota == 0 || float64(remaining)/float64(quota) < float64(out.Remaining)/float64(out.Quota) {
		out.Remaining, out.Quota = remaining, quota
	}
}

func (out *mobileCustomer) entry(l *spec.ServiceLimits, usage spec.LimitUsage) {
	if usage.NextReset != "" {
		reset, err := time.Parse(time.RFC3339, usage.NextReset)
		if err != nil || reset.Unix() <= out.Now {
			out.Incomplete = true
			return
		}
	}
	if usage.Paused != "" && usage.Paused != "quota" {
		out.Incomplete = true
		return
	}
	quota := l.QuotaBytes
	if quota == 0 || quota > maxPackQuota {
		out.Incomplete = true
		return
	}
	left := quota - min(usage.UsedBytes, quota)
	// Bonus usage is already included in UsedBytes. Only add the reported
	// unspent portion of grants still valid, never infer a missing balance.
	if l.Bonus != nil {
		available := map[string]spec.BonusUse{}
		if usage.Bonus != nil {
			for _, b := range usage.Bonus.Grants {
				available[b.ID] = b
			}
		}
		for _, grant := range l.Bonus.Grants {
			if grant.Expires <= out.Now {
				continue
			}
			b, ok := available[grant.ID]
			if !ok || b.Remaining > grant.Bytes || b.Unconfirmed != 0 || grant.Bytes > maxPackQuota-quota {
				out.Incomplete = true
				return
			}
			quota += grant.Bytes
			left += b.Remaining
		}
	}
	if usage.Paused == "quota" {
		left = 0
	}
	out.offer(left, quota)
}

// Reuse the heartbeat's validated account-to-entry bindings. This read must
// never rebuild a rollout, change a pause decision or write an audit event.
func (out *mobileCustomer) shared(tx *sql.Tx, user string, now time.Time, revision int64, runtime *accountLimitRuntime) error {
	rules, err := accountLimitRules(tx)
	if err != nil {
		return err
	}
	rule := rules[user]
	if !rule.Enabled || rule.QuotaBytes == 0 {
		return nil
	}
	if runtime == nil || runtime.revision != revision || runtime.day != now.Format(time.DateOnly) {
		out.Incomplete = true
		return nil
	}
	p := runtime.pools[user]
	if p == nil || p.rule.Account != user || p.rule.Version != rule.Version {
		out.Incomplete = true
		return nil
	}
	row, err := p.summary(tx, map[string]spec.NodeStatus{}, now, false)
	if err != nil {
		return err
	}
	if row.Gap || row.Pending || row.Missing > 0 || row.Entries == 0 {
		out.Incomplete = true
		return nil
	}
	out.offer(row.Remaining, row.QuotaBytes)
	return nil
}

func (out *mobileCustomer) load(tx *sql.Tx, user string, now time.Time, runtime *accountLimitRuntime) error {
	out.Now = now.Unix()
	rows, err := tx.Query("SELECT service,expires FROM commerce_subscriptions WHERE account=? AND expires>? ORDER BY expires", user, out.Now)
	if err != nil {
		return err
	}
	defer rows.Close()
	type subscription struct {
		service string
		expires int64
	}
	var subs []subscription
	for rows.Next() {
		var v subscription
		if err := rows.Scan(&v.service, &v.expires); err != nil {
			return err
		}
		subs = append(subs, v)
	}
	if err := rows.Err(); err != nil || len(subs) == 0 {
		return err
	}
	out.Active = len(subs)
	out.Expires = subs[0].expires
	cur, err := current(tx)
	if err != nil {
		return err
	}
	if err := out.shared(tx, user, now, cur.Revision, runtime); err != nil {
		return err
	}
	services := map[string]spec.Service{}
	for _, v := range cur.Catalog.Services {
		if !v.Disabled && v.Owner == "portal-"+user {
			services[v.ID] = v
		}
	}
	limits := map[string]*spec.ServiceLimits{}
	var rec *selfRecord
	for _, sub := range subs {
		sid := sub.service
		expiry := renewalExpiry(sub.expires)
		if strings.HasPrefix(sid, "sg-") {
			if rec == nil {
				record, e := selfLoad(tx, user)
				if e != nil {
					return e
				}
				rec = &record
			}
			source := rec.Sources[sid]
			if source.ID != sid || source.Suspended || !source.Grant.Enabled || source.Grant.ExpiresAt != expiry {
				out.Incomplete = true
				continue
			}
			owner := "selfservice-" + user
			if q := selfGrantQuota(owner, source); q != nil {
				id := planner.GrantQuotaID(owner, q.PoolID, q.Epoch)
				v, e := selfQuotaSummary(tx, id, *q, now)
				if e != nil {
					return e
				}
				if v.Gap {
					out.Incomplete = true
					continue
				}
				if v.Exhausted {
					v.Remaining = 0
				}
				out.offer(v.Remaining, v.Quota)
			}
			continue
		}
		l := services[sid].Limits
		if l == nil || l.ExpiresAt != expiry {
			out.Incomplete = true
			continue
		}
		if l.QuotaBytes > 0 {
			limits[sid] = l
		}
	}
	reports := map[string]map[string]spec.LimitUsage{}
	routed := map[string]bool{}
	for _, route := range cur.Plan.Routes {
		sid, id := route.ServiceID, route.Entry
		l := limits[sid]
		if l == nil {
			continue
		}
		routed[sid] = true
		if reports[id] == nil {
			st, e := status(tx, id)
			if e != nil {
				return e
			}
			reports[id] = map[string]spec.LimitUsage{}
			if st.Online && !st.Diverged && st.Error == "" && st.MeterError == "" && st.Limits != nil {
				for _, usage := range st.Limits.Entries {
					reports[id][usage.ServiceID] = usage
				}
			}
		}
		u, ok := reports[id][sid]
		if !ok {
			out.Incomplete = true
			continue
		}
		out.entry(l, u)
	}
	if len(routed) != len(limits) {
		out.Incomplete = true
	}
	return nil
}
