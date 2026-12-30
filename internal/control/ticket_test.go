package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func TestTicketToolsIsolation(t *testing.T) {
	s, _ := fixture(t)
	guest := testConsole(t, s)
	admin := guest.login(t)
	user := func(email string) (webClient, string) {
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
		browser := guest
		browser.cookie = w.Result().Cookies()[0]
		return browser, id
	}
	a, aid := user("ticket-a@example.test")
	b, bid := user("ticket-b@example.test")
	const post = "POST /portal/tickets"
	const manage = "POST /commerce/tickets"
	call := func(client webClient, path string, c ticketCommand, want int) []byte {
		t.Helper()
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := client.call(t, path, string(raw), want)
		return out
	}
	create := ticketCommand{Action: "create", Account: aid, Subject: "test", Text: "message", Category: "service", Priority: "normal", File: &ticketUpload{"test.txt", []byte("private-content")}}
	guest.call(t, post, "{}", 401)
	a.call(t, manage, "{}", 401)
	call(a, post, create, 403)
	admin.call(t, "POST /commerce/action", `{"action":"settings","settings":{"tickets":true}}`, 200)
	call(a, post, create, 403) // disabled by default
	a.call(t, post, "{}", 403, func(r *http.Request) { r.Header.Set("Origin", "https://other.test") })
	yes := true
	call(a, post, ticketCommand{Account: aid, Action: "attachments", Enabled: &yes}, 403)
	call(admin, manage, ticketCommand{Action: "attachments", Enabled: &yes}, 200)
	call(b, post, create, 401)
	create.Plan = "unknown"
	call(a, post, create, 404)
	create.Plan = ""
	for _, bad := range []ticketUpload{
		{"../escape.txt", []byte("path")}, {"bad.html", []byte("text")}, {"bin.txt", []byte{0, 1}},
		{"web.txt", []byte("<html>hello</html>")}, {"x.exe.txt", []byte("test")},
	} {
		invalid := create
		invalid.File = &bad
		call(a, post, invalid, 422)
	}
	multi := create
	multi.File = nil
	multi.Files = []ticketUpload{{"ok.log", []byte("text")}, {"invalid.pdf", []byte("%PDF-1.7\n%%EOF")}}
	call(a, post, multi, 422)
	multi.File = create.File
	call(a, post, multi, 422)
	large := create
	large.File = &ticketUpload{"x.txt", bytes.Repeat([]byte("x"), ticketFileLimit+1)}
	call(a, post, large, 413)
	raw, _ := a.call(t, "GET /portal/tickets?account="+aid, "", 200)
	if !bytes.Contains(raw, []byte(`"items":[]`)) {
		t.Fatal("invalid upload created a ticket")
	}
	var created struct{ ID string }
	if err := json.Unmarshal(call(a, post, create, 200), &created); err != nil {
		t.Fatal(err)
	}
	open := ticketCommand{Action: "open", Account: aid, ID: created.ID}
	var info struct {
		Version string
		Files   []ticketFile
	}
	if err := json.Unmarshal(call(a, post, open, 200), &info); err != nil || len(info.Files) != 1 {
		t.Fatal(err)
	}
	file := ticketCommand{Action: "download", Account: bid, ID: created.ID, FileID: info.Files[0].ID}
	call(b, post, file, 404)
	file.Account = aid
	call(b, post, file, 401)
	var uploaded ticketUpload
	if err := json.Unmarshal(call(a, post, file, 200), &uploaded); err != nil || !bytes.Equal(uploaded.Data, create.File.Data) {
		t.Fatal("file mismatch")
	}
	note := ticketCommand{Action: "note", ID: created.ID, Account: aid, Text: "internal-secret", Version: info.Version}
	call(a, post, note, 403)
	call(admin, manage, note, 200)
	call(admin, manage, note, 409)
	legacy, _ := a.call(t, "GET /portal/ticket?id="+created.ID, "", 200)
	for _, data := range [][]byte{legacy, call(a, post, open, 200)} {
		if bytes.Contains(data, []byte("internal-secret")) || bytes.Contains(data, []byte("private-content")) {
			t.Fatal("private content leaked")
		}
	}
	if !bytes.Contains(call(admin, manage, open, 200), []byte("internal-secret")) {
		t.Fatal("missing internal note")
	}
	read := func() string {
		t.Helper()
		if err := json.Unmarshal(call(a, post, open, 200), &info); err != nil {
			t.Fatal(err)
		}
		return info.Version
	}
	reply := ticketCommand{Action: "reply", Account: aid, Text: "response", ID: created.ID, Version: read(),
		Files: []ticketUpload{{"large.log", bytes.Repeat([]byte("a"), ticketFileLimit)}, {"two.txt", []byte("more")}}}
	call(admin, manage, reply, 200)
	call(admin, manage, reply, 409)
	read()
	if len(info.Files) != 3 || info.Files[1].Reply != 2 || info.Files[2].Reply != 2 {
		t.Fatal(info.Files)
	}
	var used int
	if err := persist.Load(s.db, "ticket-bytes/v1/"+aid, &used); err != nil || used != ticketFileLimit+len(create.File.Data)+4 {
		t.Fatal(err, used)
	}
	if err := persist.Save(s.db, "ticket-bytes/v1/"+aid, 16<<20); err != nil {
		t.Fatal(err)
	}
	reply.Version, reply.Files = info.Version, reply.Files[1:]
	call(admin, manage, reply, 413)
	if read() != reply.Version {
		t.Fatal("quota failure persisted a reply")
	}
	other := create
	other.Account, other.Subject, other.File = bid, "test b", nil
	call(b, post, other, 200)
	list := func(c webClient, path string) []ticketTarget {
		t.Helper()
		var result struct{ Items []ticketTarget }
		body, _ := c.call(t, path, "", 200)
		if err := json.Unmarshal(body, &result); err != nil {
			t.Fatal(err)
		}
		return result.Items
	}
	const portal = "GET /portal/tickets?account="
	if len(list(a, portal+aid+"&q=test+b")) != 0 || len(list(b, portal+bid+"&q=test")) != 1 {
		t.Fatal("search crossed owners")
	}
	a.call(t, portal+aid+"&assignee=-", "", 403)
	admin.call(t, "GET /commerce/tickets?page=-1", "", 422)
	admin.call(t, "GET /commerce/tickets?limit=51", "", 422)
	targets := list(admin, "GET /commerce/tickets?category=service&assignee=-")
	if len(targets) != 2 {
		t.Fatal(targets)
	}
	bulk := ticketCommand{Account: aid, Action: "bulk_close", Tickets: targets}
	call(a, post, bulk, 403)
	saved := targets[1]
	targets[1] = targets[0]
	call(admin, manage, bulk, 422)
	targets[1] = ticketTarget{saved.ID, "stale"}
	call(admin, manage, bulk, 409)
	if len(list(admin, "GET /commerce/tickets?state=closed")) != 0 {
		t.Fatal("partial batch committed")
	}
	targets[1] = saved
	call(admin, manage, bulk, 200)
	call(admin, manage, bulk, 409)
	rate := ticketCommand{Account: aid, ID: created.ID, Action: "rate", Version: read(), Rating: 5, Comment: strings.Repeat("字", 501)}
	call(a, post, rate, 422)
	rate.Comment = "满意"
	call(a, post, rate, 200)
	reopen := ticketCommand{Account: bid, ID: created.ID, Action: "reopen", Version: read()}
	call(b, post, reopen, 404)
	reopen.Account = aid
	call(a, post, reopen, 200)
	call(a, post, reopen, 409)
	call(admin, manage, ticketCommand{Action: "close", ID: created.ID, Version: read()}, 200)
	rate.Version = read()
	rate.Rating, rate.Comment = 4, "再次处理"
	call(a, post, rate, 200)
	rate.Version = read()
	call(a, post, rate, 409)
	if !bytes.Contains(call(admin, manage, open, 200), []byte("满意")) {
		t.Fatal("reopening lost feedback")
	}
	snippets := ticketCommand{Account: aid, Action: "snippets", Version: "initial", Snippets: []string{"private-snippet"}}
	call(a, post, snippets, 403)
	call(admin, manage, snippets, 200)
	call(admin, manage, snippets, 409)
	raw, _ = a.call(t, portal+aid, "", 200)
	if bytes.Contains(raw, []byte("private-snippet")) || bytes.Contains(raw, []byte("snippets")) {
		t.Fatal("portal exposed snippets")
	}
	raw, _ = admin.call(t, "GET /commerce/tickets", "", 200)
	var library struct {
		Version string `json:"snippets_version"`
	}
	if json.Unmarshal(raw, &library) != nil || !bytes.Contains(raw, []byte("private-snippet")) {
		t.Fatal("snippet not persisted")
	}
	snippets.Version, snippets.Snippets = library.Version, []string{}
	call(admin, manage, snippets, 200)
	raw, _ = admin.call(t, "GET /commerce/tickets", "", 200)
	if !bytes.Contains(raw, []byte(`"snippets":[]`)) {
		t.Fatal("deleting all snippets restored defaults")
	}
	no := false
	call(admin, manage, ticketCommand{Action: "attachments", Enabled: &no}, 200)
	call(a, post, file, 403)
	admin.call(t, "POST /commerce/action", `{"action":"settings","settings":{}}`, 200)
	call(a, post, open, 403)
}
