package plugins

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func signPluginCatalog(t *testing.T, key ed25519.PrivateKey, data string) []byte {
	t.Helper()
	payload := []byte(data)
	raw, err := json.Marshal(map[string][]byte{"payload": payload, "signature": ed25519.Sign(key, payload)})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

const remoteExample = `{"id":"sample","version":"1.0.0","name":"测试","description":"只读","actions":["node.info"]}`

func catalogFixture(manifest string) string {
	return fmt.Sprintf(`{"format":"hopaxis.plugins.v1","source":"lab","revision":1,"packages":[{"sha256":"%x","manifest":%q}]}`, sha256.Sum256([]byte(manifest)), manifest)
}

func TestPluginRemoteSignature(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(pub)
	endpoint := "https://catalog.invalid/plugins"
	remote, err := NewRemote(endpoint, "lab", key)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "http://host", "https:///nohost", "https://user:secret@host", "https://host/#test", "https://host?url=other"} {
		if _, err := NewRemote(bad, "lab", key); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	for _, setup := range [][2]string{{"hopaxis", key}, {"", key}, {"lab", ""}, {"lab", strings.Repeat("0", 64)}} {
		if _, err := NewRemote(endpoint, setup[0], setup[1]); err == nil {
			t.Fatal("unsafe config")
		}
	}
	valid := catalogFixture(remoteExample)
	good := signPluginCatalog(t, priv, valid)
	if c, err := remote.Verify(good); err != nil || c.Revision != 1 || len(c.Packages) != 1 || c.Packages[0].Manifest != remoteExample {
		t.Fatal(c, err)
	}
	_, other, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{signPluginCatalog(t, other, valid), append(good, '{'), []byte(strings.Replace(string(good), "{", `{"signature":"",`, 1))} {
		if _, err := remote.Verify(bad); err == nil {
			t.Fatal("invalid envelope")
		}
	}
	start := strings.Index(valid, "[") + 1
	for _, bad := range []string{
		strings.Replace(valid, "lab", "other", 1),
		strings.Replace(valid, "revision", "Revision", 1),
		strings.Replace(valid, `"revision":1`, `"revision":0`, 1),
		strings.Replace(valid, "{", `{"revision":1,`, 1),
		strings.Replace(valid, `"sha256":"`, `"sha256":"x`, 1),
		strings.Replace(valid, `"manifest":`, `"script":"x","manifest":`, 1),
		valid[:start] + valid[start:len(valid)-2] + "," + valid[start:],
		valid + "{}",
		catalogFixture(strings.Replace(remoteExample, "sample", "bbr", 1)),
		catalogFixture(strings.Replace(remoteExample, "node.info", "bbr.apply", 1)),
		catalogFixture(strings.Replace(remoteExample, "node.info", "exec", 1)),
	} {
		if _, err := remote.Verify(signPluginCatalog(t, priv, bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestPluginRemoteHTTPS(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	raw := signPluginCatalog(t, priv, catalogFixture(remoteExample))
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected headers or method")
		}
		switch r.URL.Path {
		case "/ok":
			w.Write(raw)
		case "/redirect":
			http.Redirect(w, r, "/ok", 302)
		case "/large":
			w.(http.Flusher).Flush()
			io.WriteString(w, strings.Repeat(" ", maxRemoteSize+1))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	for i, path := range []string{"/ok", "/redirect", "/large", "/missing"} {
		r, err := NewRemote(srv.URL+path, "lab", hex.EncodeToString(pub))
		if err != nil {
			t.Fatal(err)
		}
		r.client.Transport.(*http.Transport).TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		if calls.Load() != int32(i) {
			t.Fatal("implicit request")
		}
		c, err := r.Fetch(t.Context())
		if (err == nil) != (path == "/ok") || calls.Load() != int32(i+1) {
			t.Fatalf("%s %v %v", path, c, err)
		}
	}
}
