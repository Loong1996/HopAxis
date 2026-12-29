package driver

import (
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/go-gost/relay"
)

func tunnelPair(t *testing.T, proto string) (spec.Listener, spec.Listener) {
	t.Helper()
	ca, err := identity.Authority("Test Relay CA")
	if err != nil {
		t.Fatal(err)
	}
	cert, err := ca.Server("test exit", "exit.test")
	if err != nil {
		t.Fatal(err)
	}
	first := rule(t, "front", echo(t))
	first.Protocol = proto
	first.Driver = "gost"
	exit := rule(t, "exit", "")
	exit.Role = "transit"
	exit.Driver = "gost"
	exit.Protocol = "tcp"
	secret := rand.Text()
	first.Tunnel = &spec.Tunnel{Protocol: proto, Endpoint: endpoint(exit), ServerName: "exit.test", Username: "unit", Password: secret, CA: ca.Cert}
	exit.Tunnel = &spec.Tunnel{Protocol: proto, ServerName: "exit.test", Cert: cert.Cert, Key: cert.Key, Username: "unit", Password: secret, Targets: []string{first.Target}}
	return first, exit
}

func TestGOSTSharedTCPAndUDP(t *testing.T) {
	first, exit := tunnelPair(t, "both")
	second := rule(t, "front2", echo(t))
	second.Driver = "gost"
	second.Tunnel = first.Tunnel
	exit.Tunnel.Targets = append(exit.Tunnel.Targets, second.Target)
	e := manager(t, Options{})
	f := manager(t, Options{})
	apply(t, e, exit)
	apply(t, f, first, second)
	ping(t, endpoint(first), 1200)
	ping(t, endpoint(second), 2100)
	waitFor(t, func() bool {
		s := e.Stats()
		return len(s) == 1 && s[0].RX > 6600 && s[0].TX > 6600
	}, time.Second)
	waitFor(t, func() bool {
		s := f.Stats()
		return len(s) == 2 && s[0].RX == 2400 && s[1].RX == 4200 && s[0].TX == 2400 && s[1].TX == 4200
	}, time.Second)
	if len(e.running) != 1 {
		t.Fatal("extra exit")
	}
	apply(t, f, first)
	exit.Tunnel.Targets = exit.Tunnel.Targets[:1]
	apply(t, e, exit)
	ping(t, endpoint(first), 650)
}

func TestRelayRestrictions(t *testing.T) {
	first, exit := tunnelPair(t, "tcp")
	m := manager(t, Options{})
	apply(t, m, exit)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(first.Tunnel.CA))
	conf := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, ServerName: "exit.test"}
	auth := &relay.UserAuthFeature{Username: first.Tunnel.Username, Password: first.Tunnel.Password}
	addr := new(relay.AddrFeature)
	if err := addr.ParseFrom(first.Target); err != nil {
		t.Fatal(err)
	}
	badAddr := new(relay.AddrFeature)
	if err := badAddr.ParseFrom("127.0.0.1:3129"); err != nil {
		t.Fatal(err)
	}
	if badAddr.Port == addr.Port {
		badAddr.Port++
	}
	withNetwork := func(id relay.NetworkID) []relay.Feature {
		return []relay.Feature{auth, addr, &relay.NetworkFeature{Network: id}}
	}
	cases := []struct {
		name     string
		cmd      relay.CmdType
		features []relay.Feature
		code     byte
	}{
		{"allowed", relay.CmdConnect, []relay.Feature{auth, addr}, relay.StatusOK},
		{"unauthorized", relay.CmdConnect, []relay.Feature{&relay.UserAuthFeature{Username: auth.Username, Password: rand.Text()}, addr}, relay.StatusUnauthorized},
		{"forbidden destination", relay.CmdConnect, []relay.Feature{auth, badAddr}, relay.StatusForbidden},
		{"forbidden protocol", relay.CmdConnect | relay.FUDP, withNetwork(relay.NetworkUDP), relay.StatusForbidden},
		{"bind", relay.CmdBind, []relay.Feature{auth, addr}, relay.StatusForbidden},
		{"unix", relay.CmdConnect, withNetwork(relay.NetworkUnix), relay.StatusForbidden},
		{"duplicate address", relay.CmdConnect, []relay.Feature{auth, addr, badAddr}, relay.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := tls.Client(dial(t, "tcp", endpoint(exit)), conf)
			defer conn.Close()
			req := relay.Request{Version: relay.Version1, Cmd: tc.cmd, Features: tc.features}
			if _, err := req.WriteTo(conn); err != nil {
				t.Fatal(err)
			}
			var resp relay.Response
			if _, err := resp.ReadFrom(conn); err != nil {
				t.Fatal(err)
			}
			if resp.Status != tc.code {
				t.Fatalf("status %d want %d", resp.Status, tc.code)
			}
			if resp.Status == relay.StatusOK {
				if err := roundtrip(conn, []byte("allowed")); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
	first.Tunnel.ServerName = "other.test"
	apply(t, m, first, exit)
	c := dial(t, "tcp", endpoint(first))
	defer c.Close()
	if err := roundtrip(c, []byte("not forwarded")); err == nil {
		t.Fatal("accepted mismatched TLS name")
	}
	exit.Tunnel.Targets = nil
	if err := m.Apply(t.Context(), []spec.Listener{exit}); err == nil {
		t.Fatal("allowed empty destinations")
	}
	first.Tunnel.CA = "invalid"
	if err := m.Apply(t.Context(), []spec.Listener{first}); err == nil {
		t.Fatal("accepted broken PEM")
	}
}
