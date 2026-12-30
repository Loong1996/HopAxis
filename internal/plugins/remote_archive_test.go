package plugins

import (
	"crypto/ed25519"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/market/archive"
)

func TestPluginPinnedArchiveFetch(t *testing.T) {
	pub, key, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	signed := signPluginCatalog(t, key, catalogFixture(remoteExample))
	for _, format := range []string{"zip", "tgz"} {
		b, e := archive.Pack(format, map[string][]byte{"plugins.json": signed})
		if e != nil {
			t.Fatal(e)
		}
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.Path != "/pin" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.ContentLength != 0 {
				t.Error("unexpected credentials, payload or destination")
			}
			w.Write(b)
		}))
		remote, e := NewRemote(server.URL+"/pin", "lab", hex.EncodeToString(pub))
		if e != nil {
			t.Fatal(e)
		}
		remote.client.Transport.(*http.Transport).TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		c, e := remote.Fetch(t.Context())
		server.Close()
		if e != nil || c.Raw != string(signed) || len(c.Packages) != 1 {
			t.Fatal("archive verification failed", e)
		}
	}
}
