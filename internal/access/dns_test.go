package access

import (
	"context"
	"net"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// Exercise the real Go DNS parser and resolver. All DNS traffic goes to a
// temporary unprivileged loopback socket, even on a host with corporate DNS.
func TestAccessDNSWire(t *testing.T) {
	conn, e := net.ListenPacket("udp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	var phase atomic.Int32
	done := make(chan struct{})
	defer func() { conn.Close(); <-done }()
	go func() {
		defer close(done)
		buf := make([]byte, 2048)
		for {
			n, from, e := conn.ReadFrom(buf)
			if e != nil {
				return
			}
			var req dnsmessage.Message
			if e = req.Unpack(buf[:n]); e != nil || len(req.Questions) != 1 {
				continue
			}
			q := req.Questions[0]
			res := dnsmessage.Message{Header: dnsmessage.Header{ID: req.ID, Response: true, Authoritative: true, RecursionAvailable: true}, Questions: req.Questions}
			when := phase.Load()
			switch {
			case when == 1 || when == 2 && q.Type == dnsmessage.TypeAAAA:
				res.RCode = dnsmessage.RCodeServerFailure
			case when == 3:
				res.RCode = dnsmessage.RCodeNameError
			case when == 4:
				// NOERROR / NODATA with an empty answer set.
			default:
				for i := 0; i < 2; i++ {
					rr := dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, Type: q.Type, TTL: 30}}
					last := byte(10 + when*10 + int32(i))
					switch q.Type {
					case dnsmessage.TypeA:
						rr.Body = &dnsmessage.AResource{A: [4]byte{192, 0, 2, last}}
					case dnsmessage.TypeAAAA:
						rr.Body = &dnsmessage.AAAAResource{AAAA: [16]byte{0x20, 1, 0xd, 0xb8, 15: last}}
					default:
						continue
					}
					res.Answers = append(res.Answers, rr)
				}
			}
			if raw, err := res.Pack(); err == nil {
				_, _ = conn.WriteTo(raw, from)
			}
		}
	}()
	resolver := &net.Resolver{PreferGo: true, StrictErrors: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp4", conn.LocalAddr().String())
	}}
	var record Record
	for step := range 6 {
		phase.Store(int32(step))
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		record = record.Refresh(ctx, resolver, "edge.hopaxis.test", time.Unix(int64(step+1), 0))
		cancel()
		t.Logf("step %d, A %v %s, AAAA %v %s", step, record.IPv4.IPs, record.IPv4.Error, record.IPv6.IPs, record.IPv6.Error)
		want4, want6 := []string{"192.0.2.10", "192.0.2.11"}, []string{"2001:db8::a", "2001:db8::b"}
		if step >= 2 {
			want4 = []string{"192.0.2.30", "192.0.2.31"}
		}
		if step == 5 {
			want4 = []string{"192.0.2.60", "192.0.2.61"}
			want6 = []string{"2001:db8::3c", "2001:db8::3d"}
		}
		if !slices.Equal(record.IPv4.IPs, want4) || !slices.Equal(record.IPv6.IPs, want6) {
			t.Fatalf("step %d changed the wrong family: %+v", step, record)
		}
	}
}
