package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestDiscovery(t *testing.T) {
	s, _ := fixture(t)
	guest := testConsole(t, s)
	guest.call(t, "POST /discovery", `{"count":1}`, 401)
	admin := guest.login(t)
	admin.call(t, "POST /discovery", `{"count":101}`, 422)
	b, _ := admin.call(t, "POST /discovery", `{"count":1}`, 200)
	var info struct{ Token string }
	if json.Unmarshal(b, &info) != nil || info.Token == "" {
		t.Fatal("missing join key")
	}
	mk := func(id string) spec.Enrollment {
		csr, _, err := identity.CSR(id, "")
		if err != nil {
			t.Fatal(err)
		}
		return spec.Enrollment{ID: id, Name: "New", Address: "10.2.0.3", CSR: csr, Token: info.Token}
	}
	if _, err := s.enroll(mk("ix")); err == nil {
		t.Fatal("overwrote catalog node")
	}
	invalid := mk("bad")
	invalid.Address = "bad host:80"
	if _, err := s.enroll(invalid); err == nil {
		t.Fatal("invalid node added")
	}
	req := mk("node-1")
	cert, err := s.enroll(req)
	if err != nil || cert == "" {
		t.Fatal(err)
	}
	if again, err := s.enroll(req); err != nil || cert != again {
		t.Fatal("lost reply not recoverable", err)
	}
	if _, err := s.enroll(mk("node-1")); err == nil {
		t.Fatal("key changed on retry")
	}
	if _, err := s.enroll(mk("node-2")); err == nil {
		t.Fatal("over capacity")
	}
	st, err := s.state("", true)
	if err != nil || st.Revision != 2 || len(st.Nodes) != 3 || len(st.Plan.Listeners) != 0 {
		t.Fatal(err, st.Revision)
	}
	b, _ = admin.call(t, "GET /discovery", "", 200)
	if strings.Contains(string(b), info.Token) || strings.Contains(string(b), "digest") {
		t.Fatal("secret exposed")
	}
	b, _ = admin.call(t, "POST /discovery", `{"count":2}`, 200)
	if err := json.Unmarshal(b, &info); err != nil {
		t.Fatal(err)
	}
	admin.call(t, "POST /discovery", `{"count":0}`, 200)
	if _, err := s.enroll(mk("node-3")); err == nil {
		t.Fatal("revoked key still usable")
	}
}

func TestNodeCapabilitiesAndLegacyRestart(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "a")
	caps := []string{"native", "gost-relay", "limits-v1", "transport-v1", "exit-policy-v1", "wireguard-v1", "fastopen", "realm", "gost", "nginx", "socat", "nftables", "nft-meter-v1", "iptables", "ipt-meter-v1", "wireguard-mesh-v1", "fxp-v1", "fxp-v2udp", "fxp-v3", "targets-v1", "dispatch-v1", "gost-chain-v1", "maint-v1", "updates-v1", spec.PluginFeature, spec.PluginBBRWrite, spec.RestartFeature}
	check := func(want bool) {
		t.Helper()
		before := spec.Plan{Listeners: []spec.Listener{{ID: "a01", NodeID: "a", Driver: "native"}}}
		after := spec.Plan{Listeners: []spec.Listener{{ID: "a01", NodeID: "a", Driver: "native", RestartToken: "restart-A"}}}
		if err := s.db.Update(func(tx *sql.Tx) error {
			for _, pair := range [][2]spec.Plan{{before, after}, {after, before}} {
				ids, err := required(tx, pair[0], pair[1])
				if want && (err != nil || len(ids) != 1) || !want && (err == nil || !strings.Contains(err.Error(), "重启")) {
					return errors.New("restart capability check incorrect")
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	check(false)
	r := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: caps}}
	if _, err := s.exchange(peer, r); err != nil {
		t.Fatal(err)
	}
	check(true)
	st, err := s.state("", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range st.Nodes {
		for _, v := range n.Drivers {
			if v == spec.PluginBBRWrite || v == spec.PluginFeature {
				t.Fatal("disclosed administrative capability")
			}
		}
	}
	for i := len(r.Status.Drivers); i < spec.MaxNodeCapabilities; i++ {
		r.Status.Drivers = append(r.Status.Drivers, fmt.Sprintf("optional-%d", i))
	}
	wide, e := s.exchange(peer, r)
	if e != nil || !slices.Contains(wide.Features, spec.ExtendedCapabilities) {
		t.Fatal("full capability exchange", e)
	}
	r.Status.Drivers = make([]string, spec.MaxNodeCapabilities+1)
	if _, err := s.exchange(peer, r); err == nil {
		t.Fatal("unbounded capabilities")
	}
}

func TestDeploymentDeadline(t *testing.T) {
	for _, step := range []string{"preflight", "late-ack", "background"} {
		t.Run(step, func(t *testing.T) {
			s, c := fixture(t)
			peer := join(t, s, "a")
			c.Templates = []spec.Template{{ID: "direct", Paths: []spec.Path{{Entry: "a"}}, Driver: "native", Protocol: "tcp", Allow: []string{"192.0.2.1"}}}
			c.Services = []spec.Service{{ID: "service", TemplateID: "direct", Port: 23142, Target: "target.test:443"}}
			j := submit(t, s, c, 1)
			if j.Status != "pending" {
				t.Fatal(j)
			}
			r := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"native"}}}
			if step == "late-ack" {
				sent, err := s.exchange(peer, r)
				if err != nil || sent.Target == nil {
					t.Fatal(err)
				}
				r.Applied, r.Operation = sent.Target.Generation, sent.Target.Operation
			}
			if err := s.db.Update(func(tx *sql.Tx) error {
				d, e := active(tx)
				if e != nil {
					return e
				}
				d.Deadline = time.Now().UTC().Add(-time.Minute)
				return persist.Save(tx, "deployment", d)
			}); err != nil {
				t.Fatal(err)
			}
			if step == "background" {
				if err := s.commerceReconcile(); err != nil {
					t.Fatal(err)
				}
				d, e := active(s.db)
				if e != nil || d.Job.Status != "rolling_back" {
					t.Fatal(e, d.Job)
				}
			}
			undo, err := s.exchange(peer, r)
			if err != nil || undo.Target == nil || len(undo.Target.Listeners) != 0 || undo.Target.Generation <= 2*j.Revision {
				t.Fatal(err, "missing compensation")
			}
			r.Applied, r.Operation = undo.Target.Generation, undo.Target.Operation
			if _, err = s.exchange(peer, r); err != nil {
				t.Fatal(err)
			}
			st, err := s.state("", true)
			if err != nil || st.Revision != 1 || st.Jobs[0].Status != "failed" || st.Jobs[0].Error != deadlineReason {
				t.Fatal(err, st.Jobs)
			}
		})
	}
}
