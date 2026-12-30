package archive

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"io/fs"
	"testing"
)

func TestSingleJSONArchives(t *testing.T) {
	const name = "plugin.json"
	raw := []byte(`{"name":"业务交接"}`)
	for _, format := range []string{"zip", "tgz"} {
		pack := func(files map[string][]byte) []byte {
			b, e := Pack(format, files)
			if e != nil {
				t.Fatal(e)
			}
			return b
		}
		good := pack(map[string][]byte{name: raw})
		encoded := base64.StdEncoding.EncodeToString(good)
		got, e := Upload("", encoded, name, 4096)
		if e != nil || !bytes.Equal(got, raw) {
			t.Fatal(format, e)
		}
		if _, e = Upload("{}", encoded, name, 4096); e == nil {
			t.Fatal("ambiguous body")
		}
		for i, bad := range [][]byte{
			pack(map[string][]byte{name: raw, "second.json": raw}),
			pack(map[string][]byte{"unknown.json": raw}),
			pack(map[string][]byte{name: bytes.Repeat(raw, 20000)}),
			pack(map[string][]byte{name: {0xff}}),
			good[:len(good)-3], append(bytes.Clone(good), 'x'),
		} {
			if _, e = Open(bad, name, 4096); e == nil {
				t.Errorf("%s accepted %d", format, i)
			}
		}
	}
	for _, label := range []string{"../plugin.json", "/plugin.json", "link", "duplicate"} {
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		h := &zip.FileHeader{Name: label}
		if label == "link" {
			h.Name = name
			h.SetMode(fs.ModeSymlink | 0600)
		}
		if label == "duplicate" {
			h.Name = name
			w.Create(name)
		}
		f, e := w.CreateHeader(h)
		if e != nil {
			t.Fatal(e)
		}
		f.Write(raw)
		w.Close()
		if _, e = Open(buf.Bytes(), name, 4096); e == nil {
			t.Fatal(label)
		}
	}
}
