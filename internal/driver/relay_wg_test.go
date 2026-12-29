package driver

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/go-gost/relay"
)

func wgRelaySites(t *testing.T, mode, protocol string) (*wgTestSite, *wgTestSite) {
	t.Helper()
	entry, exit := tunnelPair(t, protocol)
	front, back := wgSiteFor(t, 1, entry), wgSiteFor(t, 2, exit)
	front.link(back)
	port := uint16(back.listener.Port)
	front.profile.Peers[0].GOSTTCP = []uint16{port}
	back.profile.Peers[0].GOSTTCP = []uint16{port}
	front.listener.Tunnel = &spec.Tunnel{RelayID: exit.ID, Carrier: mode, Protocol: protocol, Endpoint: endpoint(back.listener)}
	back.listener.Tunnel = &spec.Tunnel{RelayID: exit.ID, Carrier: mode, Protocol: protocol, Targets: []string{entry.Target}}
	return front, back
}

func TestGOSTWGCarriers(t *testing.T) {
	for _, mode := range []string{"tcp", "mux-tcp"} {
		t.Run(mode, func(t *testing.T) {
			front, back := wgRelaySites(t, mode, "both")
			back.run(t)
			front.run(t)
			for _, site := range []*wgTestSite{front, back} {
				if !slices.Contains(site.manager.Capabilities(), spec.GOSTWireGuardFeature) || len(site.manager.GOSTWGGrants()) != 1 {
					t.Fatal("missing WireGuard grant")
				}
				if site.manager.running[site.listener.ID].cfg.tls != nil {
					t.Fatal("unexpected TLS state on WireGuard-only relay")
				}
			}
			ep := netip.MustParseAddrPort(front.listener.Tunnel.Endpoint)
			key := func(in bool) string { return spec.GOSTWGGrant(front.profile.Name, front.profile.Local, ep, in) }
			if pair := front.manager.GOSTWGGrants()[key(false)]; pair == "" || pair != back.manager.GOSTWGGrants()[key(true)] {
				t.Fatal("local WireGuard peers disagree")
			}
			// Eight streams, including UDP, occupy just one physical connection
			// in mux mode. Close one and check siblings remain usable.
			const count = 8
			peers := make([]net.Conn, count)
			var group sync.WaitGroup
			var payload uint64
			for i := range peers {
				conn := dial(t, []string{"tcp", "udp"}[i%2], endpoint(front.listener))
				peers[i] = conn
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(18 * time.Second))
				data := bytes.Repeat([]byte{byte(i + 1)}, 2711+i)
				payload += uint64(len(data))
				group.Go(func() {
					if err := roundtrip(conn, data); err != nil {
						t.Errorf("stream %d: %v", i, err)
					}
				})
			}
			group.Wait()
			want := count
			if mode == "mux-tcp" {
				want++
			}
			if len(back.manager.slots.tcp) != want || len(back.manager.slots.udp) != count/2 {
				t.Fatal("unexpected WireGuard carrier/stream accounting", len(back.manager.slots.tcp), len(back.manager.slots.udp))
			}
			waitFor(t, func() bool {
				x, y := front.manager.Stats()[0], back.manager.Stats()[0]
				return x.RX == payload && x.TX == payload && y.RX > payload && y.TX > payload
			}, time.Second)
			if err := peers[0].(*net.TCPConn).CloseWrite(); err != nil {
				t.Fatal(err)
			}
			if n, err := peers[0].Read(make([]byte, 1)); n != 0 || err != io.EOF {
				t.Fatal("TCP FIN was lost", n, err)
			}
			if err := roundtrip(peers[1], []byte("sibling")); err != nil {
				t.Fatal(err)
			}
			apply(t, front.manager)
			waitFor(t, func() bool { return len(back.manager.slots.tcp) == 0 && len(back.manager.slots.udp) == 0 }, 4*time.Second)
		})
	}
}

func TestGOSTWGPeerAndStreamRestrictions(t *testing.T) {
	for _, mode := range []string{"tcp", "mux-tcp"} {
		t.Run(mode, func(t *testing.T) {
			front, back := wgRelaySites(t, mode, "tcp")
			back.run(t)
			front.run(t)
			client := front.manager.running[front.listener.ID].cfg
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			for _, tc := range []struct {
				id, proto, target string
				want              byte
			}{
				{"different-listener", "tcp", client.Target, relay.StatusUnauthorized},
				{client.Tunnel.RelayID, "udp", client.Target, relay.StatusForbidden},
				{client.Tunnel.RelayID, "tcp", echo(t), relay.StatusForbidden},
				{client.Tunnel.RelayID, "tcp", client.Target, relay.StatusOK},
			} {
				stream, err := client.relayStream(ctx, &net.Dialer{}, 0)
				if err != nil {
					t.Fatal(err)
				}
				cfg, link := *client, *client.Tunnel
				link.RelayID = tc.id
				cfg.Tunnel = &link
				conn, err := cfg.openRelay(ctx, stream, tc.proto, tc.target)
				if tc.want != relay.StatusOK {
					var rejection *relayRejection
					if !errors.As(err, &rejection) || rejection.status != tc.want {
						t.Fatalf("want %d, got %v", tc.want, err)
					}
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(3 * time.Second))
				if err := roundtrip(conn, []byte("authorized")); err != nil {
					t.Fatal(err)
				}
			}
			for _, feat := range []relay.Feature{
				&relay.UserAuthFeature{Username: "forbidden", Password: "no-auth"},
				&relay.MetadataFeature{KVs: map[string]string{"a": "b"}},
				&relay.TunnelFeature{ID: client.privateRelayID()},
			} {
				stream, err := client.relayStream(ctx, &net.Dialer{}, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer stream.Close()
				stream.SetDeadline(time.Now().Add(3 * time.Second))
				addr := new(relay.AddrFeature)
				if err := addr.ParseFrom(client.Target); err != nil {
					t.Fatal(err)
				}
				req := relay.Request{Version: relay.Version1, Cmd: relay.CmdConnect, Features: []relay.Feature{&relay.TunnelFeature{ID: client.privateRelayID()}, addr, feat}}
				var resp relay.Response
				if _, err = req.WriteTo(stream); err != nil {
					t.Fatal(err)
				}
				if _, err = resp.ReadFrom(stream); err != nil || resp.Status != relay.StatusBadRequest {
					t.Fatal("malformed CONNECT accepted", err, resp.Status)
				}
			}
			reject := func(site *wgTestSite, change func(*spec.Listener)) {
				t.Helper()
				c, link := site.listener, *site.listener.Tunnel
				c.Tunnel = &link
				change(&c)
				if err := site.manager.Apply(t.Context(), []spec.Listener{c}); err == nil {
					t.Fatal("accepted invalid assignment")
				}
			}
			for _, site := range []*wgTestSite{front, back} {
				reject(site, func(l *spec.Listener) { l.WireGuard = "" })
				reject(site, func(l *spec.Listener) { l.WireGuard = "other" })
				reject(site, func(l *spec.Listener) { l.Tunnel.Password = "never-forward-this" })
				reject(site, func(l *spec.Listener) { l.Tunnel.CA = "unexpected" })
				reject(site, func(l *spec.Listener) { l.Tunnel.RelayID = "" })
			}
			reject(front, func(l *spec.Listener) { l.Tunnel.Endpoint = "127.0.0.1:8080" })
			reject(front, func(l *spec.Listener) { l.Target, l.Driver, l.Tunnel = l.Tunnel.Endpoint, "native", nil })
			reject(back, func(l *spec.Listener) { l.Allow = []string{"10.233.254.0/24"} })
			reject(back, func(l *spec.Listener) { l.RelayHop = true })
			apply(t, back.manager)
			conn := dial(t, "tcp", endpoint(front.listener))
			defer conn.Close()
			if err := roundtrip(conn, []byte("no fallback")); err == nil {
				t.Fatal("bypassed revoked exit")
			}
		})
	}
}

func TestGOSTWGNeedsExplicitLocalGrant(t *testing.T) {
	for _, side := range []string{"dial", "accept"} {
		t.Run(side, func(t *testing.T) {
			a, b := wgRelaySites(t, "tcp", "both")
			site := a
			if side == "accept" {
				site = b
				site.outer.Close()
			}
			site.profile.Peers[0].GOSTTCP = nil
			m := wgManager(t, site.profile)
			if slices.Contains(m.Capabilities(), spec.GOSTWireGuardFeature) || len(m.GOSTWGGrants()) != 0 {
				t.Fatal("ordinary WG grant advertised TCP carrier")
			}
			if _, err := m.prepare(site.listener); err == nil {
				t.Fatal("ordinary WG grant enabled TCP carrier")
			}
		})
	}
}

func TestGOSTWGDirectAlternatives(t *testing.T) {
	for _, mode := range []string{"tcp", "mux-tcp"} {
		t.Run(mode, func(t *testing.T) {
			entry, _, exits := multihopPair(t, 0)
			entry.Strategy = "round_robin"
			entry.Target = taggedTarget(t, 'a')
			entry.Targets = &spec.TargetPool{Strategy: "round_robin", Addresses: []string{entry.Target, taggedTarget(t, 'b')}}
			a := wgSiteFor(t, 1, entry)
			x, y := wgSiteFor(t, 2, exits[0]), wgSiteFor(t, 3, exits[1])
			for i, site := range []*wgTestSite{x, y} {
				a.link(site)
				port := uint16(site.listener.Port)
				a.profile.Peers[i].GOSTTCP = []uint16{port}
				site.profile.Peers[0].GOSTTCP = []uint16{port}
				site.listener.Tunnel = &spec.Tunnel{RelayID: site.listener.ID, Protocol: "both", Carrier: mode, Targets: slices.Clone(entry.Targets.Addresses)}
				link := spec.Tunnel{RelayID: site.listener.ID, Protocol: "both", Carrier: mode, Endpoint: endpoint(site.listener)}
				if i == 0 {
					a.listener.Tunnel = &link
				} else {
					a.listener.Alternatives = []spec.Tunnel{link}
				}
				site.run(t)
			}
			a.run(t)
			probe := func(branch int, tag byte) {
				t.Helper()
				for _, proto := range []string{"tcp", "udp"} {
					conn := dial(t, proto, endpoint(a.listener))
					defer conn.Close()
					conn.SetDeadline(time.Now().Add(18 * time.Second))
					targetReply(t, conn, tag)
					if got := a.manager.ExitStatus()[0].Branch; got != branch {
						t.Fatal("unexpected WG exit", got)
					}
				}
			}
			probe(0, 'a')
			probe(1, 'b')
			bad := a.listener
			bad.Alternatives = slices.Clone(bad.Alternatives)
			bad.Alternatives[0].Endpoint = "10.233.254.3:1"
			if _, err := a.manager.prepare(bad); err == nil {
				t.Fatal("accepted an unauthorized standby port")
			}
			bad.Alternatives[0] = a.listener.Alternatives[0]
			bad.Alternatives[0].Carrier = "tls"
			if _, err := a.manager.prepare(bad); err == nil {
				t.Fatal("accepted a mixed-mode standby")
			}
			apply(t, x.manager)
			probe(1, 'a')
			apply(t, y.manager)
			requireTargetBlocked(t, dial(t, "tcp", endpoint(a.listener)))
			requireTargetBlocked(t, dial(t, "udp", endpoint(a.listener)))
		})
	}
}
