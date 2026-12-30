package driver

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestFirstResponseProtocolFilter(t *testing.T) {
	policy := &spec.NodeLimits{BlockHTTP: true, BlockTLS: true, BlockSOCKS: true, InspectReply: true, HandshakeMS: 300}
	hello := append([]byte{22, 3, 3, 0, 42, 2, 0, 0, 38, 3, 3}, make([]byte, 32)...)
	hello = append(hello, 0, 0x13, 1, 0)
	var counts protocolCounts
	for _, tc := range []struct {
		p      []byte
		reject bool
	}{
		{[]byte("HTTP/1.1 200 OK\r\n\r\nhello"), true},
		{[]byte("HTTP/1.0 501 Not Implemented\r\n"), true},
		{hello, true},
		{[]byte{0, 90, 0, 80, 127, 0, 0, 1}, true},
		{[]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80}, true},
		{[]byte{5, 0, 0, 3, 4, 't', 'e', 's', 't', 0, 80}, true},
		{[]byte{5, 0}, false}, {[]byte("HTTP/1.0 ABC OK\r\n"), false},
		{hello[:len(hello)-1], false}, {[]byte("HELLO\r\n"), false}, {[]byte{5, 255, 0, 1, 2}, false},
	} {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			for _, b := range tc.p {
				if _, e := server.Write([]byte{b}); e != nil {
					return
				}
			}
		}()
		guard := &responseStream{Conn: client, policy: policy, counts: &counts}
		raw, e := io.ReadAll(guard)
		client.Close()
		if tc.reject && (e != errProtocolDenied || len(raw) != 0) || !tc.reject && (e != nil || !bytes.Equal(raw, tc.p)) {
			t.Errorf("%x: %v %x", tc.p, e, raw)
		}
	}
	if counts.replies.Load() != 6 || counts.socks.Load() != 3 || counts.tls.Load() != 1 || counts.http.Load() != 2 {
		t.Fatal("wrong counters")
	}
}
func TestResponseWindowAndHalfClose(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	defer client.Close()
	guard := &responseStream{Conn: client, policy: &spec.NodeLimits{BlockHTTP: true, InspectReply: true, HandshakeMS: 100}, counts: &protocolCounts{}}
	wrote := make(chan struct{})
	go func() {
		server.Write([]byte("HTTP"))
		close(wrote)
		time.Sleep(180 * time.Millisecond)
		server.Write([]byte(" test"))
	}()
	result := make(chan error, 1)
	go func() {
		b := make([]byte, 9)
		_, e := io.ReadFull(guard, b)
		if e == nil && string(b) != "HTTP test" {
			e = io.ErrUnexpectedEOF
		}
		result <- e
	}()
	<-wrote
	_ = guard.SetReadDeadline(time.Now().Add(2 * time.Second))
	if e := <-result; e != nil {
		t.Fatal(e)
	}
	if guard.counts.unknown.Load() != 1 {
		t.Fatalf("inspection window extended by external deadline change")
	}
}
func TestProtocolReplyOnRealTCP(t *testing.T) {
	ls, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ls.Close()
	m := manager(t, Options{})
	l := rule(t, "filter", ls.Addr().String())
	l.NodeLimits = &spec.NodeLimits{BlockHTTP: true, InspectReply: true, HandshakeMS: 200}
	const reply = "HTTP/1.1 200 OK\r\nContent-Length: 1\r\n\r\nA"
	for _, on := range []bool{true, false} {
		limits := l.NodeLimits.Clone()
		limits.InspectReply = on
		l.NodeLimits = limits
		apply(t, m, l)
		go func() {
			c, e := ls.Accept()
			if e != nil {
				return
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(2 * time.Second))
			if _, e = io.ReadFull(c, make([]byte, 3)); e == nil {
				io.WriteString(c, "HT")
				io.WriteString(c, reply[2:])
			}
		}()
		c := dial(t, "tcp", endpoint(l))
		if _, e := c.Write([]byte("abc")); e != nil {
			t.Fatal(e)
		}
		raw, e := io.ReadAll(c)
		c.Close()
		if on && (len(raw) != 0 || m.LimitReport().ReplyDenied != 1) || !on && (e != nil || string(raw) != reply) {
			t.Fatal(on, string(raw), e)
		}
	}
}
