package nodechannel

import (
	"crypto/tls"
	"net"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

func TestSecureChannelIdentity(t *testing.T) {
	ca, e := identity.Authority("lab")
	if e != nil {
		t.Fatal(e)
	}
	s, e := ca.Server("localhost", "localhost")
	if e != nil {
		t.Fatal(e)
	}
	server, _ := s.TLS()
	roots, _ := ca.Root()
	pin := identity.Fingerprint(server.Leaf)
	node := func(ca identity.Pair) []tls.Certificate {
		csr, key, _ := identity.CSR("edge", "")
		pub, e := ca.Client("edge", csr)
		if e != nil {
			t.Fatal(e)
		}
		cert, e := (identity.Pair{Cert: pub, Key: key}).TLS()
		if e != nil {
			t.Fatal(e)
		}
		return []tls.Certificate{cert}
	}
	other, _ := identity.Authority("other")
	token := "single-use-sample"
	for _, c := range []struct {
		name, id, pin, token string
		cert                 []tls.Certificate
		ok                   bool
	}{
		{"registered", "edge", pin, "", node(ca), true},
		{"enrollment", "edge", pin, token, nil, true},
		{"wrong issuer", "edge", pin, "", node(other), false},
		{"wrong controller", "edge", identity.Random(), "", node(ca), false},
		{"wrong node", "not-edge", pin, "", node(ca), false},
		{"wrong token", "edge", pin, "other", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ln, e := net.Listen("tcp", "127.0.0.1:0")
			if e != nil {
				t.Fatal(e)
			}
			defer ln.Close()
			done := make(chan bool, 1)
			go func() {
				raw, e := ln.Accept()
				if e != nil {
					done <- false
					return
				}
				defer raw.Close()
				raw.SetDeadline(time.Now().Add(4 * time.Second))
				stream, p, e := Accept(raw, server, roots, func(id string) string {
					if id == "edge" {
						return identity.Hash(token)
					}
					return ""
				})
				if e != nil {
					done <- false
					return
				}
				if (len(c.cert) > 0) != (p != nil) {
					done <- false
					return
				}
				_, e = stream.Write([]byte{9})
				done <- e == nil
			}()
			conn, e := net.Dial("tcp", ln.Addr().String())
			if e != nil {
				t.Fatal(e)
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(4 * time.Second))
			stream, e := connect(conn, ln.Addr().String(), c.pin, c.id, c.token, c.cert)
			if e == nil {
				var b [1]byte
				_, e = stream.Read(b[:])
			}
			conn.Close()
			accepted := <-done
			if (e == nil) != c.ok || accepted != c.ok {
				t.Fatalf("got accepted=%v err=%v", accepted, e)
			}
		})
	}
}
func TestSecureAddressRejectsCredentials(t *testing.T) {
	for _, v := range []string{"tcp://", "tcp://no-port", "http://user:secret@example.org:987", "https://a/path", "http://host?x=y", "https://bad#fragment", "ws://host"} {
		if _, e := Endpoint(v); e == nil {
			t.Fatal(v)
		}
	}
}
