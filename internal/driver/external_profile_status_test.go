//go:build unix

package driver

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestExternalProfileStatusScope(t *testing.T) {
	write := externalTestFile(t)
	m := externalTestManager(t)
	tcp, udp := localPair(t)
	defer tcp.Close()
	defer udp.Close()
	reserved, remoteUDP := localPair(t)
	defer reserved.Close()
	defer remoteUDP.Close()
	local, target := tcp.Addr().String(), reserved.Addr().String()
	row := externalRecord(target, local)
	optIn := strings.Replace(row, "{", `{"health":"tcp",`, 1)
	noConnection := func(listener *net.TCPListener) {
		t.Helper()
		listener.SetDeadline(time.Now().Add(30 * time.Millisecond))
		if conn, err := listener.Accept(); err == nil || !err.(net.Error).Timeout() {
			if conn != nil {
				conn.Close()
			}
			t.Fatalf("unexpected connection: %v", err)
		}
	}
	status := func() spec.ExternalServiceStatus {
		t.Helper()
		r := m.ExternalServices(t.Context())
		if r.Invalid || len(r.Profiles) != 1 {
			t.Fatalf("status %+v", r)
		}
		b, err := json.Marshal(r)
		if err != nil || strings.Contains(string(b), local) || strings.Contains(string(b), target) || strings.Contains(string(b), "transport.json") {
			t.Fatalf("endpoint leak %s", b)
		}
		return r.Profiles[0]
	}
	write("[" + row + "]")
	initial := status()
	if initial.Health != "unchecked" || initial.Active != 0 || initial.Changed || initial.Grant != spec.ExternalServiceGrant("local-a", "both", target) {
		t.Fatal(initial)
	}
	noConnection(tcp)
	write("[" + optIn + "]")
	if got := status(); got.Health != "tcp_open" || got.Version == initial.Version || got.Grant != initial.Grant {
		t.Fatal(got)
	}
	tcp.SetDeadline(time.Now().Add(time.Second))
	conn, err := tcp.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(time.Second))
	if n, err := conn.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("TCP check sent payload %d %v", n, err)
	}
	udp.SetReadDeadline(time.Now().Add(30 * time.Millisecond))
	if _, _, err := udp.ReadFrom(make([]byte, 1)); err == nil || !err.(net.Error).Timeout() {
		t.Fatal("unexpected UDP check", err)
	}
	noConnection(reserved)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := m.ExternalServices(ctx).Profiles[0]; got.Health != "unknown" {
		t.Fatal(got)
	}
	noConnection(tcp)
	tcp.Close()
	if got := status(); got.Health != "tcp_failed" {
		t.Fatal(got)
	}
	write("[" + strings.Replace(row, "both", "udp", 1) + "]")
	if got := status(); got.Health != "unchecked" || got.Protocol != "udp" {
		t.Fatal(got)
	}
	for _, bad := range []string{
		strings.Replace(optIn, "both", "udp", 1), strings.Replace(optIn, "tcp", "udp", 1),
		strings.Replace(optIn, "tcp", target, 1), strings.Replace(optIn, "{", `{"health":"tcp",`, 1),
		strings.Replace(optIn, "{", `{"command":"restart",`, 1),
		strings.Replace(optIn, local, "127.0.0.2:9000", 1),
	} {
		write("[" + bad + "]")
		if got := m.ExternalServices(t.Context()); !got.Invalid || len(got.Profiles) != 0 {
			t.Fatal("accepted invalid grant", bad)
		}
	}
	noConnection(reserved)
}

func TestExternalProfileStatusDriftAndRecovery(t *testing.T) {
	write := externalTestFile(t)
	m := externalTestManager(t)
	a, b := echo(t), echo(t)
	s := rule(t, "line", "app.example:443")
	s.Driver, s.ExternalProfile = "external", "local-a"
	write("[" + externalRecord(s.Target, a) + "]")
	apply(t, m, s)
	get := func() spec.ExternalServiceStatus { return m.ExternalServices(t.Context()).Profiles[0] }
	before := get()
	if before.Active != 1 || before.Changed {
		t.Fatal(before)
	}
	write("[" + externalRecord(s.Target, b) + "]")
	if got := get(); !got.Changed || got.Version == before.Version || got.Grant != before.Grant || got.Active != 1 {
		t.Fatal(got)
	}
	s.RestartToken = "reload"
	apply(t, m, s)
	if got := get(); got.Changed || got.Active != 1 {
		t.Fatal(got)
	}
	ping(t, endpoint(s), 128)
	write("[" + strings.Replace(externalRecord(s.Target, endpoint(s)), "{", `{"health":"tcp",`, 1) + "]")
	if got := get(); !got.Changed || got.Health != "conflict" {
		t.Fatal(got)
	}
	apply(t, m)
	write("[" + externalRecord(s.Target, b) + "]")
	if got := get(); got.Active != 0 || got.Changed {
		t.Fatal(got)
	}
	apply(t, m, s)
	ping(t, endpoint(s), 128)
}
