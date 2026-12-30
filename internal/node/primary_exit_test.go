package node

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type exitMock func(*http.Request) (*http.Response, error)

func (m exitMock) RoundTrip(r *http.Request) (*http.Response, error) { return m(r) }

func TestHostPublicExitSafety(t *testing.T) {
	for _, tc := range []struct {
		v4            bool
		status        int
		payload, want string
	}{
		{true, 200, "8.8.4.4\n", "8.8.4.4"}, {false, 200, "2606:4700:4700::1111", "2606:4700:4700::1111"},
		{true, 301, "8.8.4.4", ""}, {true, 200, "10.0.0.1", ""}, {true, 200, "100.64.0.1", ""}, {true, 200, "127.0.0.1", ""},
		{true, 200, "::ffff:8.8.4.4", ""}, {false, 200, "8.8.4.4", ""}, {false, 200, "2001:db8::1", ""},
		{true, 200, "8.8.4.4\n8.8.8.8", ""}, {true, 200, "8.8.4.4" + strings.Repeat(" ", 64), ""},
	} {
		count := 0
		got := readExit(t.Context(), tc.v4, exitMock(func(req *http.Request) (*http.Response, error) {
			count++
			if req.Method != "GET" || req.URL.String() != "https://"+exitService(tc.v4)+"/" || req.Header.Get("Authorization") != "" {
				t.Fatal(req.URL)
			}
			return &http.Response{Body: io.NopCloser(strings.NewReader(tc.payload)), Header: http.Header{"Location": []string{"https://example.invalid/"}}, StatusCode: tc.status}, nil
		}))
		if count != 1 || got != tc.want {
			t.Errorf("%+v => %s", tc, got)
		}
	}
	tr := exitTransport(true)
	if tr.Proxy != nil || tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("unsafe transport")
	}
	if _, err := tr.DialContext(t.Context(), "tcp", "127.0.0.1:443"); err == nil {
		t.Fatal("unexpected destination accepted")
	}
}

func TestHostPublicExitDisabled(t *testing.T) {
	var sampler exitSampler
	var wg sync.WaitGroup
	for _, features := range [][]string{nil, {"observe-v1"}, {"observe-v1", spec.PublicExitFeature + "foo/"}, {spec.PublicExitFeature + "4/key"}} {
		sampler.report(&spec.Resources{})
		sampler.update(t.Context(), features, time.Now(), &wg)
		if sampler.result != nil {
			t.Fatal("unauthorized query")
		}
	}
	sampler.report(&spec.Resources{Public: []string{"8.8.8.8", "2606:4700:4700::1111"}})
	sampler.update(t.Context(), []string{"observe-v1", spec.PublicExitFeature + "46/key"}, time.Now(), &wg)
	if sampler.result != nil {
		t.Fatal("query despite local candidates")
	}
}

func TestHostPublicExitSchedule(t *testing.T) {
	now := time.Now()
	var p exitSampler
	var wg sync.WaitGroup
	features := []string{"observe-v1", spec.PublicExitFeature + "46/one"}
	sample := &spec.Resources{Public: []string{"8.8.4.4"}}
	var calls int
	lookup := func(ctx context.Context, v4 bool) string {
		calls++
		if v4 {
			t.Error("IPv4 already provided")
		}
		return "2606:4700:4700::1111"
	}
	p.report(sample)
	p.schedule(t.Context(), features, now, &wg, lookup)
	wg.Wait()
	v := p.report(sample)
	if calls != 1 || v == nil || v.Grant != "46/one" || v.IPv6 == "" || v.IPv4 != "" {
		t.Fatal(calls, v)
	}
	p.schedule(t.Context(), features, now.Add(time.Minute), &wg, lookup)
	wg.Wait()
	if calls != 1 || p.report(sample) != nil {
		t.Fatal("repeated query")
	}
	p.schedule(t.Context(), features, now.Add(2*time.Minute), &wg, func(ctx context.Context, _ bool) string { <-ctx.Done(); return "" })
	p.update(t.Context(), nil, now.Add(2*time.Minute), &wg)
	wg.Wait()
	if p.report(sample) != nil || p.grant != "" {
		t.Fatal("revoked result retained")
	}
}
