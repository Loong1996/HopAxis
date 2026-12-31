package driver

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/quic"
)

// The same public port carries independent TCP and UDP applications.
// Handshakes end at the real loopback target; no forwarding TLS keys or
// HTTP routing rules are configured in the Node.
func TestNativeHTTPSWebSocketAndQUIC(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	tcp, udp := localPair(t)
	defer udp.Close()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" {
			c, e := websocket.Accept(w, r, nil)
			if e != nil {
				return
			}
			defer c.CloseNow()
			kind, b, e := c.Read(ctx)
			if e == nil {
				_ = c.Write(ctx, kind, b)
			}
			return
		}
		if r.TLS == nil {
			http.Error(w, "TLS required", 400)
			return
		}
		io.WriteString(w, "secure stream")
	}))
	srv.Listener.Close()
	srv.Listener = tcp
	srv.StartTLS()
	defer srv.Close()
	const alpn = "hopaxis-loopback"
	host, err := quic.NewEndpoint(udp, &quic.Config{TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, Certificates: srv.TLS.Certificates, NextProtos: []string{alpn}}})
	if err != nil {
		t.Fatal(err)
	}
	closeQUIC := func(e *quic.Endpoint) {
		closeCtx, stop := context.WithTimeout(context.Background(), 250*time.Millisecond)
		defer stop()
		_ = e.Close(closeCtx)
	}
	defer closeQUIC(host)
	m := manager(t, Options{})
	l := rule(t, "secure", tcp.Addr().String())
	apply(t, m, l)
	addr := endpoint(l)
	client := srv.Client()
	client.Timeout = 4 * time.Second
	resp, err := client.Get("https://" + addr + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || string(body) != "secure stream" || resp.TLS == nil || !srv.Certificate().Equal(resp.TLS.PeerCertificates[0]) {
		t.Fatal("HTTPS payload or destination identity changed", err)
	}
	ws, _, err := websocket.Dial(ctx, "wss://"+addr+"/ws", &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err = ws.Write(ctx, websocket.MessageBinary, []byte{0, 1, 2, 0xff}); err != nil {
		t.Fatal(err)
	}
	kind, b, err := ws.Read(ctx)
	if err != nil || kind != websocket.MessageBinary || string(b) != "\x00\x01\x02\xff" {
		t.Fatal("WSS mismatch", err)
	}
	local, err := quic.Listen("udp4", "127.0.0.1:0", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeQUIC(local)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	clientTLS := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, ServerName: "127.0.0.1", NextProtos: []string{alpn}}
	conn, err := local.Dial(ctx, "udp4", addr, &quic.Config{TLSConfig: clientTLS})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Abort(nil)
	peer, err := host.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Abort(nil)
	out, err := conn.NewStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out.SetReadContext(ctx)
	out.SetWriteContext(ctx)
	if _, e := out.Write([]byte("quic")); e != nil {
		t.Fatal(e)
	}
	if e := out.Flush(); e != nil {
		t.Fatal(e)
	}
	in, err := peer.AcceptStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	in.SetReadContext(ctx)
	in.SetWriteContext(ctx)
	buf := make([]byte, 4)
	if _, err = io.ReadFull(in, buf); err != nil || string(buf) != "quic" {
		t.Fatal("QUIC request", err)
	}
	if _, err = in.Write([]byte("pong")); err != nil {
		t.Fatal(err)
	}
	if err = in.Flush(); err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadFull(out, buf); err != nil || string(buf) != "pong" {
		t.Fatal("QUIC reply", err)
	}
}

func TestNativeDNSAAAAOverUDP(t *testing.T) {
	tcp, udp := localPair(t)
	defer tcp.Close()
	defer udp.Close()
	udp.SetDeadline(time.Now().Add(3 * time.Second))
	m := manager(t, Options{})
	l := rule(t, "dns", udp.LocalAddr().String())
	l.Protocol = "udp"
	apply(t, m, l)
	name := dnsmessage.MustNewName("fixture.invalid.")
	q := dnsmessage.Question{Name: name, Type: dnsmessage.TypeAAAA, Class: dnsmessage.ClassINET}
	query := dnsmessage.Message{Header: dnsmessage.Header{ID: 379}, Questions: []dnsmessage.Question{q}}
	raw, err := query.Pack()
	if err != nil {
		t.Fatal(err)
	}
	c := dial(t, "udp", endpoint(l))
	defer c.Close()
	if _, err = c.Write(raw); err != nil {
		t.Fatal(err)
	}
	var buf [1024]byte
	n, from, err := udp.ReadFromUDP(buf[:])
	if err != nil {
		t.Fatal(err)
	}
	var received dnsmessage.Message
	if received.Unpack(buf[:n]) != nil || len(received.Questions) != 1 || received.Questions[0] != q {
		t.Fatal("invalid question")
	}
	received.Response = true
	answer := [16]byte{0x20, 1, 0x0d, 0xb8, 15: 42}
	received.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: name, Type: q.Type, Class: q.Class, TTL: 30}, Body: &dnsmessage.AAAAResource{AAAA: answer}}}
	reply, err := received.Pack()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = udp.WriteToUDP(reply, from); err != nil {
		t.Fatal(err)
	}
	n, err = c.Read(buf[:])
	if err != nil {
		t.Fatal(err)
	}
	var result dnsmessage.Message
	if result.Unpack(buf[:n]) != nil || !result.Response || result.ID != query.ID || len(result.Answers) != 1 {
		t.Fatal("invalid answer")
	}
	if a, ok := result.Answers[0].Body.(*dnsmessage.AAAAResource); !ok || a.AAAA != answer {
		t.Fatal("lost AAAA record")
	}
}
