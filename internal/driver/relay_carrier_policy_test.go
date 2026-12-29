package driver

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/go-gost/relay"
)

func TestGOSTCarrierValidation(t *testing.T) {
	m := manager(t, Options{})
	if !slices.Contains(m.Capabilities(), "gost-carrier-v1") {
		t.Fatal("missing carrier capability")
	}
	entry, _, _ := backupRelayPair(t)
	for i, edit := range []func(){
		func() { entry.Tunnel.Carrier = "" },
		func() { entry.RelayChain[0].Carrier = "wss" },
		func() { entry.Alternatives[0].Carrier = "mux-tls" },
		func() { entry.RelayPaths[0].Exits[1].Carrier = "" },
		func() { entry.RelayPaths[0].RelayChain[1].Carrier = "tls" },
		func() { setRelayCarrier(entry, "ws") },
		func() { setRelayCarrier(entry, "custom") },
	} {
		setRelayCarrier(entry, "mux-wss")
		edit()
		if _, err := m.prepare(entry); err == nil {
			t.Fatalf("accepted mixed or invalid carrier %d", i)
		}
	}
	front, server, back := reversePair(t)
	for _, l := range []spec.Listener{front, server, back} {
		setRelayCarrier(l, "wss")
		if _, err := m.prepare(l); err == nil {
			t.Fatal("accepted forward carrier in reverse mode")
		}
	}
	client, exit := tunnelPair(t, "tcp")
	setRelayCarrier(client, "mux-tls")
	setRelayCarrier(exit, "mux-tls")
	client.Tunnel.Targets = []string{client.Target}
	exit.Role = "entry"
	for _, bad := range []spec.Listener{client, exit} {
		if _, err := m.prepare(bad); err == nil {
			t.Fatal("mixed GOST carrier client and server roles")
		}
	}
}

func TestGOSTCarrierAuthentication(t *testing.T) {
	for _, mode := range []string{"wss", "mux-tls", "mux-wss"} {
		t.Run(mode, func(t *testing.T) {
			entry, exit := tunnelPair(t, "tcp")
			other, _ := tunnelPair(t, "tcp")
			setRelayCarrier(entry, mode)
			setRelayCarrier(exit, mode)
			ix := manager(t, Options{})
			apply(t, ix, exit)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			for i, edit := range []func(*spec.Tunnel){
				func(t *spec.Tunnel) { t.ServerName = "other.test" },
				func(t *spec.Tunnel) { t.CA = other.Tunnel.CA },
				func(t *spec.Tunnel) { t.Password = rand.Text() },
				func(t *spec.Tunnel) { t.Username = "fake" },
				func(t *spec.Tunnel) {
					t.Carrier = "mux-wss"
					if mode == "mux-wss" {
						t.Carrier = "wss"
					}
				},
			} {
				v, creds := entry, *entry.Tunnel
				edit(&creds)
				v.Tunnel = &creds
				client, err := ix.prepare(v)
				if err != nil {
					t.Fatal(err)
				}
				defer client.closeRelaySessions()
				if conn, err := client.dialRelay(ctx, &net.Dialer{}, "tcp", entry.Target); err == nil {
					conn.Close()
					t.Fatalf("bad handshake %d accepted", i)
				}
			}

			// Check each stream separately after a valid carrier admission.
			client, err := ix.prepare(entry)
			if err != nil {
				t.Fatal(err)
			}
			defer client.closeRelaySessions()
			for _, tc := range []struct {
				network, target, password string
				status                    byte
			}{
				{"tcp", entry.Target, rand.Text(), relay.StatusUnauthorized},
				{"udp", entry.Target, entry.Tunnel.Password, relay.StatusForbidden},
				{"tcp", other.Target, entry.Tunnel.Password, relay.StatusForbidden},
				{"tcp", entry.Target, entry.Tunnel.Password, relay.StatusOK},
			} {
				stream, err := client.relayStream(ctx, &net.Dialer{}, 0)
				if err != nil {
					t.Fatal(err)
				}
				v, creds := *client, *client.Tunnel
				creds.Password, v.Tunnel = tc.password, &creds
				conn, err := v.openRelay(ctx, stream, tc.network, tc.target)
				if tc.status != relay.StatusOK {
					var rejection *relayRejection
					if !errors.As(err, &rejection) || rejection.status != tc.status {
						t.Fatalf("expected status %d, got %v", tc.status, err)
					}
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(time.Second))
				if err := roundtrip(conn, []byte("authorized")); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestGOSTCarrierWSSUpgrade(t *testing.T) {
	entry, exit := tunnelPair(t, "tcp")
	setRelayCarrier(entry, "wss")
	setRelayCarrier(exit, "wss")
	ix := manager(t, Options{})
	apply(t, ix, exit)
	client, err := ix.prepare(entry)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/ws/mux", "/ws?query", "/ws"} {
		tc := tls.Client(dial(t, "tcp", endpoint(exit)), client.tls)
		if _, err := fmt.Fprintf(tc, "GET %s HTTP/1.1\r\nHost: exit.test\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: AAAAAAAAAAAAAAAAAAAAAA==\r\n\r\n", path); err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(tc), nil)
		if err != nil {
			t.Fatal(err)
		}
		if (resp.StatusCode == http.StatusSwitchingProtocols) != (path == "/ws") {
			t.Fatal(path, resp.StatusCode)
		}
		resp.Body.Close()
		tc.Close()
	}
}

func TestGOSTCarrierListenerIsolationAndRevocation(t *testing.T) {
	for _, mode := range []string{"mux-tls", "mux-wss"} {
		t.Run(mode, func(t *testing.T) {
			entry, exit := tunnelPair(t, "both")
			setRelayCarrier(entry, mode)
			setRelayCarrier(exit, mode)
			second := entry
			second.ID, second.Port, second.Target = "second", freePort(t), echo(t)
			exit.Tunnel.Targets = []string{entry.Target, second.Target}
			f, x := manager(t, Options{}), manager(t, Options{})
			apply(t, x, exit)
			apply(t, f, entry, second)
			check := func(l spec.Listener) net.Conn {
				t.Helper()
				conn := dial(t, "tcp", endpoint(l))
				t.Cleanup(func() { conn.Close() })
				if err := roundtrip(conn, []byte("live")); err != nil {
					t.Fatal(err)
				}
				return conn
			}
			a, b := check(entry), check(second)
			if got := len(x.slots.tcp); got != 4 {
				t.Fatal("entries shared a physical carrier", got)
			}
			bad, tunnel := exit, *exit.Tunnel
			bad.ID, bad.Tunnel = "other", &tunnel
			bad.Tunnel.Carrier = "wss"
			if x.Apply(t.Context(), []spec.Listener{exit, bad}) == nil {
				t.Fatal("accepted overlapping carriers")
			}
			apply(t, f, entry)
			requireTargetBlocked(t, b)
			if err := roundtrip(a, []byte("unrelated")); err != nil {
				t.Fatal("retired unrelated client", err)
			}
			exit.Tunnel.Targets = []string{second.Target}
			apply(t, x, exit)
			requireTargetBlocked(t, a)
			requireTargetBlocked(t, dial(t, "tcp", endpoint(entry)))
			exit.Tunnel.Targets = append(exit.Tunnel.Targets, entry.Target)
			apply(t, x, exit)
			check(entry)
		})
	}
}

func TestGOSTCarrierFixedChainTrust(t *testing.T) {
	for _, mode := range []string{"wss", "mux-tls", "mux-wss"} {
		t.Run(mode, func(t *testing.T) {
			entry, hops, exit := fixedRelayPair(t, 2)
			for _, l := range []spec.Listener{entry, hops[0], hops[1], exit} {
				setRelayCarrier(l, mode)
			}
			front, route := manager(t, Options{}), manager(t, Options{})
			apply(t, route, hops[0], hops[1], exit)
			apply(t, front, entry)
			ping(t, endpoint(entry), 2500)
			if len(front.ExitStatus()) != 0 {
				t.Fatal("fixed chain became a selection")
			}
			// Every hop is individually reachable from the entry. A bad
			// inner credential or certificate must never skip a layer.
			for _, edit := range []func(*spec.Listener){
				func(v *spec.Listener) { v.RelayChain[1].CA = v.RelayChain[0].CA },
				func(v *spec.Listener) { v.RelayChain[1].Password = rand.Text() },
				func(v *spec.Listener) { v.Tunnel.ServerName = "other.test" },
			} {
				v, tunnel := entry, *entry.Tunnel
				v.RelayChain, v.Tunnel = slices.Clone(entry.RelayChain), &tunnel
				edit(&v)
				apply(t, front, v)
				requireTargetBlocked(t, dial(t, "tcp", endpoint(v)))
			}
			apply(t, front, entry)
			ping(t, endpoint(entry), 100)
		})
	}
}
