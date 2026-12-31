package distribution

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type pinTransport func(*http.Request) (*http.Response, error)

func (f pinTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOfficialDigestFixedSource(t *testing.T) {
	t.Setenv("HOPAXIS_MIRROR_ONLY", "")
	const version = "v2.6.1"
	pin := strings.Repeat("ac", 32)
	for _, tt := range []struct {
		name   string
		code   int
		body   string
		wantOK bool
	}{
		{"line", 200, pin + "\n", true},
		{"raw", 200, pin, true},
		{"empty", 200, "", false},
		{"truncated", 200, pin[1:], false},
		{"multiple", 200, pin + "\n" + pin, false},
		{"nonhex", 200, strings.Repeat("g", 64), false},
		{"unpublished", 404, pin, false},
		{"redirect", 302, pin, false},
		{"too-large", 200, pin + strings.Repeat("\n", 200), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			got, err := officialDigest(t.Context(), version, pinTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != "GET" || r.URL.String() != "https://raw.githubusercontent.com/Loong1996/HopAxis/main/scripts/release-pins/v2.6.1.sha256" ||
					r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
					t.Fatal("unexpected pin request")
				}
				return &http.Response{StatusCode: tt.code, Body: io.NopCloser(strings.NewReader(tt.body)),
					Header: http.Header{"Location": {"https://external.invalid/untrusted"}}}, nil
			}))
			if calls != 1 || (err == nil) != tt.wantOK || tt.wantOK && got != pin || !tt.wantOK && got != "" {
				t.Fatalf("requests %d, pin %q, error %v", calls, got, err)
			}
		})
	}
	reject := pinTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected outbound request")
		return nil, nil
	})
	for _, invalid := range []string{"dev", "latest", "v2.3.1/../../pin", "v2.3.1?x"} {
		if _, err := officialDigest(t.Context(), invalid, reject); err == nil {
			t.Fatal(invalid)
		}
	}
	t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
	if _, err := officialDigest(t.Context(), version, reject); err == nil {
		t.Fatal("mirror-only host accepted a GitHub lookup")
	}
}
