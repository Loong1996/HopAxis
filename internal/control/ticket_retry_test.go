package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func TestTicketRetryAndDuplicateFiles(t *testing.T) {
	s, _ := fixture(t)
	guest := testConsole(t, s)
	admin := guest.login(t)
	admin.call(t, "POST /commerce/action", `{"action":"settings","settings":{"tickets":true}}`, 200)
	admin.call(t, "POST /commerce/tickets", `{"action":"attachments","enabled":true}`, 200)
	user := func(email string) (webClient, string) {
		t.Helper()
		var id string
		if err := s.db.Update(func(tx *sql.Tx) error {
			var err error
			id, err = commerceCreate(tx, email, []byte("unused"), "")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		if err := s.commerceSession(w, id); err != nil {
			t.Fatal(err)
		}
		client := guest
		client.cookie = w.Result().Cookies()[0]
		return client, id
	}
	a, aid := user("retry-a@example.test")
	b, bid := user("retry-b@example.test")
	post := func(client webClient, path string, c ticketCommand, want int) []byte {
		t.Helper()
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := client.call(t, "POST /"+path+"/tickets", string(raw), want)
		return out
	}
	first := ticketUpload{"sample.txt", []byte("local sample")}
	c := ticketCommand{Account: aid, Action: "create", Subject: "retry", Text: "local test", Category: "general", Priority: "normal", Files: []ticketUpload{first}, Key: "short"}
	post(a, "portal", c, 422)
	c.Key = "retry_test_12345"
	for _, f := range []ticketUpload{{"SAMPLE.txt", []byte("other")}, {"other.txt", first.Data}} {
		c.Files = []ticketUpload{first, f}
		post(a, "portal", c, 422)
	}
	var policy ticketPolicy
	if err := persist.Load(s.db, "ticket-files/v1", &policy); err != nil || policy.Bytes != 0 {
		t.Fatal(err, policy)
	}
	c.Files = []ticketUpload{first}
	created := post(a, "portal", c, 200)
	var item ticketTarget
	if err := json.Unmarshal(created, &item); err != nil || item.ID == "" {
		t.Fatal(err)
	}
	post(b, "portal", c, 401)
	other := c
	other.Account = bid
	if bytes.Equal(post(b, "portal", other, 200), created) {
		t.Fatal("receipt crossed accounts")
	}
	changed := c
	changed.Files = []ticketUpload{{first.Name, []byte("different")}}
	post(a, "portal", changed, 409)
	open := ticketCommand{Action: "open", Account: aid, ID: item.ID}
	var thread struct {
		ID, Account, Version string
		Files                []ticketFile
		Messages             []json.RawMessage
	}
	read := func(n int) {
		t.Helper()
		err := json.Unmarshal(post(a, "portal", open, 200), &thread)
		if err != nil || thread.ID != item.ID || thread.Account != aid || len(thread.Files) != n || len(thread.Messages) != n {
			t.Fatal(err, thread)
		}
	}
	read(1)
	reply := ticketCommand{ID: item.ID, Action: "reply", Key: c.Key, Version: thread.Version, Text: "reply", File: &first}
	post(admin, "commerce", reply, 422)
	read(1)
	if thread.Version != reply.Version {
		t.Fatal("rejected attachment changed the ticket")
	}
	reply.File = &ticketUpload{first.Name, []byte("updated sample")}
	result := post(admin, "commerce", reply, 200)
	// Simulate losing both responses, then replaying after the version advanced.
	if !bytes.Equal(post(a, "portal", c, 200), created) || !bytes.Equal(post(admin, "commerce", reply, 200), result) {
		t.Fatal("retry returned a different receipt")
	}
	read(2)
	var used int
	if err := persist.Load(s.db, "ticket-bytes/v1/"+aid, &used); err != nil || used != len(first.Data)+len(reply.File.Data) {
		t.Fatal(err, used)
	}
	if err := persist.Load(s.db, "ticket-files/v1", &policy); err != nil || policy.Bytes != used+len(first.Data) {
		t.Fatal(err, policy)
	}
	list, _ := a.call(t, "GET /portal/tickets?account="+aid, "", 200)
	var resultList struct {
		Account string
		Items   []ticketTarget
	}
	if err := json.Unmarshal(list, &resultList); err != nil || resultList.Account != aid || len(resultList.Items) != 1 || resultList.Items[0].ID != item.ID {
		t.Fatal(err, resultList)
	}
	reply.Text = "different"
	post(admin, "commerce", reply, 409)
	reply.Key = ""
	post(admin, "commerce", reply, 409)
	read(2)
}
