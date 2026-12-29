package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func bulletinUser(t *testing.T, s *Server, guest webClient, email string) (webClient, string) {
	t.Helper()
	var user string
	if err := s.db.Update(func(tx *sql.Tx) error {
		var err error
		user, err = commerceCreate(tx, email, []byte("test"), "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if err := s.commerceSession(w, user); err != nil {
		t.Fatal(err)
	}
	guest.cookie = w.Result().Cookies()[0]
	return guest, user
}

func TestBulletinPortal(t *testing.T) {
	s, _ := fixture(t)
	guest := testConsole(t, s)
	admin := guest.login(t)
	alice, uid := bulletinUser(t, s, guest, "bulletin@example.test")
	bob, other := bulletinUser(t, s, guest, "other@example.test")
	const api = "POST /bulletins"
	const ack = "POST /portal/bulletins"
	const get = "GET /portal/bulletins?account="
	guest.call(t, "GET /bulletins", "", 401)
	alice.call(t, "GET /bulletins", "", 401)
	admin.call(t, "POST /staff", `{"username":"alice","password":"alice-login-test","role":"observer","mfa":false}`, 200)
	staff := loginStaff(t, guest, staffCredentials)
	key, _ := admin.call(t, "POST /keys", `{"name":"bulletin test","scope":"write"}`, 200)
	var credential struct{ Token string }
	if err := json.Unmarshal(key, &credential); err != nil || credential.Token == "" {
		t.Fatal("missing test API key", err)
	}
	writer := admin
	writer.token = credential.Token
	for _, client := range []webClient{staff, writer} {
		client.call(t, "GET /bulletins", "", 403)
		client.call(t, api, "{}", 403)
	}
	admin.call(t, get+uid, "", 401)
	alice.call(t, get+other, "", 401)
	alice.call(t, get+uid, "", 403, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") })
	alice.call(t, ack, "{}", 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	alice.call(t, ack, "{}", 403, func(r *http.Request) { r.Header.Set("Origin", "https://other.test") })
	alice.call(t, ack, `{"item":{}}`, 400)
	post := func(c webClient, path string, payload any, code int) map[string]string {
		t.Helper()
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		result, _ := c.call(t, path, string(raw), code)
		if path != api {
			return nil
		}
		var data map[string]string
		if err = json.Unmarshal(result, &data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	inbox := func(c webClient, id string) bulletinInbox {
		t.Helper()
		raw, _ := c.call(t, get+id, "", 200)
		var in bulletinInbox
		if err := json.Unmarshal(raw, &in); err != nil {
			t.Fatal(err)
		}
		if in.Account != id || bytes.Contains(raw, []byte(`"accounts"`)) || bytes.Contains(raw, []byte(`"audience"`)) {
			t.Fatal("customer audience exposed")
		}
		if id == other && bytes.Contains(raw, []byte("PRIVATE")) {
			t.Fatal("targeted announcement exposed")
		}
		return in
	}
	draft := bulletinDraft{bulletinText: bulletinText{Title: "PRIVATE", Body: "维护计划\n第二行", Important: true}, Audience: "accounts", Accounts: []string{uid}}
	cmd := bulletinCommand{Action: "create", Version: "0", Item: &draft}
	draft.Accounts = nil
	post(admin, api, cmd, 422)
	draft.Accounts = []string{uid, uid}
	post(admin, api, cmd, 422)
	draft.Accounts = []string{"unknown"}
	post(admin, api, cmd, 422)
	draft.Accounts = []string{uid}
	draft.Title = "<script>alert(1)</script>"
	post(admin, api, cmd, 422)
	draft.Title = "PRIVATE"
	draft.ExpiresAt = time.Now().Unix() - 1
	post(admin, api, cmd, 422)
	draft.ExpiresAt = 0
	result := post(admin, api, cmd, 200)
	post(admin, api, cmd, 409)
	id := result["id"]
	first := inbox(alice, uid)
	second := inbox(bob, other)
	if first.Unread != 1 || first.Urgent != "PRIVATE" || len(second.Items) != 0 {
		t.Fatal(first, second)
	}
	raw, _ := alice.call(t, "GET /portal/state", "", 200)
	var state struct {
		Bulletins bulletinSummary `json:"bulletins"`
	}
	if err := json.Unmarshal(raw, &state); err != nil || first.bulletinSummary != state.Bulletins {
		t.Fatal("missing portal summary", err)
	}
	read := bulletinReadCommand{Action: "read", ID: id, Account: uid, Version: first.Version}
	post(bob, ack, read, 401)
	post(bob, ack, bulletinReadCommand{Action: "read", ID: id, Account: other, Version: second.Version}, 404)
	post(alice, ack, read, 200)
	post(alice, ack, read, 409)
	confirmed := inbox(alice, uid)
	if confirmed.Unread != 0 || confirmed.Urgent != "" || !confirmed.Items[0].Read {
		t.Fatal(confirmed)
	}
	read.Version = confirmed.Version
	post(alice, ack, read, 200)
	raw, _ = admin.call(t, "GET /bulletins", "", 200)
	var board struct {
		bulletinBoard
		Reads map[string]int `json:"reads"`
	}
	if json.Unmarshal(raw, &board) != nil || len(board.Items) != 1 || board.Reads[board.Items[0].Version] != 1 || board.Version != result["version"] {
		t.Fatal("receipt count or version", string(raw))
	}
	draft.Audience = "all"
	draft.Accounts = nil
	draft.Title = "更新"
	cmd.Action, cmd.Version, cmd.ID = "edit", board.Version, id
	result = post(admin, api, cmd, 200)
	post(alice, ack, read, 409)
	if inbox(alice, uid).Unread != 1 || inbox(bob, other).Unread != 1 {
		t.Fatal("edited edition suppressed")
	}
	post(alice, ack, bulletinReadCommand{Action: "read_all", Account: uid, Version: inbox(alice, uid).Version}, 200)
	if inbox(alice, uid).Unread != 0 || inbox(bob, other).Unread != 1 {
		t.Fatal("shared receipt")
	}
	post(admin, api, bulletinCommand{Action: "withdraw", Version: result["version"], ID: id}, 200)
	if len(inbox(alice, uid).Items) != 0 || inbox(bob, other).Unread != 0 {
		t.Fatal("withdrawn bulletin still visible")
	}
	admin.call(t, "POST /apps", `{"action":"disable","id":"bulletins","revision":1}`, 200)
	admin.call(t, "GET /bulletins", "", 404)
	alice.call(t, get+uid, "", 404)
	raw, _ = alice.call(t, "GET /portal/state", "", 200)
	if bytes.Contains(raw, []byte(`"bulletins":{`)) {
		t.Fatal("disabled summary exposed")
	}
}

func TestBulletinWindow(t *testing.T) {
	s, _ := fixture(t)
	err := s.db.Update(func(tx *sql.Tx) error {
		b := bulletinBoard{Version: "0"}
		d := bulletinDraft{bulletinText: bulletinText{Title: "scheduled", Body: "ok", PublishAt: 100, ExpiresAt: 200}, Audience: "all"}
		if err := b.change(tx, bulletinCommand{Version: "0", Action: "create", Item: &d}, 80); err != nil {
			return err
		}
		before, err := b.inbox(tx, "customer", 99)
		if err != nil {
			return err
		}
		live, err := b.inbox(tx, "customer", 100)
		if err != nil {
			return err
		}
		after, err := b.inbox(tx, "customer", 200)
		if err != nil {
			return err
		}
		if before.Unread != 0 || before.NextIn != 1 || live.Unread != 1 || live.NextIn != 100 || live.Version == before.Version || after.Unread != 0 || after.NextIn != 0 || after.Version == live.Version {
			t.Fatal(before, live, after)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
