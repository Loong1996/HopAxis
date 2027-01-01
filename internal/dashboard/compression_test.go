package dashboard

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
)

func TestEmbeddedRepresentation(t *testing.T) {
	h := Handler()
	raw, err := bundle.ReadFile("assets/style.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, accept, region string
		status                 int
		zip                    bool
	}{
		{"GET", "gzip, deflate, br", "", 200, true},
		{"HEAD", "GZip", "", 200, true},
		{"GET", "br, gzip;q=0", "", 200, false},
		{"GET", "gzip;q=0.4, identity;q=0.8", "", 200, false},
		{"GET", "gzip;q=0, *;q=1", "", 200, false},
		{"GET", "gzip;q=NaN", "", 200, false},
		{"GET", "*", "", 200, true},
		{"GET", "identity;q=0,gzip;q=0", "", 406, false},
		{"GET", "gzip", "bytes=5-9", 206, false},
		{"GET", "gzip,identity;q=0", "bytes=5-9", 200, true},
	} {
		req := httptest.NewRequest(tc.method, "/assets/style.css", nil)
		req.Header.Set("Accept-Encoding", tc.accept)
		if tc.region != "" {
			req.Header.Set("Range", tc.region)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		head := w.Header()
		if w.Code != tc.status || (head.Get("Content-Encoding") == "gzip") != tc.zip || head.Get("Vary") != "Accept-Encoding" || head.Get("Cache-Control") != "no-store" {
			t.Fatalf("case %+v: %d %#v", tc, w.Code, head)
		}
		if tc.status == 406 {
			continue
		}
		if tc.method == "HEAD" {
			if w.Body.Len() != 0 || head.Get("Content-Length") != strconv.Itoa(len(compressed.encode("assets/style.css", raw))) {
				t.Fatal("bad compressed HEAD")
			}
			continue
		}
		if tc.status == 206 {
			if !bytes.Equal(w.Body.Bytes(), raw[5:10]) {
				t.Fatal("invalid range")
			}
			continue
		}
		data := w.Body.Bytes()
		if tc.zip {
			if len(data) >= len(raw) || head.Get("Content-Length") != strconv.Itoa(len(data)) {
				t.Fatal("invalid encoded size")
			}
			z, err := gzip.NewReader(w.Body)
			if err != nil {
				t.Fatal(err)
			}
			data, err = io.ReadAll(z)
			if err != nil || z.Close() != nil {
				t.Fatal("bad gzip")
			}
		}
		if !bytes.Equal(data, raw) {
			t.Fatal("static representation differs")
		}
	}
}

func TestConcurrentEmbeddedCompression(t *testing.T) {
	var wg sync.WaitGroup
	var encoder staticEncoder
	for i := range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			key := strconv.Itoa(i % 8)
			body := bytes.Repeat([]byte(key), 1024)
			data := encoder.encode(key, body)
			g, err := gzip.NewReader(bytes.NewReader(data))
			if err != nil {
				t.Error(err)
				return
			}
			got, err := io.ReadAll(g)
			if err != nil || g.Close() != nil || !bytes.Equal(body, got) {
				t.Errorf("wrong response for asset %s", key)
			}
		}()
	}
	wg.Wait()
	if len(encoder.files) != 8 {
		t.Fatal("wrong number of cache entries")
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/admin", nil)
	r.Header.Add("Accept-Encoding", "gzip")
	Handler().ServeHTTP(w, r)
	if w.Header().Get("X-HopAxis-UI-SHA256") != UIFingerprint {
		t.Fatal("wrong mobile bundle fingerprint")
	}
}
