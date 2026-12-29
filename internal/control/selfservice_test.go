package control

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestSelfServiceIsolationAndReclaim(t *testing.T) {
	s, c := fixture(t)
	c.Templates = []spec.Template{{ID: "tpl-private", Name: "internal-template", Driver: "native", Protocol: "tcp", Allow: []string{"10.1.0.1"}, Paths: []spec.Path{{Entry: "ix"}}}}
	c.Destinations = []spec.Destination{{ID: "secret-dest", Name: "internal-destination", Target: "private.example:443"}}
	submit(t, s, c, 1)
	peer := join(t, s, "ix")
	guest := testConsole(t, s)
	admin := guest.login(t)
	makeUser := func(email string) (string, webClient) {
		var id string
		err := s.db.Update(func(tx *sql.Tx) error {
			var e error
			id, e = commerceCreate(tx, email, []byte("password-hidden"), "")
			return e
		})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		if err = s.commerceSession(w, id); err != nil {
			t.Fatal(err)
		}
		user := guest
		user.cookie = w.Result().Cookies()[0]
		return id, user
	}
	a, alice := makeUser("alice@example.test")
	b, bob := makeUser("bob@example.test")
	const post = "POST /portal/selfservice"
	const get = "GET /portal/selfservice"
	guest.call(t, get, "", 401)
	guest.call(t, post, "{}", 401)
	admin.call(t, get, "", 401)
	alice.call(t, "GET /selfservice", "", 401)
	alice.call(t, get+"?account="+b, "", 401)
	alice.call(t, post, `{"targets":{}}`, 400)
	alice.call(t, post, `{"target":"127.0.0.1:22"}`, 400)
	alice.call(t, post, `{}`, 403, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") })
	alice.call(t, post, `{}`, 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	type response struct {
		Version  int64
		Revision int64
		Grant    selfGrant
		Rules    []struct {
			ID, Name  string
			Port      int
			Disabled  bool
			Endpoints []string
		}
		Status string
	}
	state := func(client webClient) response {
		t.Helper()
		body, _ := client.call(t, get, "", 200)
		for _, secret := range []string{"internal-", "private.example", "secret-dest", "tpl-private", "password-hidden", "@example.test", "10.1.0.1"} {
			if strings.Contains(string(body), secret) {
				t.Fatalf("leaked %s in %s", secret, body)
			}
		}
		var out response
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	send := func(client webClient, cmd selfCommand, want int) string {
		t.Helper()
		body, _ := json.Marshal(cmd)
		endpoint := post
		if client.cookie == admin.cookie {
			endpoint = "POST /selfservice"
		}
		result, _ := client.call(t, endpoint, string(body), want)
		var out struct{ ID string }
		if err := json.Unmarshal(result, &out); err != nil {
			t.Fatal(err)
		}
		return out.ID
	}
	var applied int64
	var operation string
	ack := func(port int) {
		t.Helper()
		report := spec.Report{Status: spec.NodeStatus{ID: "ix", Drivers: []string{"native"}}, Applied: applied, Operation: operation}
		rep, err := s.exchange(peer, report)
		if err != nil || rep.Target == nil {
			t.Fatalf("assignment missing %v", err)
		}
		next := rep.Target
		if port == 0 && len(next.Listeners) != 0 || port != 0 && (len(next.Listeners) != 1 || next.Listeners[0].Port != port || next.Listeners[0].Target != "private.example:443") {
			t.Fatal(next)
		}
		applied, operation = next.Generation, next.Operation
		report.Applied, report.Operation = applied, operation
		if _, err = s.exchange(peer, report); err != nil {
			t.Fatal(err)
		}
	}
	grant := selfCommand{Account: a, Action: "grant", Revision: 2, Grant: &selfGrant{First: 20001, Last: 20003, Limit: 1, Templates: []selfOption{{"tpl-private", "入口 A"}}, Destinations: []selfOption{{"secret-dest", "落地 B"}}}}
	send(alice, grant, 403)
	send(admin, grant, 200)
	send(admin, grant, 409)
	st := state(alice)
	if len(st.Grant.Templates) != 1 || st.Grant.Templates[0].Label != "入口 A" || len(st.Grant.Destinations) != 1 {
		t.Fatal(st)
	}
	create := selfCommand{Account: a, Action: "create", Name: "alice-rule", Revision: st.Revision, Version: st.Version, Template: st.Grant.Templates[0].ID, Destination: st.Grant.Destinations[0].ID, Port: 20001}
	send(bob, create, 401)
	bad := create
	bad.Port = 20004
	send(alice, bad, 403)
	bad = create
	bad.Destination = "secret-dest"
	send(alice, bad, 403)
	id := send(alice, create, 200)
	if id == "" || state(alice).Status != "pending" {
		t.Fatal("expected pending")
	}
	ack(20001)
	st = state(alice)
	if len(st.Rules) != 1 || len(st.Rules[0].Endpoints) != 1 || st.Rules[0].Endpoints[0] != "10.1.0.2:20001" {
		t.Fatal(st)
	}
	if other := state(bob); len(other.Rules) != 0 || other.Grant.Enabled {
		t.Fatal(other)
	}
	send(bob, selfCommand{Action: "delete", Account: b, ID: id, Revision: st.Revision}, 404)
	create.Version, create.Revision = st.Version, st.Revision
	send(alice, create, 409)
	edit := create
	edit.Action, edit.ID, edit.Port = "update", id, 20002
	send(alice, edit, 200)
	ack(20002)
	st = state(alice)
	if st.Rules[0].Port != 20002 {
		t.Fatal(st)
	}
	activeRev := st.Revision
	cmd := selfCommand{Account: a, Revision: st.Revision, Version: st.Version, Action: "disable"}
	send(admin, cmd, 200)
	st = state(alice)
	if st.Grant.Enabled || len(st.Grant.Templates) > 0 {
		t.Fatal(st)
	}
	cmd.ID, cmd.Version, cmd.Action = id, st.Version, "start"
	send(alice, cmd, 403)
	cmd.Action = "stop"
	send(alice, cmd, 200)
	ack(0)
	st = state(alice)
	if !st.Rules[0].Disabled || len(st.Rules[0].Endpoints) > 0 {
		t.Fatal(st)
	}
	cmd.Revision, cmd.Version, cmd.Action = st.Revision, st.Version, "delete"
	send(alice, cmd, 200)
	if len(state(alice).Rules) != 0 {
		t.Fatal("rule not reclaimed")
	}
	if _, err := s.preview("admin", 0, spec.Catalog{}, &activeRev); err == nil {
		t.Fatal("rollback revived rule")
	}
	// A second account has its own options. Disabling its login cannot
	// prevent an administrator from stopping and reclaiming its rules.
	grant.Account, grant.Revision = b, state(bob).Revision
	send(admin, grant, 200)
	st = state(bob)
	create.Account, create.Revision, create.Version = b, st.Revision, st.Version
	send(bob, create, 403)
	create.Template, create.Destination = st.Grant.Templates[0].ID, st.Grant.Destinations[0].ID
	send(bob, create, 200)
	ack(20001)
	st = state(bob)
	cmd = selfCommand{Account: b, Revision: st.Revision, Version: st.Version, Action: "disable"}
	send(admin, cmd, 200)
	admin.call(t, "POST /commerce/action", `{"action":"account","account":"`+b+`","enabled":false}`, 200)
	bob.call(t, get, "", 401)
	adminState := func() response {
		t.Helper()
		raw, _ := admin.call(t, "GET /selfservice?account="+b, "", 200)
		var data response
		if err := json.Unmarshal(raw, &data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	cmd.Action, cmd.Version = "stop_all", adminState().Version
	send(admin, cmd, 200)
	ack(0)
	st = adminState()
	if len(st.Rules) != 1 || !st.Rules[0].Disabled {
		t.Fatal(st)
	}
	cmd.Action, cmd.Version, cmd.Revision = "delete_all", st.Version, st.Revision
	send(admin, cmd, 200)
	if len(adminState().Rules) != 0 {
		t.Fatal("admin reclaim failed")
	}
	if body, _ := admin.call(t, "GET /audit", "", 200); !strings.Contains(string(body), "selfservice_delete_all") || !strings.Contains(string(body), "selfservice_create") {
		t.Fatal("audit missing")
	}
	alice.call(t, "POST /portal/logout", "{}", 200)
	alice.call(t, get, "", 401)
}

func TestSelfServicePortIsolation(t *testing.T) {
	rec := selfRecord{Grant: selfGrant{First: 20001, Last: 20002}, Owned: map[string]bool{"mine": true}}
	old := spec.Plan{Routes: []spec.Route{{ServiceID: "subscription", Port: 20001, Endpoint: "entry.example:20001"}}}
	next := spec.Plan{Routes: []spec.Route{old.Routes[0], {ServiceID: "mine", Port: 20002, Endpoint: "entry.example:30000"}}}
	if selfCheckRoutes(old, next, rec, "mine") == nil {
		t.Fatal("external port escaped grant")
	}
	next.Routes[1].Endpoint = "entry.example:20002"
	if err := selfCheckRoutes(old, next, rec, "mine"); err != nil {
		t.Fatal(err)
	}
	next.Routes[0].Port++
	if selfCheckRoutes(old, next, rec, "mine") == nil {
		t.Fatal("subscription port changed")
	}
}
