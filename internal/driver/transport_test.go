package driver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/coder/websocket"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestProxyHeader(t *testing.T) {
	for _, source := range []string{"192.0.2.1:1234", "[2001:db8::1]:3020"} {
		p := proxyInfo{netip.MustParseAddrPort(source), netip.MustParseAddrPort(source)}
		for _, v := range []string{"v1", "v2"} {
			b := p.marshal(v)
			r := bufio.NewReader(bytes.NewReader(append(b, []byte("data")...)))
			got, e := readProxy(r)
			if e != nil || got != p {
				t.Fatalf("%s %v %v", v, got, e)
			}
			if rest, _ := io.ReadAll(r); string(rest) != "data" {
				t.Fatal("lost payload")
			}
			for i := 0; i < len(b); i++ {
				if _, e := readProxy(bufio.NewReader(bytes.NewReader(b[:i]))); e == nil {
					t.Fatal("accepted truncated header")
				}
			}
		}
	}
	for _, line := range []string{"PROXY UNKNOWN\r\n", "GET / HTTP/1.0\r\n", "PROXY TCP6 1.2.3.4 5.6.7.8 12 34\r\n", "PROXY TCP4 1.2.3.4 5.6.7.8 12 34\n", "PROXY TCP4 1.2.3.4 5.6.7.8 0 34\r\n"} {
		if _, e := readProxy(bufio.NewReader(bytes.NewBufferString(line))); e == nil {
			t.Fatal("invalid header accepted", line)
		}
	}
}

func TestReceiveProxyACLAndTranslate(t *testing.T) {
	m := manager(t, Options{})
	s := rule(t, "proxy", echo(t))
	s.Protocol = "tcp"
	s.Allow = []string{"192.0.2.0/24"}
	s.Transport = &spec.Transport{ProxyReceive: true, ProxySend: "v2", ProxyTrusted: []string{"127.0.0.1/32"}}
	apply(t, m, s)
	p := proxyInfo{netip.MustParseAddrPort("192.0.2.6:1234"), netip.MustParseAddrPort("203.0.113.2:80")}
	c := dial(t, "tcp", endpoint(s))
	if _, err := c.Write(append(p.marshal("v1"), []byte("payload")...)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(c)
	got, e := readProxy(reader)
	if e != nil || got != p {
		t.Fatalf("%v %v", got, e)
	}
	b := make([]byte, 7)
	if _, err := io.ReadFull(reader, b); err != nil || string(b) != "payload" {
		t.Fatal(err, b)
	}
	c.Close()
	reject := func() {
		c := dial(t, "tcp", endpoint(s))
		defer c.Close()
		c.Write(append(p.marshal("v1"), []byte("payload")...))
		if n, e := c.Read(b); n > 0 || e == nil {
			t.Fatalf("untrusted forwarded %d %v", n, e)
		}
	}
	p.from = netip.MustParseAddrPort("198.51.100.7:1234")
	reject()
	p = got
	s.Transport.ProxyTrusted = []string{"127.0.0.2"}
	apply(t, m, s)
	reject()
	s.Transport.ProxyTrusted = []string{"0.0.0.0/0"}
	if m.Apply(t.Context(), []spec.Listener{s}) == nil {
		t.Fatal("trusted everyone")
	}
	s.Transport = &spec.Transport{ProxySend: "v1"}
	s.Allow = []string{"127.0.0.1"}
	apply(t, m, s)
	c = dial(t, "tcp", endpoint(s))
	defer c.Close()
	info, e := readProxy(bufio.NewReader(c))
	if e != nil || info.from.String() != c.LocalAddr().String() || info.to.String() != c.RemoteAddr().String() {
		t.Fatal(info, e)
	}
}

func TestOutboundTLSWSS(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/socket":
			ws, e := websocket.Accept(w, r, nil)
			if e != nil {
				t.Error(e)
				return
			}
			defer ws.CloseNow()
			kind, data, e := ws.Read(r.Context())
			if e != nil {
				t.Error(e)
				return
			}
			if kind != websocket.MessageBinary {
				t.Error(kind)
			}
			if e = ws.Write(r.Context(), kind, data); e != nil {
				t.Error(e)
			}
		case "/redirect":
			http.Redirect(w, r, "https://localhost:1/", http.StatusFound)
		default:
			w.Write([]byte("TLS"))
		}
	}))
	defer server.Close()
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	for _, path := range []string{"", "/socket", "/redirect", "/reject"} {
		t.Run("target"+path, func(t *testing.T) {
			c := dial(t, "tcp", server.Listener.Addr().String())
			defer c.Close()
			name := "127.0.0.1"
			if path == "/reject" {
				name = "untrusted.invalid"
			}
			wrapped, err := wrapStream(t.Context(), c, &tls.Config{RootCAs: pool, ServerName: name, MinVersion: tls.VersionTLS12}, path)
			if path == "/reject" || path == "/redirect" {
				if err == nil {
					t.Fatal("untrusted certificate or redirect accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer wrapped.Close()
			if path == "" {
				io.WriteString(wrapped, "GET / HTTP/1.0\r\nHost: test\r\n\r\n")
				data, e := io.ReadAll(wrapped)
				if e != nil || !bytes.HasSuffix(data, []byte("TLS")) {
					t.Fatal(e, string(data))
				}
			} else if e := roundtrip(wrapped, []byte("binary sample")); e != nil {
				t.Fatal(e)
			}
		})
	}
}

func TestTFO(t *testing.T) {
	m := manager(t, Options{})
	s := rule(t, "fastopen", echo(t))
	s.Protocol = "tcp"
	s.Transport = &spec.Transport{FastOpen: true}
	if hasTFO() {
		apply(t, m, s)
		c := dial(t, "tcp", endpoint(s))
		defer c.Close()
		if e := roundtrip(c, []byte("TFO enabled")); e != nil {
			t.Fatal(e)
		}
	} else if m.Apply(t.Context(), []spec.Listener{s}) == nil {
		t.Fatal("unsupported fast open was accepted")
	}
}

func TestAbortBlockedHeader(t *testing.T) {
	m := manager(t, Options{})
	s := rule(t, "abort", echo(t))
	s.Protocol = "tcp"
	s.Transport = &spec.Transport{ProxyReceive: true, ProxyTrusted: []string{"127.0.0.1"}}
	apply(t, m, s)
	c := dial(t, "tcp", endpoint(s))
	defer c.Close()
	io.WriteString(c, "PRO")
	ch := make(chan error, 1)
	go func() { ch <- m.Apply(context.Background(), nil) }()
	select {
	case e := <-ch:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("unconfirmed PROXY source blocked closing")
	}
}
