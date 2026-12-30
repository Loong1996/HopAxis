package control

import (
	"crypto/x509"
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A device reports its in-memory assignment, but the database contains
// only an immutable Stream reference. Exercise both roles and ensure a
// different secret is still detected before acknowledging any usage.
func TestStreamFullReconciliation(t *testing.T) {
	s, c := fixture(t)
	peers := map[string]*x509.Certificate{}
	pulses := map[string]spec.Pulse{}
	for _, id := range []string{"a", "ix"} {
		peer, p := trafficPeer(t, s, id)
		p.Base.Status.Drivers = append(p.Base.Status.Drivers, "nginx", spec.StreamFeature)
		if _, err := s.processPulse(peer, p); err != nil {
			t.Fatal(err)
		}
		peers[id], pulses[id] = peer, p
	}
	ca, err := identity.Authority("isolated stream")
	if err != nil {
		t.Fatal(err)
	}
	pair, err := ca.Server("stream.test", "stream.test")
	if err != nil {
		t.Fatal(err)
	}
	var profile streamInfo
	if err = s.db.Update(func(tx *sql.Tx) error {
		var err error
		profile, err = s.streamChange(tx, streamWrite{Action: "save", Name: "tls", Entries: []string{"a"}, Exits: []string{"ix"},
			Version: 0, Protocol: "both", Confirm: true, Certificate: pair.Cert + ca.Cert, Key: pair.Key, SNI: "stream.test"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	c.Templates = []spec.Template{{ID: "server", Driver: "nginx", Protocol: "both", StreamProfile: profile.ID,
		Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}, Meter: true}}
	c.Services = []spec.Service{{ID: "srv", TemplateID: "server", Port: 20361, Target: "127.0.0.1:21000"}}
	job := submit(t, s, c, 1)
	if !slices.Equal(job.Nodes, []string{"ix", "a"}) {
		t.Fatal("unexpected deployment order", job.Nodes)
	}
	var exit spec.Assignment
	for _, id := range job.Nodes {
		p := pulses[id]
		reply, err := s.processPulse(peers[id], p)
		if err != nil || reply.Delta == nil || reply.Delta.Target == nil {
			t.Fatal("missing assignment", id, err)
		}
		a := *reply.Delta.Target
		if len(a.Listeners) != 1 || a.Listeners[0].Stream == nil || a.Listeners[0].Stream.Material == nil {
			t.Fatal("missing stream material", id)
		}
		key := a.Listeners[0].Stream.Material.PrivateKey
		if id == "ix" {
			if key != pair.Key {
				t.Fatal("missing identity at exit")
			}
			exit = a
		} else if key != "" {
			t.Fatal("private identity leaked to entry")
		}
		p.Applied = a.Generation
		p.Base.Operation = a.Operation
		p.Base.Status.Revision = a.Revision
		p.Reconcile = true
		p.Configuration = spec.ConfigurationDigest(a)
		pulses[id] = p
		for range 2 {
			ack, err := s.processPulse(peers[id], p)
			if err != nil || ack.Delta != nil && ack.Delta.Diverged {
				t.Fatalf("false configuration divergence after %s restart: %v", id, err)
			}
		}
		disk, err := read[spec.Assignment](s.db, "SELECT body FROM assignments WHERE id=?", id)
		if err != nil || disk.Listeners[0].Stream.Material != nil {
			t.Fatal("persisted sensitive Stream material", err)
		}
	}
	for _, protocol := range []string{"tcp", "udp", "invalid"} {
		restricted := spec.Assignment{Listeners: slices.Clone(exit.Listeners)}
		restricted.Listeners[0].Protocol = protocol
		plan := spec.Plan{Listeners: restricted.Listeners}
		err := verifyStreamPlan(s.db, plan)
		materialErr := s.issueStreamMaterial(s.db, &restricted, identity.Fingerprint(peers["ix"]))
		if protocol == "invalid" {
			if err == nil || materialErr == nil {
				t.Fatal("unknown protocol received an endpoint")
			}
			continue
		}
		if err != nil || materialErr != nil {
			t.Fatal("cannot select a single protocol from both", err, materialErr)
		}
		m := restricted.Listeners[0].Stream.Material
		if m == nil || len(m.Checks) != 1 {
			t.Fatal("missing stream checks")
		}
		if protocol == "udp" && (m.Certificate != "" || m.ServerName != "" || m.PrivateKey != "") {
			t.Fatal("UDP-only assignment included TCP identity")
		}
		if protocol == "tcp" && (m.Certificate == "" || m.ServerName == "" || m.PrivateKey != pair.Key) {
			t.Fatal("lost TLS protection on TCP-only assignment")
		}
	}
	p := pulses["ix"]
	exit.Listeners[0].Stream.Material.PrivateKey = "different"
	p.Configuration = spec.ConfigurationDigest(exit)
	p.Usage = spec.CompactUsage(&spec.Batch{ID: "stream-mismatch", Usage: []spec.Usage{{NodeID: "ix", Role: "host", Day: time.Now().UTC().Format(time.DateOnly), RX: 128}}})
	ack, err := s.processPulse(peers["ix"], p)
	if err != nil || ack.Delta == nil || !ack.Delta.Diverged || ack.Delta.Ack != "" || ack.Delta.Target != nil {
		t.Fatal("accepted altered material or acknowledged usage before reconciliation", err)
	}
}

func TestStreamProtocolSubset(t *testing.T) {
	for _, grant := range []string{"both", "tcp", "udp", ""} {
		for _, selected := range []string{"both", "tcp", "udp", "", "*"} {
			want := grant != "" && selected != "" && selected != "*" && (grant == selected || grant == "both")
			if (streamInfo{Protocol: grant}).allowsProtocol(selected) != want {
				t.Errorf("grant=%q selected=%q want=%v", grant, selected, want)
			}
		}
	}
}
