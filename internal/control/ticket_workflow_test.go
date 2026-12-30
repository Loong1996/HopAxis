package control

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// Locally generated 2x3 solid pixels: lossless, lossy and transparent lossy.
const ticketWebPSample = "UklGRiIAAABXRUJQVlA4TBUAAAAvAYAAAAdQ7jYpBBAABU3/Y0RE/wMA"

func TestTicketStaticImages(t *testing.T) {
	decode := func(v string) []byte { b, e := base64.StdEncoding.DecodeString(v); settlementCheck(t, e); return b }
	lossless := decode(ticketWebPSample)
	lossy := decode("UklGRjwAAABXRUJQVlA4IDAAAAAQAgCdASoCAAMAAUAmJaACdLoB+AH4AAPIAP7qn3/9581gOq/uNf+mijCmPtoAAAA=")
	alpha := decode("UklGRl4AAABXRUJQVlA4WAoAAAAQAAAAAQAAAgAAQUxQSAcAAAAAnJycnJycAFZQOCAwAAAAEAIAnQEqAgADAAFAJiWgAnS6AfgB+AADyAD+6p9//efNYDqv7jX/poowpj7aAAAA")
	for i, b := range [][]byte{lossless, lossy, alpha} {
		if !validTicketFile(ticketUpload{"测试.WeBp", b}) {
			t.Fatalf("valid WebP %d", i)
		}
		for n := range len(b) {
			if validTicketFile(ticketUpload{"bad.webp", b[:n]}) {
				t.Fatalf("truncated WebP %d: %d", i, n)
			}
		}
	}
	change := func(src []byte, at int, v ...byte) []byte {
		dst := bytes.Clone(src)
		copy(dst[at:], v)
		return dst
	}
	extra := append(bytes.Clone(lossless), lossless[12:]...)
	binary.LittleEndian.PutUint32(extra[4:], uint32(len(extra)-8))
	// Structurally correct but undecodable compressed pixels.
	broken := change(lossless, 25, make([]byte, 15)...)
	for i, b := range [][]byte{
		broken, extra, append(bytes.Clone(lossy), 0), change(lossless, len(lossless)-1, 1), change(alpha, 20, 0x12),
		change(alpha, 24, 0xff, 0xff, 0xff), change(alpha, 24, 3), change(alpha, 60, 0xff, 0x3f, 0xff, 0x3f),
		change(lossy, 26, 0x01, 0x20), change(lossy, 26, 0x00, 0x10, 0x00, 0x10),
		change(lossless, 16, 255, 255, 255, 255), change(lossless, 21, 0xff, 0xff, 0xff, 0x0f),
	} {
		if validTicketFile(ticketUpload{"bad.webp", b}) {
			t.Fatalf("accepted invalid WebP %d", i)
		}
	}
	f := image.NewPaletted(image.Rect(0, 0, 2, 3), color.Palette{color.White, color.Black})
	var single, multi bytes.Buffer
	settlementCheck(t, gif.Encode(&single, f, nil))
	settlementCheck(t, gif.EncodeAll(&multi, &gif.GIF{Image: []*image.Paletted{f, f}, Delay: []int{1, 1}}))
	if !validTicketFile(ticketUpload{"one.gif", single.Bytes()}) {
		t.Fatal("single GIF rejected")
	}
	for _, d := range [][]byte{multi.Bytes(), lossless, single.Bytes()[:single.Len()-1], append(bytes.Clone(single.Bytes()), 0), change(single.Bytes(), 6, 255, 255)} {
		if validTicketFile(ticketUpload{"bad.gif", d}) {
			t.Fatal("invalid GIF accepted")
		}
	}
}

type ticketWorkflow struct {
	*inventorySite
	t *testing.T
}

type ticketThreadView struct {
	ID, Version, State, Comment string
	Rating                      int
	History                     []ticketRating
	Files                       []ticketFile
	Notes                       []ticketNote
}

func newTicketWorkflow(t *testing.T) ticketWorkflow {
	f := newInventorySite(t)
	f.admin.call(t, "POST /commerce/action", `{"action":"settings","settings":{"tickets":true}}`, 200)
	return ticketWorkflow{f, t}
}
func (f ticketWorkflow) manage(c ticketCommand, want int) []byte {
	f.t.Helper()
	return inventoryPost(f.t, f.admin, "/commerce/tickets", c, want)
}
func (f ticketWorkflow) userPost(c ticketCommand, want int) []byte {
	f.t.Helper()
	c.Account = f.user
	return inventoryPost(f.t, f.alice, "/portal/tickets", c, want)
}
func (f ticketWorkflow) open(id string) ticketThreadView {
	f.t.Helper()
	return accessRead[ticketThreadView](f.t, f.manage(ticketCommand{Action: "open", ID: id}, 200))
}
func (f ticketWorkflow) create(subject string, files ...ticketUpload) (ticketCommand, string) {
	f.t.Helper()
	c := ticketCommand{Action: "create", Key: identity.Random(), Text: "local body", Subject: subject, Category: "general", Priority: "normal", Files: files}
	return c, accessRead[ticketTarget](f.t, f.userPost(c, 200)).ID
}
func (f ticketWorkflow) current(id, action string) ticketCommand {
	return ticketCommand{Action: action, ID: id, Version: f.open(id).Version}
}
func (f ticketWorkflow) usage(want int) ticketPolicy {
	f.t.Helper()
	var used int
	var p ticketPolicy
	settlementCheck(f.t, persist.Load(f.db, "ticket-files/v1", &p))
	settlementCheck(f.t, persist.Load(f.db, "ticket-bytes/v1/"+f.user, &used))
	if used != want || p.Bytes != want {
		f.t.Fatalf("account=%d site=%d want %d", used, p.Bytes, want)
	}
	return p
}

func TestTicketLifecycleConcurrencyAndLegacyFeedback(t *testing.T) {
	f := newTicketWorkflow(t)
	_, id := f.create("old ticket")
	// An old controller left the score attached even after reopening.
	var old ticketMeta
	settlementCheck(t, persist.Load(f.db, "ticket/v1/"+id, &old))
	old.Rating, old.Comment = 2, "previous round"
	settlementCheck(t, persist.Save(f.db, "ticket/v1/"+id, old))
	view := f.open(id)
	if view.State != "open" || view.Rating != 0 || len(view.History) != 1 || view.History[0].Comment != old.Comment {
		t.Fatal(view)
	}
	start := f.current(id, "start")
	f.userPost(start, 403)
	f.manage(start, 200)
	f.manage(start, 409)
	if f.open(id).State != "processing" {
		t.Fatal("did not start")
	}
	reply := f.current(id, "reply")
	reply.Text = "follow-up"
	f.manage(reply, 200)
	if f.open(id).State != "answered" {
		t.Fatal("reply lost")
	}
	resolve := f.current(id, "resolve")
	f.userPost(resolve, 403)
	inventoryRace(t, "/commerce/tickets", [2]webClient{f.admin, f.admin}, [2]any{resolve, resolve})
	if f.open(id).State != "resolved" {
		t.Fatal("not resolved")
	}
	reply.Version = f.open(id).Version
	f.userPost(reply, 409)
	f.manage(reply, 409)
	inventoryPost(t, f.alice, "/portal/action", map[string]string{"action": "reply", "id": id, "text": "legacy", "account": f.user}, 422)
	rate := f.current(id, "rate")
	rate.Rating, rate.Comment = 4, "resolved"
	f.userPost(rate, 200)
	f.manage(f.current(id, "close"), 200)
	rate.Version = f.open(id).Version
	f.userPost(rate, 409)
	f.manage(f.current(id, "reopen"), 200)
	unread, _ := f.alice.call(t, "GET /portal/tickets?account="+f.user+"&state=unread", "", 200)
	if !bytes.Contains(unread, []byte(id)) {
		t.Fatal("missing unread reopen")
	}
	v := accessRead[ticketThreadView](t, f.userPost(ticketCommand{Action: "open", ID: id}, 200))
	if v.State != "open" || v.Rating != 0 || v.Comment != "" || len(v.History) != 2 || v.History[1].At == 0 {
		t.Fatal(v)
	}
	f.userPost(f.current(id, "close"), 200)
	rate.Version, rate.Rating = f.open(id).Version, 5
	f.userPost(rate, 200)
	if f.open(id).Rating != 5 {
		t.Fatal("second feedback lost")
	}
}

func TestTicketFullQuotaAndPrivateAttachments(t *testing.T) {
	f := newTicketWorkflow(t)
	limits := ticketLimits{Count: 12, Ticket: 20, Account: 24, Site: 32, Notes: true}
	config := ticketCommand{Action: "attachments", Version: "initial", Enabled: new(true), Limits: &limits}
	f.userPost(config, 403)
	limits.Ticket = 21
	f.manage(config, 422)
	limits.Ticket = 20
	limits.Account = 19
	f.manage(config, 422)
	limits.Account = 24
	f.manage(config, 200)
	f.manage(config, 409)
	pair := func(n int) []ticketUpload {
		var fs []ticketUpload
		for i := range 2 {
			k := n*2 + i
			fs = append(fs, ticketUpload{fmt.Sprintf("file%d.log", k), bytes.Repeat([]byte{byte('a' + k)}, ticketFileLimit)})
		}
		return fs
	}
	original, id := f.create("boundary", pair(0)...)
	for i := 1; i < 4; i++ {
		reply := f.current(id, "reply")
		reply.Text = "next"
		reply.Files = pair(i)
		f.userPost(reply, 200)
	}
	note := f.current(id, "note")
	note.Text, note.Key, note.Files = "private-only", identity.Random(), pair(4)
	f.userPost(note, 403)
	f.manage(note, 200)
	f.manage(note, 200)
	p := f.usage(20 << 20)
	v := f.open(id)
	if len(v.Files) != 10 || len(v.Notes) != 1 || v.Files[9].Note != 1 || v.Files[9].Reply != 0 {
		t.Fatal("wrong attachment ownership")
	}
	var legacy struct{ Files []ticketFile }
	settlementCheck(t, persist.Load(f.db, "ticket/v1/"+id, &legacy))
	if len(legacy.Files) != 8 {
		t.Fatal("private attachment in legacy file index")
	}
	data := f.userPost(ticketCommand{Action: "open", ID: id}, 200)
	for _, needle := range []string{v.Files[9].Name, v.Files[8].ID, "private-only", "site_bytes", "account_mib"} {
		if bytes.Contains(data, []byte(needle)) {
			t.Fatalf("leaked %s", needle)
		}
	}
	private := ticketCommand{Action: "download", ID: id, FileID: v.Files[9].ID}
	f.userPost(private, 404)
	private.Account = f.sponsor
	inventoryPost(t, f.bob, "/portal/tickets", private, 404)
	got := accessRead[ticketUpload](t, f.manage(private, 200))
	if !bytes.Equal(got.Data, note.Files[1].Data) {
		t.Fatal("private body mismatch")
	}
	tooMuch := f.current(id, "reply")
	tooMuch.Text = "over quota"
	tooMuch.File = &ticketUpload{"another.txt", []byte("a")}
	f.userPost(tooMuch, 413)
	if f.open(id).Version != tooMuch.Version {
		t.Fatal("quota failure committed reply")
	}
	config.Version = p.version()
	limits.Ticket, limits.Count, limits.Notes = 1, 1, false
	f.manage(config, 200)
	f.manage(private, 404)
	pub := ticketCommand{Action: "download", ID: id, FileID: v.Files[0].ID}
	f.userPost(pub, 200)
	f.usage(20 << 20)
	f.manage(ticketCommand{Action: "attachments", Enabled: new(false)}, 200)
	f.userPost(pub, 403)
	f.manage(f.current(id, "close"), 200)
	purge := f.current(id, "delete")
	purge.Confirm = "永久删除"
	f.manage(purge, 200)
	f.usage(0)
	f.userPost(original, 410)
	f.userPost(pub, 404)
	f.expect(t, 0, "SELECT count(*) FROM commerce_replies WHERE ticket=?", id)
	f.expect(t, 0, "SELECT count(*) FROM commerce_tickets WHERE id=?", id)
	f.expect(t, 0, "SELECT count(*) FROM kv WHERE k LIKE 'ticket-file/v1/%'")
	if err := persist.Load(f.db, "ticket/v1/"+id, &ticketMeta{}); err != sql.ErrNoRows {
		t.Fatal(err)
	}
}

func TestTicketBatchApprovalAndRollback(t *testing.T) {
	f := newTicketWorkflow(t)
	f.manage(ticketCommand{Action: "attachments", Enabled: new(true)}, 200)
	_, a := f.create("archive 1", ticketUpload{"old.txt", []byte("old")})
	_, b := f.create("archive 2", ticketUpload{"old.txt", []byte("old2")})
	targets := func() []ticketTarget { return []ticketTarget{{a, f.open(a).Version}, {b, f.open(b).Version}} }
	c := ticketCommand{Action: "bulk_resolve", Tickets: targets()}
	f.userPost(c, 403)
	c.Tickets[1].Version = "stale"
	f.manage(c, 409)
	if f.open(a).State != "open" {
		t.Fatal("partial resolve")
	}
	c.Tickets = targets()
	f.manage(c, 200)
	c.Action, c.Tickets, c.Confirm = "bulk_delete", targets(), "永久删除"
	f.manage(c, 409)
	f.manage(ticketCommand{Action: "bulk_close", Tickets: targets()}, 200)
	c.Tickets = targets()
	f.userPost(c, 403)
	f.admin.call(t, "POST /staff", `{"username":"alice","password":"alice-login-test","role":"observer","mfa":false}`, 200)
	observer := loginStaff(t, testConsole(t, f.Server), staffCredentials)
	inventoryPost(t, observer, "/commerce/tickets", c, 403)
	c.Confirm = ""
	f.manage(c, 422)
	c.Confirm = "永久删除"
	c.Tickets[1].Version = "stale"
	f.manage(c, 409)
	f.usage(7)
	f.userPost(ticketCommand{Action: "download", ID: a, FileID: f.open(a).Files[0].ID}, 200)
	f.alice.call(t, "GET /portal/tickets?account="+f.user+"&before=12", "", 403)
	f.admin.call(t, "GET /commerce/tickets?before=invalid", "", 422)
	page, _ := f.admin.call(t, "GET /commerce/tickets?state=closed&before=1", "", 200)
	if !strings.Contains(string(page), `"items":[]`) {
		t.Fatal("date filter")
	}
	c.Tickets = targets()
	counts := accessRead[map[string]int](t, f.manage(c, 200))
	if counts["deleted"] != 2 || counts["released_bytes"] != 7 {
		t.Fatal(counts)
	}
	f.usage(0)
	f.manage(c, 404)
}

func TestTicketArchiveKeepsPrivateFilesPrivateOnMerge(t *testing.T) {
	src, dst, _, _, _, id := prepareBusinessMerge(t)
	from := ticketWorkflow{src.inventorySite, t}
	var p ticketPolicy
	settlementCheck(t, persist.Load(src.db, "ticket-files/v1", &p))
	limits := p.limits()
	limits.Notes = true
	from.manage(ticketCommand{Action: "attachments", Version: p.version(), Limits: &limits, Enabled: new(true)}, 200)
	note := from.current(id, "note")
	note.Text = "internal"
	note.File = &ticketUpload{"private.log", []byte("private")}
	from.manage(note, 200)
	from.manage(from.current(id, "resolve"), 200)
	payload, request := mergePlainInput(t, src.Server)
	confirmed, review := reviewMerge(t, dst.admin, request, payload)
	if review.AttachmentBytes != 30 {
		t.Fatalf("incorrect import quota %d", review.AttachmentBytes)
	}
	callMerge(t, dst.admin, "apply", confirmed, payload, 200)
	tid := mappedMerge(t, review, "ticket", id)
	var meta ticketMeta
	settlementCheck(t, persist.Load(dst.db, "ticket/v1/"+tid, &meta))
	if len(meta.InternalFiles) != 1 || meta.InternalFiles[0].Note != 1 || len(meta.Files) != 1 || meta.Files[0].Reply != 1 {
		t.Fatal("merged attachment visibility")
	}
	var data []byte
	settlementCheck(t, persist.Load(dst.db, "ticket-file/v1/"+tid+"/"+meta.InternalFiles[0].ID, &data))
	if string(data) != "private" {
		t.Fatal("internal attachment body")
	}
	dst.expect(t, 1, "SELECT count(*) FROM commerce_tickets WHERE id=? AND state='resolved'", tid)
}

func TestTicketConcurrencyAndPolicyLimits(t *testing.T) {
	f := newTicketWorkflow(t)
	limits := ticketLimits{Count: 6, Ticket: 2, Account: 2, Site: 2}
	edit := ticketCommand{Action: "attachments", Version: "initial", Enabled: new(true), Limits: &limits}
	inventoryRace(t, "/commerce/tickets", [2]webClient{f.admin, f.admin}, [2]any{edit, edit})
	_, a := f.create("limited")
	data := ticketUpload{"concurrent.txt", bytes.Repeat([]byte("a"), 1<<20)}
	reply := f.current(a, "reply")
	reply.File = &data
	reply.Text = "concurrent"
	inventoryRace(t, "/commerce/tickets", [2]webClient{f.admin, f.admin}, [2]any{reply, reply})
	f.usage(1 << 20)
	note := f.current(a, "note")
	note.Text = "off"
	note.File = &data
	f.manage(note, 403)
	f.usage(1 << 20)
	_, b := f.create("second", data)
	f.usage(2 << 20)
	full := ticketCommand{Action: "create", Subject: "third", Text: "local message", Category: "general", Priority: "normal", Account: f.sponsor, File: &ticketUpload{"full.txt", []byte("1")}}
	inventoryPost(t, f.bob, "/portal/tickets", full, 413)
	f.manage(f.current(b, "close"), 200)
	remove := f.current(b, "delete")
	remove.Confirm = "永久删除"
	f.manage(remove, 200)
	f.usage(1 << 20)
	inventoryPost(t, f.bob, "/portal/tickets", full, 200)
	f.expect(t, 1, "SELECT count(*) FROM commerce_tickets WHERE account=?", f.sponsor)
}
