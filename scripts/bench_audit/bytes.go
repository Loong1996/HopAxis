//go:build linux

package main

import (
	"io"
	"net"
	"sync/atomic"
	"time"
)

type flow struct{ Up, Down, Connections uint64 }
type watch struct {
	up, down, conns atomic.Uint64
}

var probes = map[string]*watch{}

type counter struct {
	dest net.Conn
	n    *atomic.Uint64
}

func (c counter) Write(b []byte) (int, error) {
	n, e := c.dest.Write(b)
	c.n.Add(uint64(n))
	return n, e
}
func takeWire() map[string]flow {
	out := map[string]flow{}
	for id, v := range probes {
		out[id] = flow{v.up.Load(), v.down.Load(), v.conns.Load()}
	}
	return out
}
func observe(id string, tcp bool) string {
	dest := panel
	if tcp {
		dest = "127.0.0.1:19811"
	}
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	check(e)
	w := &watch{}
	probes[id] = w
	go func() {
		for {
			a, err := l.Accept()
			check(err)
			b, err := net.DialTimeout("tcp4", dest, 2*time.Second)
			check(err)
			w.conns.Add(1)
			go func() { defer a.Close(); defer b.Close(); io.Copy(counter{b, &w.up}, a) }()
			go func() { defer b.Close(); defer a.Close(); io.Copy(counter{a, &w.down}, b) }()
		}
	}()
	return l.Addr().String()
}
