package updatecenter

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type webStub func(*http.Request) (*http.Response, error)

func (f webStub) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMetadataPolicy(t *testing.T) {
	t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
	t.Setenv("HOPAXIS_UPDATE_INDEX", "")
	var calls int
	status := 200
	payload := `{"tag_name":"v2.10.0","assets":[{"name":"HopAxis-android.apk","state":"uploaded"},{"name":"HopAxis-unsigned.apk","state":"uploaded"},{"name":"HopAxis-unsigned.ipa","state":"uploaded"}]}`
	rt := webStub(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{Request: r, Header: http.Header{"Location": []string{"https://elsewhere.example/"}}, StatusCode: status, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})
	for _, raw := range []string{"", "http://example.test", "https://u@example.test", "https://github.com./x", "https://api.github.com/x", "https://example.test/path?secret=1"} {
		t.Setenv("HOPAXIS_UPDATE_INDEX", raw)
		if _, err := check(t.Context(), "", rt); err == nil {
			t.Fatal(raw)
		}
	}
	if calls != 0 {
		t.Fatal("unexpected metadata traffic", calls)
	}
	t.Setenv("HOPAXIS_UPDATE_INDEX", "https://example.test/index.json")
	r, e := check(t.Context(), "", rt)
	if e != nil || r.Android || r.AndroidUnsigned || r.IOS || !Newer(r.Version, "v2.9.0") {
		t.Fatal(r, e)
	}
	t.Setenv("HOPAXIS_MIRROR_ONLY", "0")
	t.Setenv("HOPAXIS_UPDATE_INDEX", "")
	r, e = check(t.Context(), "", rt)
	if e != nil || !r.Android || !r.AndroidUnsigned || !r.IOS {
		t.Fatal(r, e)
	}
	status = 302
	if _, err := check(t.Context(), "", rt); err == nil || calls != 3 {
		t.Fatal("redirect not refused")
	}
	status = 200
	payload = `{"tag_name":"v2.10.0","android":true,"assets":[{"name":"HopAxis-unsigned.apk","state":"uploaded"}]}`
	if r, e := check(t.Context(), "", rt); e != nil || r.Android || !r.AndroidUnsigned || r.IOS {
		t.Fatal(r, e)
	}
	payload = `{"tag_name":"v2.10.0","android_unsigned":true,"assets":[{"name":"HopAxis-unsigned.apk","state":"open"}]}`
	if r, e := check(t.Context(), "", rt); e != nil || r.AndroidUnsigned {
		t.Fatal(r, e)
	}
	for _, bad := range []string{`{"tag_name":"v2.9.0","prerelease":true}`, `{"tag_name":"v2.9.0","draft":true}`, `{"tag_name":"2.3"}`, strings.Repeat(" ", (1<<20)+1)} {
		payload = bad
		if _, err := check(t.Context(), "", rt); err == nil {
			t.Fatal("invalid release")
		}
	}
}
func TestOfflineVersionOrdering(t *testing.T) {
	dir := t.TempDir()
	for _, v := range []string{"dev", "v2.9.0", "v2.10.0", "v2.1.100", "v2.20.0-rc.1", "v3.0.0"} {
		p := filepath.Join(dir, v)
		if e := os.Mkdir(p, 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(filepath.Join(p, "SHA256SUMS"), []byte("test"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	r, err := Check(t.Context(), dir)
	if err != nil || r.Version != "v2.10.0" {
		t.Fatal(r, err)
	}
}
