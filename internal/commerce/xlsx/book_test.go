package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

func TestBookSplitAndSafeCells(t *testing.T) {
	var buf bytes.Buffer
	b := New(&buf)
	b.maxRows = 3
	if e := b.Sheet("Charges", []string{"ID", "Amount"}); e != nil {
		t.Fatal(e)
	}
	for _, label := range []string{"=A1+1", "+1+2", "-1+2", "@SUM(A1)", "\t=CMD()", "000012345678901234567890"} {
		if e := b.Row([]Cell{Text(label), Amount("1.123456789012345678", 18)}); e != nil {
			t.Fatal(e)
		}
	}
	if e := b.Close(); e != nil {
		t.Fatal(e)
	}
	r, e := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if e != nil {
		t.Fatal(e)
	}
	parts := 0
	for _, f := range r.File {
		rc, e := f.Open()
		if e != nil {
			t.Fatal(e)
		}
		raw, e := io.ReadAll(rc)
		rc.Close()
		if e != nil {
			t.Fatal(e)
		}
		if strings.HasPrefix(f.Name, "xl/worksheets/") {
			parts++
			if bytes.Count(raw, []byte(`t="inlineStr"`)) != 6 || !bytes.Contains(raw, []byte("A1:B3")) {
				t.Fatal("missing text cells or repeated header")
			}
		}
		d := xml.NewDecoder(bytes.NewReader(raw))
		for {
			token, e := d.Token()
			if e == io.EOF {
				break
			}
			if e != nil {
				t.Fatal(e)
			}
			if start, ok := token.(xml.StartElement); ok && start.Name.Local == "f" {
				t.Fatal("formula injected")
			}
		}
	}
	if parts != 3 || column(27) != "AA" || column(16384) != "XFD" {
		t.Fatal("bad continuation sheets")
	}
}
