package control

import (
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestFXPV3BothPeersRequired(t *testing.T) {
	s, c := fixture(t)
	c.Templates = []spec.Template{{ID: "t", Driver: "fxp-v3", Protocol: "tcp", Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}, Allow: []string{"192.0.2.0/24"}}}
	c.Services = []spec.Service{{ID: "one", Name: "service", Target: "upstream.test:443", Port: 19951, TemplateID: "t"}}
	peers := map[string]*x509.Certificate{"a": join(t, s, "a"), "ix": join(t, s, "ix")}
	report := func(id, feature string) {
		t.Helper()
		drivers := []string{"fxp-v3"}
		if feature != "" {
			drivers = append(drivers, feature)
		}
		if _, err := s.exchange(peers[id], spec.Report{Status: spec.NodeStatus{ID: id, Drivers: drivers}}); err != nil {
			t.Fatal(err)
		}
	}
	preview := func() spec.Preview {
		t.Helper()
		p, err := s.preview("admin", 1, c, nil)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	require := func(before, after spec.Plan, reject string, nodes ...string) {
		t.Helper()
		err := s.db.Update(func(tx *sql.Tx) error {
			ids, err := required(tx, before, after)
			if reject != "" {
				if err == nil || !strings.Contains(err.Error(), reject) {
					t.Fatalf("expected rejection containing %q, got %v", reject, err)
				}
			} else if err != nil || !slices.Equal(ids, nodes) {
				t.Fatalf("unexpected deployment %v %v", ids, err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	report("a", "")
	report("ix", "")
	legacy := preview()
	require(spec.Plan{}, legacy.Plan, "", "ix", "a")
	secrets := map[string]bool{}
	for _, tc := range []struct{ mode, feature, other string }{
		{"http", spec.FXPV3HTTPFeature, spec.FXPV3WSFeature},
		{"ws", spec.FXPV3WSFeature, spec.FXPV3HTTPFeature},
	} {
		c.Templates[0].FXPV3Transport = tc.mode
		p := preview()
		report("a", tc.feature)
		report("ix", tc.other)
		if _, err := s.apply("admin", p.ID); err == nil || !strings.Contains(err.Error(), "ix 缺少 "+tc.feature) {
			t.Fatal("accepted exit without capability", err)
		}
		report("ix", tc.feature)
		report("a", "")
		if _, err := s.apply("admin", p.ID); err == nil || !strings.Contains(err.Error(), "a 缺少 "+tc.feature) {
			t.Fatal("accepted entry without capability", err)
		}
		report("a", tc.feature)
		require(spec.Plan{}, p.Plan, "", "ix", "a")
		var key string
		for _, id := range p.Plan.Order {
			a := spec.Assignment{Listeners: listeners(p.Plan, id)}
			if err := s.db.Update(func(tx *sql.Tx) error { return hydrate(tx, &a) }); err != nil {
				t.Fatal(err)
			}
			link := a.Listeners[0].FXP
			if link.V3Transport != tc.mode || len(link.Key) != 64 || key != "" && key != link.Key {
				t.Fatal("invalid per-peer credentials")
			}
			key = link.Key
		}
		b, err := json.Marshal(p)
		if err != nil || strings.Contains(string(b), key) || secrets[key] {
			t.Fatal("key leaked or reused across transports")
		}
		secrets[key] = true
		// Different entry port, same source grant, same fixed target and mode.
		second := c.Services[0]
		second.ID, second.Port = "two", 19952
		c.Services = append(c.Services, second)
		shared := preview()
		c.Services = c.Services[:1]
		report("ix", "")
		require(p.Plan, shared.Plan, "ix 缺少 "+tc.feature)
		require(p.Plan, p.Plan, "")
		require(shared.Plan, p.Plan, "", "a")
		report("ix", tc.feature)
		require(p.Plan, shared.Plan, "", "a")
	}
}
