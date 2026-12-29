package identity

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func panelTLS(t *testing.T, p Pair) tls.Certificate {
	t.Helper()
	c, err := p.TLS()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPanelCertificateMigration(t *testing.T) {
	t.Setenv("GODEBUG", "x509keypairleaf=0")
	ca, err := Authority("management")
	if err != nil {
		t.Fatal(err)
	}
	root := panelTLS(t, ca).Leaf
	hosts := []string{"localhost", "panel.example.org", "127.0.0.1", "::1"}
	legacy, err := ca.Server("HopAxis", hosts...)
	if err != nil {
		t.Fatal(err)
	}
	before := panelTLS(t, legacy).Leaf
	if before.NotAfter.Sub(before.NotBefore) < 5*365*24*time.Hour {
		t.Fatal("unexpected change to transit lifetime")
	}

	now := time.Now().UTC()
	current, err := ca.RenewPanel(legacy, now)
	if err != nil {
		t.Fatal(err)
	}
	after := panelTLS(t, current).Leaf
	if after.NotAfter.Sub(after.NotBefore) != panelLifetime || after.CheckSignatureFrom(root) != nil ||
		legacy.Key != current.Key || before.Subject.CommonName != after.Subject.CommonName ||
		Fingerprint(before) != Fingerprint(after) || legacy.Cert == current.Cert ||
		!slices.Equal(after.ExtKeyUsage, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}) {
		t.Fatal("migration changed identity or usage or retained a legacy validity period")
	}
	for _, name := range hosts {
		if err := after.VerifyHostname(name); err != nil {
			t.Fatal(err)
		}
	}
	threshold := after.NotAfter.Add(-panelRenewBefore)
	if same, err := ca.RenewPanel(current, threshold.Add(-time.Second)); err != nil || same != current {
		t.Fatal("early renewal", err)
	}
	for _, at := range []time.Time{threshold, after.NotAfter.Add(48 * time.Hour)} {
		renewed, err := ca.RenewPanel(current, at)
		if err != nil {
			t.Fatal(err)
		}
		next := panelTLS(t, renewed).Leaf
		if current.Key != renewed.Key || current.Cert == renewed.Cert || next.NotAfter.Sub(next.NotBefore) != panelLifetime ||
			next.NotBefore.After(at) || !next.NotAfter.After(at) || next.CheckSignatureFrom(root) != nil {
			t.Fatal("renewal or offline recovery failed")
		}
	}
	limited, err := ca.RenewPanel(current, root.NotAfter.Add(-24*time.Hour))
	if err != nil || !panelTLS(t, limited).Leaf.NotAfter.Equal(root.NotAfter) {
		t.Fatal("renewal did not honor CA deadline", err)
	}
	if last, err := ca.RenewPanel(limited, root.NotAfter.Add(-time.Hour)); err != nil || last != limited {
		t.Fatal("unnecessary reissue close to CA expiry", err)
	}
	for _, instant := range []time.Time{root.NotBefore.Add(-time.Second), root.NotAfter} {
		if _, err := ca.RenewPanel(limited, instant); err == nil {
			t.Fatal("used an invalid issuer")
		}
	}

	other, err := Authority("management")
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := other.PanelServer("HopAxis", hosts...)
	if err != nil {
		t.Fatal(err)
	}
	csr, key, err := CSR("n", "")
	if err != nil {
		t.Fatal(err)
	}
	cert, err := ca.Client("n", csr)
	if err != nil {
		t.Fatal(err)
	}
	client := Pair{Cert: cert, Key: key}
	leaf := panelTLS(t, client).Leaf
	if leaf.NotAfter.Sub(leaf.NotBefore) < 2*365*24*time.Hour {
		t.Fatal("unexpected change to Node certificate lifetime")
	}
	for _, invalid := range []Pair{ca, stranger, client, {}, {Cert: legacy.Cert, Key: client.Key}} {
		if _, err := ca.RenewPanel(invalid, now); err == nil {
			t.Fatal("accepted invalid certificate")
		}
	}
}

func TestPanelTLSConcurrentRenewal(t *testing.T) {
	ca, err := Authority("management")
	if err != nil {
		t.Fatal(err)
	}
	panel, err := ca.PanelServer("HopAxis", "panel.example.org", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	first := panelTLS(t, panel)
	if first.Leaf.NotAfter.Sub(first.Leaf.NotBefore) != panelLifetime {
		t.Fatal("new installation has the wrong lifetime")
	}
	roots, err := ca.Root()
	if err != nil {
		t.Fatal(err)
	}
	csr, key, err := CSR("node", "")
	if err != nil {
		t.Fatal(err)
	}
	issued, err := ca.Client("node", csr)
	if err != nil {
		t.Fatal(err)
	}
	client := panelTLS(t, Pair{Cert: issued, Key: key})

	var clock atomic.Int64
	clock.Store(time.Now().Unix())
	now := func() time.Time { return time.Unix(clock.Load(), 0) }
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{first}, Time: now,
		ClientAuth: tls.VerifyClientCertIfGiven, ClientCAs: roots}
	RefreshPanelTLS(cfg, ca, now)
	// Mirrors the config clone and ALPN changes in net/http.ServeTLS.
	server := cfg.Clone()
	server.NextProtos = []string{"h2", "http/1.1"}
	listener, err := tls.Listen("tcp4", "127.0.0.1:0", server)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var handshakes sync.WaitGroup
	accepted := make(chan struct{})
	var nodes atomic.Int32
	go func() {
		defer close(accepted)
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			handshakes.Go(func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(10 * time.Second))
				conn := c.(*tls.Conn)
				if err := conn.Handshake(); err != nil {
					t.Error(err)
					return
				}
				if peer := conn.ConnectionState().PeerCertificates; len(peer) == 1 && peer[0].Subject.CommonName == "node" {
					nodes.Add(1)
				}
			})
		}
	}()
	dial := func(withNode bool) string {
		clientCfg := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, Time: now, NextProtos: []string{"h2"}}
		if withNode {
			clientCfg.ServerName = "panel.example.org"
			clientCfg.Certificates = []tls.Certificate{client}
		}
		c, err := tls.DialWithDialer(&net.Dialer{Timeout: 10 * time.Second}, "tcp", listener.Addr().String(), clientCfg)
		if err != nil {
			t.Error(err)
			return ""
		}
		defer c.Close()
		state := c.ConnectionState()
		leaf := state.PeerCertificates[0]
		if state.NegotiatedProtocol != "h2" || Fingerprint(leaf) != Fingerprint(first.Leaf) {
			t.Error("renewal changed ALPN or controller key")
		}
		return leaf.SerialNumber.String()
	}
	if dial(false) != first.Leaf.SerialNumber.String() {
		t.Fatal("unexpected early renewal")
	}
	clock.Store(first.Leaf.NotAfter.Add(time.Hour).Unix())
	serials := make([]string, 20)
	var wg sync.WaitGroup
	for i := range serials {
		wg.Go(func() { serials[i] = dial(i%2 == 0) })
	}
	wg.Wait()
	listener.Close()
	<-accepted
	handshakes.Wait()
	if nodes.Load() != 10 {
		t.Fatalf("received %d of 10 client identities", nodes.Load())
	}
	for _, serial := range serials {
		if serial == "" || serial == first.Leaf.SerialNumber.String() || serial != serials[0] {
			t.Fatal("renewal did not publish exactly one new certificate")
		}
	}
	if _, err := cfg.GetCertificate(nil); err != nil {
		t.Fatal(err)
	}
	clock.Store(panelTLS(t, ca).Leaf.NotAfter.Unix())
	if _, err := cfg.GetCertificate(nil); err == nil {
		t.Fatal("served beyond CA deadline")
	}
}
