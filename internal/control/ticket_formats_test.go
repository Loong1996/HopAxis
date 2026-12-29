package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestTicketAttachmentTypes(t *testing.T) {
	for _, raw := range []string{`{"name":"a.txt","data":[65,66]}`, `{"name":"a.txt","data":"Zx=="}`} {
		var file ticketUpload
		if json.Unmarshal([]byte(raw), &file) == nil {
			t.Fatal("non-canonical base64 accepted")
		}
	}
	var jpg, pic bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	if err := jpeg.Encode(&jpg, img, nil); err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(&pic, img); err != nil {
		t.Fatal(err)
	}
	var wide bytes.Buffer
	if err := png.Encode(&wide, image.NewGray(image.Rect(0, 0, 8193, 1))); err != nil {
		t.Fatal(err)
	}
	header := "%PDF-1.4\n"
	root := "1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n"
	pages := "2 0 obj\n<< /Type /Pages /Count 0 /Kids [] >>\nendobj\n"
	pdf := []byte(header + root + pages + fmt.Sprintf("xref\n0 3\n0000000000 65535 f \n%010d 00000 n \n%010d 00000 n \ntrailer\n<< /Size 3 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(header), len(header+root), len(header+root+pages)))
	for _, f := range []ticketUpload{
		{"屏幕截图.PNG", pic.Bytes()}, {"error-message.JPEG", jpg.Bytes()}, {"sample.jpg", jpg.Bytes()},
		{"日志.log", []byte("第一行\r\n第二行\t1")}, {"票据.pdf", pdf},
	} {
		if !validTicketFile(f) {
			t.Errorf("rejected valid file %s", f.Name)
		}
	}
	for _, f := range []ticketUpload{
		{"wide.png", wide.Bytes()},
		{"COM1.log", []byte("x")}, {"x.txt", []byte{255}}, {"x.log", []byte("\xef\xbb\xbf<svg onload='run()'>")},
		{"x.txt", pdf}, {"x.png", jpg.Bytes()}, {"x.jpg", pic.Bytes()}, {"x.pdf", pic.Bytes()},
		{"x.png", pic.Bytes()[:pic.Len()-1]}, {"x.png", append(bytes.Clone(pic.Bytes()), 1)},
		{"x.jpg", append(bytes.Clone(jpg.Bytes()), 1, 0xff, 0xd9)},
		{"x.pdf", append(bytes.Clone(pdf), 1)}, {"x.pdf", bytes.Replace(pdf, []byte("/Pages"), []byte("/AA   "), 1)},
		{"x.pdf", bytes.Replace(pdf, []byte("/Pages"), []byte("/#4aS "), 1)},
		{"x.pdf", bytes.Replace(pdf, []byte("xref"), []byte("junk"), 1)},
	} {
		if validTicketFile(f) {
			t.Errorf("accepted invalid file %s", f.Name)
		}
	}
}

func TestTicketLegacyPagination(t *testing.T) {
	s, _ := fixture(t)
	admin := testConsole(t, s).login(t)
	admin.call(t, "POST /commerce/action", `{"action":"settings","settings":{"tickets":true}}`, 200)
	// No metadata or files, as on an older controller. Equal timestamps must
	// still produce disjoint pages, even beyond the former 100-row cutoff.
	if err := s.db.Update(func(tx *sql.Tx) error {
		owner, err := commerceCreate(tx, "legacy-ticket@example.test", []byte("unused"), "")
		if err != nil {
			return err
		}
		for i := range 102 {
			subject := "legacy"
			if i == 0 {
				subject = "legacy 10%_!"
			}
			if _, err = tx.Exec("INSERT INTO commerce_tickets VALUES(?, ?, ?, 'open', ?)", fmt.Sprintf("legacy-%03d", i), owner, subject, 100); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	read := func(query string, n int, more bool) []ticketTarget {
		t.Helper()
		body, _ := admin.call(t, "GET /commerce/tickets?category=general&priority=normal&"+query, "", 200)
		var data struct {
			Items []ticketTarget
			More  bool `json:"has_more"`
		}
		if err := json.Unmarshal(body, &data); err != nil || len(data.Items) != n || data.More != more {
			t.Fatalf("query %s: %s %v", query, body, err)
		}
		return data.Items
	}
	first := read("limit=50&page=1", 50, true)
	last := read("limit=50&page=3", 2, false)
	single := read("q=%25_!", 1, false)
	if first[0].ID != "legacy-101" || last[0].ID != "legacy-001" || last[1] != single[0] || single[0].Version == "" {
		t.Fatal("unexpected page order")
	}
}

func TestTicketAttachmentLimits(t *testing.T) {
	f := ticketUpload{"test.txt", []byte("x")}
	full := ticketUpload{"full.log", bytes.Repeat([]byte("x"), ticketFileLimit)}
	for _, tt := range []struct {
		name    string
		current []ticketFile
		files   []ticketUpload
	}{
		{"per-message-count", nil, []ticketUpload{f, f, f, f}},
		{"per-ticket-count", make([]ticketFile, 6), []ticketUpload{f}},
		{"per-message-bytes", nil, []ticketUpload{full, full, f}},
		{"per-ticket-bytes", []ticketFile{{Size: ticketFileLimit}, {Size: ticketFileLimit}, {Size: ticketFileLimit}, {Size: ticketFileLimit}}, []ticketUpload{f}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// These limits must reject before opening attachment storage.
			err := ticketAttach(nil, ticketCommand{Files: tt.files}, &ticketPolicy{Enabled: true}, &ticketMeta{Files: tt.current}, "owner", 1)
			if reject, ok := err.(*fail); !ok || reject.code != 413 {
				t.Fatal(err)
			}
		})
	}
}
