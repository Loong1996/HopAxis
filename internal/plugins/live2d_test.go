package plugins

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestLiveBundleOfflineOnly(t *testing.T) {
	fixture := LiveBundle{Format: "hopaxis.live2d.v1", License: "HopAxis test-only adapter", Model: "sample.model3.json", Runtime: []byte("test"), Assets: []LiveAsset{
		{"sample.model3.json", []byte(`{"Version":3,"FileReferences":{"Moc":"x.moc3","Textures":["images/x.png"]}}`)},
		{"x.moc3", []byte("test-only fixture")}, {"images/x.png", []byte("test-only fixture")},
	}}
	path := filepath.Join(t.TempDir(), "bundle.json")
	check := func(v LiveBundle, good bool) {
		t.Helper()
		raw, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(path, raw, 0600); e != nil {
			t.Fatal(e)
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(raw))
		if _, e = ReadLiveBundle(path, digest); (e == nil) != good {
			t.Fatal(good, e)
		}
	}
	check(fixture, true)
	if _, e := ReadLiveBundle(path, ""); e == nil {
		t.Fatal("unsigned source")
	}
	v := fixture
	v.Assets = append(v.Assets, LiveAsset{"https://example.invalid/a.png", []byte("x")})
	check(v, false)
	v = fixture
	v.Assets = append(v.Assets, LiveAsset{"../a.png", []byte("x")})
	check(v, false)
	v = fixture
	v.Assets = append(v.Assets, fixture.Assets[0])
	check(v, false)
	v = fixture
	v.License = ""
	check(v, false)
	v = fixture
	v.Model = "unknown.model3.json"
	check(v, false)
}
