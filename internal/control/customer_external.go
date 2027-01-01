package control

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/notify"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const externalKey = "customer-outbound/v1"

type externalChannels struct {
	Email    bool `json:"email"`
	Telegram bool `json:"telegram"`
	Discord  bool `json:"discord"`
}

func (c externalChannels) enabled(k string) bool {
	switch k {
	case "smtp":
		return c.Email
	case "telegram":
		return c.Telegram
	case "discord":
		return c.Discord
	}
	return false
}

type externalPreference struct {
	Version string           `json:"version"`
	Days    int              `json:"days"`
	Percent int              `json:"percent"`
	Expiry  externalChannels `json:"expiry"`
	Quota   externalChannels `json:"quota"`
	News    externalChannels `json:"news"`
	Copy    bool             `json:"copy"`
}
type externalSubscription struct {
	Preferences externalPreference
	Bindings    map[string]string
	Since       int64
}
type externalPolicy struct {
	Version string `json:"version"`
	Enabled bool   `json:"enabled"`
	Copy    bool   `json:"copy"`
	Hours   int    `json:"hours"`
}
type externalBook struct {
	Revision string
	Policy   externalPolicy
	Users    map[string]externalSubscription
}

func loadExternal(db persist.DB) (externalBook, error) {
	b := externalBook{Policy: externalPolicy{Hours: 12}, Users: map[string]externalSubscription{}}
	e := tgLoad(db, externalKey, &b)
	return b, e
}

// The scheduler snapshots the subscription book once per sweep. A small
// revision check in every delivery transaction catches concurrent opt-outs
// without reparsing all subscribers for every user and channel.
func (b externalBook) save(tx *sql.Tx) error {
	b.Revision = identity.Random()
	if e := persist.Save(tx, externalKey+"/revision", b.Revision); e != nil {
		return e
	}
	return persist.Save(tx, externalKey, b)
}

type externalLedger struct {
	Last   int64           `json:"last"`
	Next   int64           `json:"next"`
	Failed int             `json:"failed"`
	Sent   map[string]bool `json:"sent,omitempty"`
}

func externalReceipts(user, channel string) string {
	return "customer-delivery/v1/" + user + "/" + channel
}

func init() {
	register(module{App: "commerce", Routes: func(s *Server, m *http.ServeMux) {
		for _, method := range []string{"GET", "POST"} {
			m.HandleFunc(method+" /api/v2/portal/reminders", func(w http.ResponseWriter, r *http.Request) { v, e := s.externalPortal(r); write(w, v, e) })
		}
	}})
	register(module{App: "notifications", Routes: func(s *Server, m *http.ServeMux) {
		for _, method := range []string{"GET", "POST"} {
			s.adminRoute(m, method+" /notifications/customers", s.externalAdmin)
		}
	}, Run: func(ctx context.Context, s *Server) {
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				s.dispatchExternal(ctx, time.Now().UTC(), sendNotice, s.deliverPrivateBot)
			}
		}
	}})
}
func (s *Server) externalAdmin(r *http.Request) (any, error) {
	var in externalPolicy
	if e := bulletinRequest(r, &in, 2048); e != nil {
		return nil, e
	}
	var out any
	e := s.db.Update(func(tx *sql.Tx) error {
		b, e := loadExternal(tx)
		if e != nil {
			return e
		}
		if r.Method == "POST" {
			if in.Version != b.Policy.Version {
				return problem(409, "提醒策略已变化，请刷新")
			}
			if in.Hours < 1 || in.Hours > 168 {
				return problem(422, "发送间隔须为 1 至 168 小时")
			}
			in.Version = identity.Random()
			b.Policy = in
			if e = b.save(tx); e != nil {
				return e
			}
			return audit(tx, "admin", "customer_reminders", memberHash(in))
		}
		rows := []map[string]any{}
		for _, user := range slices.Sorted(maps.Keys(b.Users)) {
			state := map[string]externalLedger{}
			for _, ch := range []string{"smtp", "telegram", "discord", "copy"} {
				var l externalLedger
				if e = tgLoad(tx, externalReceipts(user, ch), &l); e != nil {
					return e
				}
				l.Sent = nil
				if l.Last != 0 || l.Next != 0 {
					state[ch] = l
				}
			}
			rows = append(rows, map[string]any{"account": user, "preferences": b.Users[user].Preferences, "status": state})
		}
		out = map[string]any{"policy": b.Policy, "items": rows}
		return nil
	})
	return out, e
}

// Only the verified account mailbox and currently decryptable, opted-in
// private bindings are eligible. Never accept an address from the browser.
func (s *Server) externalBindings(tx *sql.Tx, user string) (map[string]string, error) {
	ids := map[string]string{}
	u, e := accountRef(tx, user)
	if e != nil {
		return nil, e
	}
	if !u.Enabled || u.ID != user {
		return ids, nil
	}
	n, e := loadNotices(tx)
	if e != nil {
		return nil, e
	}
	verified, e := verifiedEmail(tx, user, u.Email)
	if e != nil {
		return nil, e
	}
	if verified && n.find("smtp").Enabled {
		ids["smtp"] = identity.Hash(u.Email)
	}
	p, e := loadBotPolicy(tx)
	if e != nil {
		return nil, e
	}
	for _, ch := range []string{"telegram", "discord"} {
		mode := p.channel(ch)
		if !s.appEnabled("bots") || mode.Paused || !mode.Personal || !s.botLimits(ch).Inbound {
			continue
		}
		to, g, e := s.botDestination(tx, user, ch)
		if e != nil {
			return nil, e
		}
		if to != "" && g != "" {
			ids[ch] = identity.Hash(g)
		}
	}
	return ids, nil
}
func (s *Server) externalPortal(r *http.Request) (any, error) {
	var in struct {
		Account     string             `json:"account"`
		Preferences externalPreference `json:"preferences"`
		Review      string             `json:"review"`
	}
	if e := bulletinRequest(r, &in, 4096); e != nil {
		return nil, e
	}
	if supportMode(r) != nil {
		return nil, problem(403, "仅限本人设置")
	}
	if r.Method == "GET" {
		in.Account = r.URL.Query().Get("account")
	}
	var out any
	e := s.db.Update(func(tx *sql.Tx) error {
		user, e := commercePrincipal(tx, r)
		if e != nil {
			return e
		}
		if user == "" || user == "admin" || user != in.Account {
			return problem(401, "登录状态已变化")
		}
		b, e := loadExternal(tx)
		if e != nil {
			return e
		}
		ids, e := s.externalBindings(tx, user)
		if e != nil {
			return e
		}
		old, ok := b.Users[user]
		if !ok {
			old.Preferences = externalPreference{Days: 7, Percent: 80}
		}
		review := memberHash([]any{user, ids, b.Policy, old.Preferences})
		if r.Method == "GET" {
			out = map[string]any{"account": user, "preferences": old.Preferences, "review": review, "policy": b.Policy, "active": s.appEnabled("notifications") && b.Policy.Enabled, "available": externalChannels{ids["smtp"] != "", ids["telegram"] != "", ids["discord"] != ""}, "stale": ok && !maps.Equal(ids, old.Bindings)}
			return nil
		}
		v := in.Preferences
		if in.Review != review || v.Version != old.Preferences.Version {
			return problem(409, "授权或绑定已变化，请重新核对")
		}
		if v.Days < 1 || v.Days > 30 || v.Percent < 1 || v.Percent > 100 || v.News.Email {
			return problem(422, "请核对提前天数、已用比例和公告通道")
		}
		enabled := false
		for _, ch := range []string{"smtp", "telegram", "discord"} {
			if v.Expiry.enabled(ch) || v.Quota.enabled(ch) || v.News.enabled(ch) {
				if ids[ch] == "" {
					return problem(422, "请先验证账户邮箱或重新绑定已授权的机器人")
				}
				enabled = true
			}
		}
		if !enabled {
			delete(b.Users, user)
		} else {
			v.Version = identity.Random()
			since := old.Since
			if !ok || old.Preferences.News != v.News {
				since = time.Now().Unix()
			}
			b.Users[user] = externalSubscription{v, ids, since}
		}
		if e = b.save(tx); e != nil {
			return e
		}
		return audit(tx, "portal:"+user, "customer_subscription", memberHash(v))
	})
	return out, e
}

type externalEvent struct{ Key, Kind, Text string }

func (s *Server) externalEvents(tx *sql.Tx, user string, sub externalSubscription, now time.Time) ([]externalEvent, error) {
	v := sub.Preferences
	var events []externalEvent
	if s.appEnabled("bulletins") && v.News != (externalChannels{}) {
		b, e := loadBulletins(tx)
		if e != nil {
			return nil, e
		}
		for _, x := range b.Items {
			if !x.Push || x.ended(now.Unix()) || x.PublishAt > now.Unix() || x.PushAt < sub.Since && x.PublishAt < sub.Since || x.Audience != "all" && !slices.Contains(x.Accounts, user) || x.Release != "" && x.Release != s.options.Version {
				continue
			}
			events = append(events, externalEvent{"news/" + x.Version, "news", "公告 · " + discordLabel(x.Title) + "，请在用户中心查看。"})
		}
	}
	if v.Expiry == (externalChannels{}) && v.Quota == (externalChannels{}) {
		return events, nil
	}
	rows, e := commerceRows(tx, "SELECT account,plan,service,expires FROM commerce_subscriptions WHERE ?='' OR account=? ORDER BY expires DESC", user, user)
	if e != nil {
		return nil, e
	}
	plans := map[string]commercePlan{}
	for _, row := range rows {
		id := row["plan"].(string)
		until := row["expires"].(int64)
		if until <= 0 || row["account"] != user {
			continue
		}
		plan, e := read[commercePlan](tx, "SELECT body FROM commerce_plans WHERE id=?", id)
		if e != nil {
			return nil, e
		}
		plan.Name = discordLabel(plan.Name)
		plans[id] = plan
		if until <= now.AddDate(0, 0, v.Days).Unix() && until > now.Unix()-86400 && until >= sub.Since {
			label := "即将到期"
			if until <= now.Unix() {
				label = "已到期"
			} else if until <= now.Unix()+86400 {
				label = "将在 24 小时内到期"
			}
			events = append(events, externalEvent{fmt.Sprintf("expiry/%s/%d/%s", id, until, label), "expiry", plan.Name + " " + label + " · " + time.Unix(until, 0).UTC().Format("2006-01-02 15:04 UTC")})
		}
	}
	if v.Quota != (externalChannels{}) && len(rows) > 0 {
		cur, e := current(tx)
		if e != nil {
			return nil, e
		}
		batch := customerNoticeBatch{now: now, active: map[string]bool{}}
		if e = batch.entryQuota(tx, user, cur, rows, plans, v.Percent); e != nil {
			return nil, e
		}
		for i, n := range batch.added {
			events = append(events, externalEvent{batch.keys[i], "quota", n.Title + " · " + n.Detail})
		}
	}
	return events, nil
}

type externalDelivery struct {
	Destination, Body string
	Mail              notify.Target
	Keys              []string
}

func (s *Server) prepareExternal(tx *sql.Tx, book externalBook, user, ch string, now time.Time) (externalDelivery, error) {
	var d externalDelivery
	var revision string
	e := tgLoad(tx, externalKey+"/revision", &revision)
	if e != nil || revision != book.Revision {
		return d, e
	}
	sub, ok := book.Users[user]
	if !ok || !book.Policy.Enabled {
		return d, nil
	}
	p := sub.Preferences
	copyToAdmin := ch == "copy"
	if copyToAdmin && (!book.Policy.Copy || !p.Copy) || !copyToAdmin && !p.Expiry.enabled(ch) && !p.Quota.enabled(ch) && !p.News.enabled(ch) {
		return d, nil
	}
	var history externalLedger
	key := externalReceipts(user, ch)
	if e = tgLoad(tx, key, &history); e != nil || history.Next > now.Unix() || history.Last != 0 && history.Last+int64(book.Policy.Hours)*3600 > now.Unix() {
		return d, e
	}
	enabled, e := tgEnabled(tx, user)
	if !enabled || e != nil {
		return d, e
	}
	ids, e := s.externalBindings(tx, user)
	if e != nil {
		return d, e
	}
	live := func(channel string) bool { return ids[channel] != "" && sub.Bindings[channel] == ids[channel] }
	if !copyToAdmin && !live(ch) {
		return d, nil
	}
	var lines []string
	if ch == "smtp" || copyToAdmin {
		n, e := loadNotices(tx)
		if e != nil || !n.find("smtp").Enabled {
			return d, e
		}
		d.Mail = n.find("smtp").Destination
		if copyToAdmin {
			lines = append(lines, "客户提醒副本 · "+user)
		} else {
			u, e := accountRef(tx, user)
			if e != nil {
				return d, e
			}
			d.Mail.Recipient = u.Email
		}
		if d.Mail.Validate() != nil {
			return d, nil
		}
	} else {
		d.Destination, _, e = s.botDestination(tx, user, ch)
		if e != nil || d.Destination == "" {
			return d, e
		}
	}
	events, e := s.externalEvents(tx, user, sub, now)
	if e != nil {
		return d, e
	}
	active := map[string]bool{}
	for _, v := range events {
		channels := map[string]externalChannels{"news": p.News, "quota": p.Quota, "expiry": p.Expiry}[v.Kind]
		if copyToAdmin {
			if v.Kind == "news" || !(channels.Email && live("smtp") || channels.Telegram && live("telegram") || channels.Discord && live("discord")) {
				continue
			}
		} else if !channels.enabled(ch) {
			continue
		}
		if history.Sent[v.Key] {
			active[v.Key] = true
			continue
		}
		if len(d.Keys) < 8 {
			lines = append(lines, v.Text)
			d.Keys = append(d.Keys, v.Key)
		}
	}
	if len(d.Keys) > 0 {
		d.Body = strings.Join(lines, "\n")
		// Reserve before I/O. Crashes cannot hot-loop a failing destination.
		history.Next = now.Unix() + 900
	} else if len(active) == len(history.Sent) {
		return d, nil
	}
	history.Sent = active
	return d, persist.Save(tx, key, history)
}
func (s *Server) dispatchExternal(ctx context.Context, now time.Time, mail func(context.Context, notify.Target, string) error, dm func(context.Context, string, string, string) error) {
	book, e := loadExternal(s.db)
	if e != nil || !book.Policy.Enabled {
		return
	}
	started := time.Now()
	for _, user := range slices.Sorted(maps.Keys(book.Users)) {
		for _, ch := range []string{"smtp", "telegram", "discord", "copy"} {
			if ctx.Err() != nil || !s.appEnabled("commerce") || !s.appEnabled("notifications") {
				return
			}
			s.sendExternal(ctx, book, now.Add(time.Since(started)), user, ch, mail, dm)
		}
	}
}
func (s *Server) sendExternal(ctx context.Context, book externalBook, now time.Time, user, ch string, mail func(context.Context, notify.Target, string) error, dm func(context.Context, string, string, string) error) {
	if ch == "smtp" || ch == "copy" {
		if !noticeDispatch.TryLock() {
			return
		}
		defer noticeDispatch.Unlock()
	}
	var d externalDelivery
	err := s.db.Update(func(tx *sql.Tx) error { var e error; d, e = s.prepareExternal(tx, book, user, ch, now); return e })
	if err != nil || d.Body == "" || ctx.Err() != nil {
		return
	}
	if d.Mail.Kind == "smtp" {
		err = mail(ctx, d.Mail, d.Body)
	} else {
		err = dm(ctx, ch, d.Destination, d.Body)
	}
	_ = s.db.Update(func(tx *sql.Tx) error {
		var l externalLedger
		key := externalReceipts(user, ch)
		if e := tgLoad(tx, key, &l); e != nil {
			return e
		}
		status := "sent"
		if err != nil {
			l.Failed++
			l.Next = now.Unix() + min(int64(21600), int64(900)<<min(l.Failed-1, 5))
			status = "retry"
		} else {
			if l.Sent == nil {
				l.Sent = map[string]bool{}
			}
			for _, k := range d.Keys {
				l.Sent[k] = true
			}
			l.Last = now.Unix()
			l.Failed = 0
			l.Next = 0
		}
		if e := persist.Save(tx, key, l); e != nil {
			return e
		}
		return audit(tx, "system", "customer_delivery_"+status, user+"/"+ch)
	})
}
