package plugins

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestLiveBundleOfflineOnly(t *testing.T) {
	var b bytes.Buffer
	if e := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 16, 16))); e != nil {
		t.Fatal(e)
	}
	const header = `{"Version":3,"FileReferences":{"Moc":"x.moc3","Textures":["images/x.png"]`
	model := func(extra string) LiveLook {
		return LiveLook{"Sun", "Gold", "sample.model3.json", []LiveAsset{
			{"sample.model3.json", []byte(header + extra + "}}")}, {"x.moc3", []byte("MOC3 test-only fixture")}, {"images/x.png", b.Bytes()},
		}}
	}
	picture := LiveLook{"Sun", "Silver", "x.png", []LiveAsset{{"x.png", b.Bytes()}}}
	path := filepath.Join(t.TempDir(), "bundle.json")
	write := func(raw []byte) string {
		t.Helper()
		if e := os.WriteFile(path, raw, 0600); e != nil {
			t.Fatal(e)
		}
		return fmt.Sprintf("%x", sha256.Sum256(raw))
	}
	check := func(want bool, looks ...LiveLook) {
		t.Helper()
		raw, e := json.Marshal(LiveBundle{"hopaxis.live2d.v2", "Own test material", looks})
		if e != nil {
			t.Fatal(e)
		}
		pin := write(raw)
		if _, e = ReadLiveBundle(path, pin); (e == nil) != want {
			t.Fatal(want, e)
		}
	}
	check(true, model(""), picture)
	check(true, picture)
	check(false)
	check(false, picture, picture)
	check(false, model(`,"Pose":"../x.json"`))
	check(false, model(`,"Pose":"https://example.invalid/foo.json"`))
	check(false, model(`,"Motions":{"Tap":[{"File":"x.moc3","Sound":"x.wav"}]}`))
	check(false, model(`,"Moc":"x.moc3"`))
	check(false, model(`,"script":"alert(1)"`))
	check(false, LiveLook{"x", "y", "x.png", []LiveAsset{{"x.png", []byte("<svg/>")}}})
	for _, name := range []string{"x.moc3", "extra.png", "https://example.invalid/a.png", "../a.png", ".hidden/a.png", "a.js"} {
		v := model("")
		v.Assets = append(v.Assets, LiveAsset{name, b.Bytes()})
		check(false, v)
	}
	legacy := write([]byte(`{"format":"hopaxis.live2d.v1","runtime":"YWxlcnQoMSk="}`))
	if _, e := ReadLiveBundle(path, legacy); e == nil {
		t.Fatal("legacy script bundle")
	}
	if _, e := ReadLiveRuntime(path, legacy); e == nil {
		t.Fatal("non-preset runtime")
	}
	raw, _ := json.Marshal(LiveBundle{"hopaxis.live2d.v2", "test", []LiveLook{picture}})
	pin := write(raw)
	if _, e := ReadLiveBundle(path, ""); e == nil {
		t.Fatal("no pin")
	}
	if _, e := ReadLiveBundle(path, legacy); e == nil {
		t.Fatal("wrong pin")
	}
	if e := os.Chmod(path, 0666); e != nil {
		t.Fatal(e)
	}
	if _, e := ReadLiveBundle(path, pin); e == nil {
		t.Fatal("writable file")
	}
}
