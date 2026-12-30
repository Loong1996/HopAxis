package control

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/notify"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func hostCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestHostInventoryV24(t *testing.T) {
	s, guest := noticeRuleFixture(t)
	admin := guest.login(t)
	paths := []string{"GET /hosts/inventory", "POST /hosts/inventory", "GET /hosts/a/public-exit", "POST /hosts/a/public-exit", "GET /hosts/notifications", "POST /hosts/notifications", "POST /hosts/overview"}
	admin.call(t, "POST /staff", `{"username":"alice","password":"alice-login-test","role":"observer","mfa":false}`, 200)
	staff := loginStaff(t, guest, staffCredentials)
	for _, path := range paths {
		guest.call(t, path, "", 401)
		staff.call(t, path, "", 403)
	}
	addr := "/hosts/inventory"
	read := func() hostDirectory {
		b, _ := admin.call(t, "GET "+addr, "", 200)
		var v struct {
			Directory hostDirectory
			Codes     []string
		}
		hostCheck(t, json.Unmarshal(b, &v))
		if len(v.Codes) != 249 {
			t.Fatal(len(v.Codes))
		}
		return v.Directory
	}
	d := read()
	d.Order = []string{"ix", "a"}
	d.Groups = []hostGroup{{"一组", []string{"ix", "a"}}, {"二组", []string{"a"}}}
	d.Countries["a"] = "jp"
	post := func(value hostDirectory, want int) {
		t.Helper()
		admin.call(t, "POST "+addr, themeJSON(t, value), want)
	}
	post(d, 200)
	post(d, 409)
	d = read()
	if d.Revision != 2 || d.Countries["a"] != "JP" || strings.Join(d.Groups[0].Members, ",") != "ix,a" {
		t.Fatal(d)
	}
	d.Groups[0].Name = "二组"
	post(d, 422)
	d.Groups[0].Name = "新组"
	d.Groups[0].Members = []string{"ix", "ix"}
	post(d, 422)
	d.Groups[0].Members = []string{"bad"}
	post(d, 422)
	d.Groups[0].Members = []string{"a", "ix"}
	d.Countries["a"] = "ZZ"
	post(d, 422)
	delete(d.Countries, "a")
	slices.Reverse(d.Groups)
	post(d, 200)
	d = read()
	if d.Groups[1].Name != "新组" {
		t.Fatal(d)
	}
	d.Groups = d.Groups[1:]
	post(d, 200)
	cur, e := current(s.db)
	hostCheck(t, e)
	if cur.Revision != 1 || cur.Catalog.Nodes[0].ID != "a" || len(cur.Catalog.EntryGroups) != 0 {
		t.Fatal("business catalog changed")
	}
	admin.call(t, "POST "+addr, themeJSON(t, d), 403, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") })
	layout := `{"account":"admin","revision":1,"nodes":"cards","motion":"off","hosts":{"density":"compact","order":["country","address","status","rates","cpu","memory","disk","load","connections","drivers","pool","limit","version","last_seen"],"hidden":["memory"],"widths":{"name":178}}}`
	for _, invalid := range []string{strings.Replace(layout, "178", "83", 1), strings.Replace(layout, "compact", "invalid", 1), strings.Replace(layout, "country", "cpu", 1)} {
		admin.call(t, "POST /appearance", invalid, 422)
	}
	admin.call(t, "POST /appearance", layout, 200)
	_, response := admin.call(t, "GET /state", "", 200)
	if !strings.Contains(response.Header.Get("X-HopAxis-Appearance"), `"density":"compact"`) {
		t.Fatal("layout not synced")
	}
}

func TestHostResource72Hours(t *testing.T) {
	s, guest := noticeRuleFixture(t)
	now := time.Now().UTC().Truncate(time.Minute)
	a := spec.NodeStatus{RXRate: 4, TXRate: 5, Resources: &spec.Resources{HasLoad: true, Load: [3]float64{1.5, 0, 0}, TCP: new(uint64), UDP: new(uint64)}}
	hostCheck(t, s.db.Update(func(tx *sql.Tx) error {
		for _, node := range []string{"a", "ix"} {
			for _, minutes := range []int{4321, 4320, 4318, 1500, 1500, 1} {
				if node == "ix" && minutes < 4320 {
					continue
				}
				if e := sampleResources(tx, node, a, now.Add(-time.Duration(minutes)*time.Minute)); e != nil {
					return e
				}
			}
		}
		return nil
	}))
	hostCheck(t, s.expireHostSamples(t.Context(), now))
	if _, err := read[recordPoint](s.db, "SELECT body FROM observe_samples WHERE node=? AND minute>? ORDER BY minute", "ix", int64(0)); err != sql.ErrNoRows {
		t.Fatalf("disconnected host retained expired history: %v", err)
	}
	raw, _ := guest.login(t).call(t, "GET /observe/history?node=a", "", 200)
	var points []recordPoint
	hostCheck(t, json.Unmarshal(raw, &points))
	if len(points) != 3 || points[0].CPU != nil || points[0].Load == nil || *points[0].Load != 1.5 || points[1].RX != 4 || points[2].TCP == nil {
		t.Fatal(string(raw))
	}
}

func TestHostConnectivityMatrix(t *testing.T) {
	s, guest := noticeRuleFixture(t)
	admin := guest.login(t)
	base := time.Now().Add(-time.Hour).UTC()
	a := spec.NodeStatus{ID: "a", Enrolled: true, LastSeen: &base}
	ix := spec.NodeStatus{ID: "ix", Enrolled: true, Online: true, LastSeen: &base}
	c := noticeSettings{Enabled: true, Threshold: 90, Channels: []noticeChannel{{Enabled: true, Destination: notify.Target{Kind: "webhook"}}, {Enabled: true, Destination: notify.Target{Kind: "smtp"}}}}
	tick := func(seconds int, fail string) map[string]string {
		return mockNoticeTick(t, s, c, base.Add(time.Duration(seconds)*time.Second), spec.State{Nodes: []spec.NodeStatus{a, ix}, Catalog: spec.Catalog{Nodes: []spec.Node{{ID: "a", Name: "host-a"}, {ID: "ix", Name: "host-ix"}}}}, fail)
	}
	if len(tick(0, "smtp")) != 2 {
		t.Fatal("default pairing")
	}
	mute := `{"id":"a","revision":1,"policy":{"muted":true,"channels":{}}}`
	admin.call(t, "POST /hosts/notifications", mute, 200)
	admin.call(t, "POST /hosts/notifications", mute, 409)
	a.Online = true
	if v := tick(330, ""); len(v) > 0 {
		t.Fatal("muted retry/recovery", v)
	}
	runNoticeRuleCommand(t, s, base, noticeRuleCommand{Action: "create", Rule: &noticeRuleInput{Name: "断开", Metric: "offline", Enabled: true, Scope: "all", NotifyRecovery: true}})
	a.Online = false
	ix.Error = "fault"
	if v := tick(360, ""); len(v) != 2 || strings.Contains(v["smtp"], "断开") || !strings.Contains(v["smtp"], "执行器异常") {
		t.Fatal(v)
	}
	a.Online = true
	if v := tick(390, ""); len(v) > 0 {
		t.Fatal(v)
	}
	var closed []noticeIncident
	hostCheck(t, tgLoad(s.db, noticeHistoryKey, &closed))
	if len(closed) != 1 || closed[0].Reason != "recovered" {
		t.Fatal(closed)
	}
	b, _ := admin.call(t, "GET /hosts/notifications", "", 200)
	if strings.Count(string(b), `"id":"a"`) != 4 {
		t.Fatal("history missing", string(b))
	}
	admin.call(t, "POST /hosts/notifications", `{"id":"a","revision":2,"policy":{"muted":false,"channels":{"webhook":"down","smtp":"off"}}}`, 200)
	a.Online = false
	if v := tick(420, ""); len(v) != 1 || !strings.Contains(v["webhook"], "断开") {
		t.Fatal(v)
	}
	if v := tick(450, ""); len(v) > 0 {
		t.Fatal(v)
	}
	a.Online = true
	if v := tick(480, ""); len(v) > 0 {
		t.Fatal(v)
	}
}

func TestHostPublicExitGrant(t *testing.T) {
	s, guest := noticeRuleFixture(t)
	admin := guest.login(t)
	peer := join(t, s, "a")
	path := "/hosts/a/public-exit"
	load := func() publicExitView {
		b, _ := admin.call(t, "GET "+path, "", 200)
		var v publicExitView
		hostCheck(t, json.Unmarshal(b, &v))
		return v
	}
	v := load()
	if v.IPv4 || v.IPv6 || v.Identity != identity.Fingerprint(peer) {
		t.Fatal(v)
	}
	body := map[string]any{"identity": v.Identity, "revision": v.Revision, "ipv4": true}
	admin.call(t, "POST "+path, themeJSON(t, body), 422)
	body["confirm"] = true
	admin.call(t, "POST "+path, themeJSON(t, body), 200)
	admin.call(t, "POST "+path, themeJSON(t, body), 409)
	now := time.Now().UTC()
	send := func(m *spec.PublicExitSample, pub []string) spec.Reply {
		r := spec.Report{Status: spec.NodeStatus{ID: "a", Resources: &spec.Resources{SampledAt: now, Public: pub}}}
		if m != nil {
			hostCheck(t, json.Unmarshal([]byte(themeJSON(t, map[string]any{"public_exit": m})), &r))
		}
		reply, e := s.exchange(peer, r)
		hostCheck(t, e)
		return reply
	}
	grant := ""
	for _, f := range send(nil, nil).Features {
		if strings.HasPrefix(f, spec.PublicExitFeature) {
			grant = strings.TrimPrefix(f, spec.PublicExitFeature)
		}
	}
	if !strings.HasPrefix(grant, "4/") {
		t.Fatal("missing grant")
	}
	m := &spec.PublicExitSample{At: now.Unix(), Grant: grant, IPv4: "8.8.8.8", IPv6: "2606:4700:4700::1111"}
	send(m, nil)
	if v = load(); v.Fallback4 != "8.8.8.8" || v.Fallback6 != "" {
		t.Fatal(v)
	}
	st, e := status(s.db, "a")
	hostCheck(t, e)
	if ips := dnsAddresses(spec.Node{}, st, now); len(ips) != 0 {
		t.Fatal("NAT auto-published")
	}
	send(nil, []string{"8.8.4.4"})
	if load().Fallback4 != "" {
		t.Fatal("public interface must win")
	}
	body["revision"] = v.Revision
	body["ipv4"] = false
	admin.call(t, "POST "+path, themeJSON(t, body), 200)
	send(m, nil)
	if load().Fallback4 != "" {
		t.Fatal("revoked grant")
	}
}

func TestHostOverviewScope(t *testing.T) {
	s, guest := noticeRuleFixture(t)
	admin := guest.login(t)
	alice, aid := bulletinUser(t, s, guest, "alice@example.test")
	_, bid := bulletinUser(t, s, guest, "bob@example.test")
	now := time.Now().UTC()
	day := now.Format(time.DateOnly)
	old := now.AddDate(0, 0, -1).Format(time.DateOnly)
	hostCheck(t, s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		cur.Revision++
		for i, account := range []string{aid, bid} {
			id := []string{"a", "ix"}[i]
			service := "ss-" + id
			cur.Catalog.Services = append(cur.Catalog.Services, spec.Service{ID: service, Owner: "selfservice-" + account})
			cur.Plan.Routes = append(cur.Plan.Routes, spec.Route{ServiceID: service, Entry: id, ListenerIDs: []string{"listener-" + id}})
			if e = persist.Save(tx, "selfservice/"+account, selfRecord{Owned: map[string]bool{service: true}}); e != nil {
				return e
			}
			if e = saveBatch(tx, id, spec.Batch{ID: "batch-test-" + id, Usage: []spec.Usage{
				{Day: day, NodeID: id, Role: "entry", ServiceID: service, ListenerID: "listener-" + id, RX: uint64(i+1) * 100},
				{Day: old, NodeID: id, Role: "entry", ServiceID: service, ListenerID: "listener-" + id, RX: 9999},
				{Day: day, NodeID: id, Role: "transit", ServiceID: service, ListenerID: "extra-" + id, RX: 9999},
			}}); e != nil {
				return e
			}
			if _, e = tx.Exec("INSERT INTO pay_orders(id,account,request,provider,merchant,live,cents,state,created,settled,transaction_id) VALUES(?,?,?,?,?,?,?,?,?,?,?)", id, account, id, "fixture", "local", 1, 123+i, "paid", now.Unix(), now.Unix(), "private-order-"+id); e != nil {
				return e
			}
			if i == 1 {
				if e = savePaymentDetail(tx, id, &paymentDetail{Price: paymentPrice{Cents: 124, Minor: 1234, Currency: "USD", Precision: 2}}); e != nil {
					return e
				}
			}
		}
		if e = commitVersion(tx, cur, spec.Job{Actor: "admin"}); e != nil {
			return e
		}
		return persist.Save(tx, hostJournalKey, hostJournal{Events: []hostTransition{{now.Unix(), "a", true}, {now.Unix(), "ix", false}}})
	}))
	a := &s.sources
	a.mu.Lock()
	a.session = "test"
	a.hours = 24
	a.records = map[sourceRecord]sourceCounters{
		{sourceKey{netip.MustParseAddr("223.5.5.5"), "a", "ss-a"}, now.Unix() / 3600, aid}: {RX: 321},
		{sourceKey{netip.MustParseAddr("8.8.8.8"), "ix", "ss-ix"}, now.Unix() / 3600, bid}: {RX: 777},
	}
	a.mu.Unlock()
	path := "POST /hosts/overview"
	body := themeJSON(t, overviewFilter{day, day, aid})
	alice.call(t, path, body, 401)
	admin.call(t, path, themeJSON(t, overviewFilter{day, old, aid}), 422)
	admin.call(t, path, themeJSON(t, overviewFilter{day, day, "nonexistent"}), 422)
	raw, _ := admin.call(t, path, body, 200)
	var out hostOverview
	hostCheck(t, json.Unmarshal(raw, &out))
	if strings.Contains(string(raw), bid) || strings.Contains(string(raw), "private-order-") || strings.Contains(string(raw), "223.5.5.5") || out.Total != 100 || len(out.Services) != 1 || len(out.Users) != 1 || len(out.Days) != 1 || len(out.Events) != 1 || len(out.Hosts) != 1 || len(out.Areas) != 1 || out.Areas[0].RX != 321 || len(out.Receipts) != 4 || out.Receipts[0].Amount != "1.23" {
		t.Fatal(string(raw))
	}
	raw, _ = admin.call(t, path, themeJSON(t, overviewFilter{day, day, ""}), 200)
	if !strings.Contains(string(raw), `"amount":"12.34"`) || !strings.Contains(string(raw), `"total":300`) {
		t.Fatal(string(raw))
	}
}

func TestHostInventoryRemovalV24(t *testing.T) {
	s, guest := noticeRuleFixture(t)
	admin := guest.login(t)
	peer := join(t, s, "a")
	admin.call(t, "POST /hosts/a/public-exit", themeJSON(t, map[string]any{"identity": identity.Fingerprint(peer), "confirm": true, "ipv4": true}), 200)
	admin.call(t, "POST /hosts/notifications", `{"id":"a","revision":1,"policy":{"muted":true,"channels":{}}}`, 200)
	admin.call(t, "POST /hosts/inventory", `{"revision":1,"catalog":1,"groups":[{"name":"北","members":["a"]}],"order":["a","ix"],"countries":{"a":"HK"}}`, 200)
	hostCheck(t, s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		nodes := cur.Catalog.Nodes
		cur.Revision++
		cur.Catalog.Nodes = nodes[1:]
		if e = commitVersion(tx, cur, spec.Job{Actor: "admin"}); e != nil {
			return e
		}
		cur.Revision++
		cur.Catalog.Nodes = nodes
		return commitVersion(tx, cur, spec.Job{Actor: "admin"})
	}))
	b, _ := admin.call(t, "GET /hosts/inventory", "", 200)
	if !strings.Contains(string(b), `"members":[]`) || strings.Contains(string(b), `"a":"HK"`) {
		t.Fatal("recreated host inherited metadata")
	}
	m, e := readHostMatrix(s.db)
	hostCheck(t, e)
	if m.Hosts["a"].Muted {
		t.Fatal("recreated host inherited mute")
	}
	var g publicExitGrant
	if e = persist.Load(s.db, exitKey("a"), &g); e != sql.ErrNoRows {
		t.Fatal("grant retained", e)
	}
}

func TestHostConnectivityWithoutChannels(t *testing.T) {
	s, guest := noticeRuleFixture(t)
	peer := join(t, s, "a")
	admin := guest.login(t)
	admin.call(t, "POST /hosts/notifications", `{"id":"a","revision":1,"policy":{"muted":true,"channels":{}}}`, 200)
	hostCheck(t, s.checkNotices(t.Context()))
	seen := time.Now().UTC().Add(-time.Minute)
	st := spec.NodeStatus{ID: "a", LastSeen: &seen}
	body, e := json.Marshal(st)
	hostCheck(t, e)
	_, e = s.db.Exec("UPDATE nodes SET status=?, token='', expires=0 WHERE id=?", body, "a")
	hostCheck(t, e)
	hostCheck(t, s.checkNotices(t.Context()))
	hostCheck(t, s.checkNotices(t.Context()))
	_, e = s.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: "a"}})
	hostCheck(t, e)
	hostCheck(t, s.checkNotices(t.Context()))
	var j hostJournal
	hostCheck(t, tgLoad(s.db, hostJournalKey, &j))
	if len(j.Events) != 2 || j.Events[0].Online || !j.Events[1].Online {
		t.Fatal(j)
	}
}

func TestHostPublicExitBoundaries(t *testing.T) {
	now := time.Now().UTC()
	g := publicExitGrant{Revision: 1, Key: "a", Grant: "46/test", Sample: &spec.PublicExitSample{Grant: "46/test", At: now.Unix(), IPv4: "8.8.4.4", IPv6: "2606:4700:4700::1111"}}
	st := spec.NodeStatus{Enrolled: true, Online: true, Resources: &spec.Resources{SampledAt: now, Addresses: []string{"10.1.2.3"}}}
	if v := g.view("a", st, now); v.Fallback4 == "" || v.Fallback6 == "" {
		t.Fatal(v)
	}
	if v := g.view("new", st, now); v.IPv4 || v.IPv6 || v.Fallback4 != "" {
		t.Fatal("replacement inherited authorization")
	}
	for _, at := range []int64{now.Unix() + 1, now.Unix() - 180} {
		g.Sample.At = at
		if v := g.view("a", st, now); v.Fallback4 != "" || v.Fallback6 != "" {
			t.Fatal("stale or future observation", v)
		}
	}
	g.Sample.At = now.Unix()
	g.Sample.IPv4 = "192.168.0.1"
	g.Sample.IPv6 = "::ffff:8.8.4.4"
	if v := g.view("a", st, now); v.Fallback4 != "" || v.Fallback6 != "" {
		t.Fatal("non-public address", v)
	}
}
