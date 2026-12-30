package driver

import (
	"bytes"
	"crypto/tls"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"io"
	"net"
	"testing"
	"time"
)

func TestProtocolFilterLoopback(t *testing.T) {
	m := manager(t, Options{})
	l := rule(t, "protected", echo(t))
	l.NodeLimits = &spec.NodeLimits{BlockSOCKS: true, BlockHTTP: true, BlockTLS: true}
	apply(t, m, l)
	request := []byte("GET /example HTTP/1.1\r\nHost: example.test\r\n\r\n")
	for _, msg := range [][]byte{request, []byte("PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"), {5, 1, 0}, {4, 1, 0, 80, 127, 0, 0, 1, 0}} {
		c := dial(t, "tcp", endpoint(l))
		if _, err := c.Write(msg[:1]); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
		if _, err := c.Write(msg[1:]); err != nil {
			t.Fatal(err)
		}
		if n, e := c.Read(make([]byte, 256)); e == nil || n != 0 {
			t.Fatal("blocked handshake was forwarded")
		}
		c.Close()
	}
	c := dial(t, "tcp", endpoint(l))
	tc := tls.Client(c, &tls.Config{ServerName: "example.test", MinVersion: tls.VersionTLS12})
	if tc.Handshake() == nil {
		t.Fatal("TLS reached origin")
	}
	c.Close()
	r := m.LimitReport()
	if r.HTTPDenied != 2 || r.SOCKSDenied != 2 || r.TLSDenied != 1 {
		t.Fatal(r)
	}
	for _, msg := range [][]byte{[]byte("GET"), {22, 3, 3, 0, 32, 1, 0, 0, 4}, {5, 1, 255}, {3, 9, 8, 1}, []byte("not HTTP")} {
		c = dial(t, "tcp", endpoint(l))
		if e := roundtrip(c, msg); e != nil {
			t.Fatal("false positive", e)
		}
		c.Close()
	}
	u := dial(t, "udp", endpoint(l))
	defer u.Close()
	if err := roundtrip(u, request); err != nil {
		t.Fatal("affected UDP", err)
	}
	if m.LimitReport().Unclassified == 0 {
		t.Fatal("no incomplete count")
	}
	l.NodeLimits = nil
	apply(t, m, l)
	c = dial(t, "tcp", endpoint(l))
	defer c.Close()
	if err := roundtrip(c, request); err != nil {
		t.Fatal(err)
	}
}
func TestProtocolFilterConcurrentFragment(t *testing.T) {
	var counts protocolCounts
	cfg := &spec.NodeLimits{BlockHTTP: true}
	for range 20 {
		t.Run("fragment", func(t *testing.T) {
			t.Parallel()
			a, b := net.Pipe()
			defer a.Close()
			data := []byte("GET /app without-protocol\r\n")
			go func() {
				defer b.Close()
				for _, v := range data {
					if _, err := b.Write([]byte{v}); err != nil {
						return
					}
				}
			}()
			conn, ok := counts.screen(a, cfg)
			if !ok {
				t.Fatal("unknown application rejected")
			}
			got, err := io.ReadAll(conn)
			if err != nil || !bytes.Equal(data, got) {
				t.Fatal("stream data lost")
			}
		})
	}
}
func BenchmarkProtocolPrefix(b *testing.B) {
	cfg := &spec.NodeLimits{BlockHTTP: true, BlockSOCKS: true, BlockTLS: true}
	for _, test := range []struct {
		label string
		b     []byte
	}{{"http", []byte("GET / HTTP/1.1\r\n")}, {"unknown", []byte{98, 71, 3, 255}}, {"socks", []byte{5, 1, 0}}} {
		b.Run(test.label, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				recognizePrefix(test.b, cfg)
			}
		})
	}
}
