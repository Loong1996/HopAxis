package plugins

import (
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
)

func TestPluginSourceConfiguration(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(pub)
	const url = "https://catalog.invalid/site.json"
	offline := fmt.Sprintf(`{"source":"lab","key":%q}`, key)
	online := fmt.Sprintf(`{"source":"cn","key":%q,"url":%q}`, key, url)
	if r, err := ParseSources("", "", "", ""); err != nil || len(r) != 0 {
		t.Fatal(r, err)
	}
	r, err := ParseSources("["+offline+","+online+"]", url, "legacy", key)
	if err != nil || len(r) != 3 || r[0].Source() != "legacy" || r[1].Host() != "" || r[2].Host() != "catalog.invalid" {
		t.Fatal(r, err)
	}
	if _, err := r[1].Fetch(t.Context()); err == nil {
		t.Fatal("offline-only source attempted a fetch")
	}
	raw := signPluginCatalog(t, priv, catalogFixture(remoteExample))
	if _, err := r[1].Verify(raw); err != nil {
		t.Fatal(err)
	}
	if _, err := r[2].Verify(raw); err == nil {
		t.Fatal("even a shared key must not authenticate a different source")
	}

	for _, cfg := range []string{
		"null", "{}", "[null]", "[" + offline + "," + offline + "]", "[" + offline + "][]",
		strings.Replace(offline, "lab", "hopaxis", 1),
		"[" + strings.Replace(offline, "lab", "legacy", 1) + "]",
		"[" + strings.Replace(offline, "lab", "hopaxis", 1) + "]",
		"[" + strings.Replace(online, "https:", "http:", 1) + "]",
		"[" + strings.Replace(online, url, "", 1) + "]",
		"[" + strings.Replace(online, "source", "Source", 1) + "]",
		"[" + strings.Replace(online, "{", `{"key":"b",`, 1) + "]",
		"[" + strings.Replace(online, "{", `{"script":"b",`, 1) + "]",
		"[" + strings.Replace(online, "{", `{"url":"",`, 1) + "]",
		"[" + strings.Replace(offline, key, "bad", 1) + "]",
		"[" + online + "," + strings.Replace(offline, "lab", "cn", 1) + "]",
		strings.Repeat(" ", 64<<10) + "[]",
	} {
		if v, err := ParseSources(cfg, url, "legacy", key); err == nil || len(v) != 0 {
			t.Fatalf("partially accepted invalid configuration: %.240s", cfg)
		}
	}
	if _, err := ParseSources("["+online+"]", "", "legacy", key); err == nil {
		t.Fatal("incomplete legacy triple must not become offline-only")
	}
	var entries []string
	for i := range 16 {
		entries = append(entries, strings.Replace(online, "cn", fmt.Sprintf("cn-%d", i), 1))
	}
	cfg := "[" + strings.Join(entries, ",") + "]"
	if v, err := ParseSources(cfg, "", "", ""); err != nil || len(v) != 16 {
		t.Fatal(v, err)
	}
	if _, err := ParseSources(cfg, url, "legacy", key); err == nil {
		t.Fatal("accepted 17 sources")
	}
}
