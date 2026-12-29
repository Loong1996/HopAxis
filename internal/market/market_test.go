package market

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
)

func exampleModule(t *testing.T) Manifest {
	t.Helper()
	c, err := ExampleSource().Verify([]byte(Example))
	if err != nil || len(c.Packages) != 2 {
		t.Fatal("invalid bundled example", err)
	}
	return c.Packages[0].Manifest
}

func TestMarketExampleAndFormat(t *testing.T) {
	c, err := ExampleSource().Verify([]byte(Example))
	if err != nil {
		t.Fatal(err)
	}
	for i, file := range []string{"maintenance", "harbor"} {
		raw, err := os.ReadFile("../../modules/" + file + ".json")
		if err != nil || c.Packages[i].SHA256 != digest(raw) {
			t.Fatal("example manifest mismatch", file, err)
		}
	}
	m := exampleModule(t)
	if !m.Compatible("v2.1.0") || !m.Compatible("2.10.0") {
		t.Fatal("range")
	}
	for _, host := range []string{"", "v2", "2.0.99", "v3.0.0", "v2.1.1-rc.1", "02.1.0"} {
		if m.Compatible(host) {
			t.Errorf("accepted %q", host)
		}
	}
	for _, mutate := range []func(*Manifest){
		func(p *Manifest) { p.Fields[0].Type = "javascript" },
		func(p *Manifest) { p.Permissions = append(p.Permissions, "node.exec") },
		func(p *Manifest) { p.States[0].Next = []string{"missing"} },
		func(p *Manifest) { p.States[0].Next = nil },
		func(p *Manifest) { p.Cards[0].Sum = "title" },
		func(p *Manifest) { p.Requires = []Dependency{{ID: p.ID, Min: "1.0.0"}} },
		func(p *Manifest) { p.Name = "<iframe>" },
		func(p *Manifest) { p.Version = "1.0" },
	} {
		p := exampleModule(t)
		mutate(&p)
		if err := p.Validate(); err == nil {
			t.Error("accepted unsafe manifest", p)
		}
	}
}

func TestMarketSignatureAndSHA(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	s := Source{ID: "testing", Key: fmt.Sprintf("%x", pub)}
	b, _ := json.Marshal(exampleModule(t))
	signed := func(manifest, hash string) []byte {
		data, _ := json.Marshal(index{format, s.ID, 1, []entry{{manifest, hash}}})
		raw, _ := json.Marshal(envelope{data, ed25519.Sign(priv, data)})
		return raw
	}
	raw := signed(string(b), digest(b))
	if _, err := s.Verify(raw); err != nil {
		t.Fatal(err)
	}
	other := s
	other.ID = "different"
	if _, err := other.Verify(raw); err == nil {
		t.Fatal("accepted other source")
	}
	for _, prefix := range []string{`"script":"alert()",`, `"id":"mod-duplicate",`, `"ID":"mod-alias",`, `"html":"<script>",`} {
		invalid := "{" + prefix + string(b[1:])
		if _, err := s.Verify(signed(invalid, digest([]byte(invalid)))); err == nil {
			t.Errorf("accepted %s", prefix)
		}
	}
	altered := slices.Clone(raw)
	altered[len(raw)-8] ^= 1
	for _, bad := range [][]byte{altered, append(raw, '0'), signed(string(b), digest(nil)), []byte(Example), make([]byte, MaxSize+1)} {
		if _, err := s.Verify(bad); err == nil {
			t.Fatal("bad envelope or digest")
		}
	}
}

type mirrorTransport func(*http.Request) (*http.Response, error)

func (f mirrorTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMarketMirrorFailover(t *testing.T) {
	source := ExampleSource()
	config := func(url string) string {
		return fmt.Sprintf(`[{"id":"demo","key":%q,"mirrors":[%q]}]`, source.Key, url)
	}
	for _, addr := range []string{"http://local.test", "https://user@local.test", "https://local.test/?x", "https://local.test/#x"} {
		if _, err := Sources(config(addr)); err == nil {
			t.Fatal("accepted invalid mirror", addr)
		}
	}
	if _, err := Sources(config("https://first.test/index")); err != nil {
		t.Fatal(err)
	}
	source.Mirrors = []string{"https://first.test/a", "https://second.test/b", "https://third.test/c"}
	calls := 0
	c, err := source.fetch(t.Context(), mirrorTransport(func(r *http.Request) (*http.Response, error) {
		if calls >= 3 || source.Mirrors[calls] != r.URL.String() {
			t.Fatal("unexpected mirror or redirect", r.URL)
		}
		res := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(Example))}
		switch calls {
		case 0:
			res.StatusCode = 302
			res.Header.Set("Location", "https://redirect.test")
		case 1:
			res.Body = io.NopCloser(strings.NewReader("invalid"))
		}
		calls++
		return res, nil
	}))
	if err != nil || calls != 3 || c.Raw != Example {
		t.Fatal("failover", calls, err)
	}
}

func TestMarketBoundedThemeZip(t *testing.T) {
	for _, tc := range []struct {
		name  string
		n     int
		valid bool
	}{
		{"theme.json", 10, true}, {"../bad", 10, false}, {"link\\name", 10, false}, {"theme.json", 512<<10 + 1, false},
	} {
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		file, err := w.Create(tc.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = file.Write(make([]byte, tc.n)); err != nil {
			t.Fatal(err)
		}
		if err = w.Close(); err != nil {
			t.Fatal(err)
		}
		if err = validateBundle(base64.StdEncoding.EncodeToString(buf.Bytes())); (err == nil) != tc.valid {
			t.Fatalf("%v: %v", tc, err)
		}
	}
	if validateBundle(strings.Repeat("A", base64.StdEncoding.EncodedLen(MaxBundleSize)+4)) == nil {
		t.Fatal("oversized ZIP")
	}
}
