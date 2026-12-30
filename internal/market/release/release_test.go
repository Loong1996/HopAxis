package release

import (
	"archive/zip"
	"bytes"
	"io"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/market"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

func TestMarketRelease(t *testing.T) {
	b, e := Bundle("zip")
	if e != nil {
		t.Fatal(e)
	}
	second, _ := Bundle("zip")
	if !bytes.Equal(b, second) {
		t.Fatal("non-reproducible")
	}
	reader, e := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if e != nil {
		t.Fatal(e)
	}
	files := map[string]string{}
	for _, f := range reader.File {
		r, e := f.Open()
		if e != nil {
			t.Fatal(e)
		}
		raw, e := io.ReadAll(r)
		r.Close()
		if e != nil {
			t.Fatal(e)
		}
		files[f.Name] = string(raw)
	}
	if len(files) != len(plugins.Market())+4 || files["market.json"] != market.Example {
		t.Fatal("incomplete release")
	}
	for _, p := range append(plugins.Market(), plugins.Builtin()) {
		m, _ := p.Verify()
		if files[p.Source+"-"+m.ID+".json"] != p.Manifest {
			t.Fatal(m.ID)
		}
	}
}
