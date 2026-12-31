package main

import (
	"fmt"
	"io"
	"net"
	"slices"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Keep the application listener and the temporary probe behind the same
// loopback mapping. TCP and UDP see independent, rotating source addresses.
func rotation() {
	var generation atomic.Int32
	natFixture(24200, &generation)
	natFixture(24201, &generation)
	verify := func() bool { return verifyPort("19100", "tcp4") && verifyPort("19100", "udp4") }
	echo()
	c := startCtl()
	defer func() { stop(c) }()
	cat := spec.Catalog{Nodes: []spec.Node{
		{ID: "front", Address: "192.0.2.27", Bind: "127.0.0.1", Pool: "19100"},
		{ID: "ix4", Address: "127.0.0.10", Bind: "127.0.0.11", Pool: "24200-24201", IXProbePort: 24201},
	}}
	commit(cat)
	for _, n := range cat.Nodes {
		defer stop(register(n))
	}
	waitNodes(len(cat.Nodes))
	cat.Templates = []spec.Template{{
		ID: "tpl", Driver: "native", Protocol: "both",
		Paths: []spec.Path{{Entry: "front", Hops: []string{"ix4"}}}, Allow: []string{"127.0.0.1"},
	}}
	commit(cat)
	allowed := func(ips ...string) bool {
		var v struct{ Items []struct{ Observed []string } }
		call("ix-sources?node=front", nil, &v)
		if len(v.Items) != 1 {
			return false
		}
		got := v.Items[0].Observed
		slices.Sort(got)
		slices.Sort(ips)
		return slices.Equal(got, ips)
	}
	wait("separate TCP and UDP observed NAT addresses", 32, func() bool { return allowed("127.0.0.2", "127.0.0.4") })
	cat.Services = []spec.Service{{ID: "web", Port: 19100, TemplateID: "tpl", Target: "127.0.0.1:23510"}}
	commit(cat)
	wait("initial TCP and UDP echo through different NAT IPs", 12, verify)
	transitACL := func() []string {
		for _, v := range state().Plan.Listeners {
			if v.NodeID == "ix4" {
				check(v.Port == 24200, "assigned probe port to service")
				return v.Allow
			}
		}
		panic("no IX listener")
	}
	fmt.Println("initial ACL", transitACL())
	check(slices.Equal(transitACL(), []string{"127.0.0.2/32", "127.0.0.4/32", "192.0.2.27/32"}), "inherited an unexpected IP")
	// Allow the reconnect cooldown to expire. Normal checks are two minutes apart.
	time.Sleep(16 * time.Second)
	generation.Store(1)
	denied := 0
	for range 3 {
		if !verifyPort("19100", "tcp4") {
			denied++
		}
	}
	fmt.Println("after NAT rotation, expected denials before recheck", denied)
	check(denied == 3, "unverified address not rejected")
	wait("targeted recheck after denials before periodic refresh", 45, func() bool {
		return allowed("127.0.0.2", "127.0.0.3", "127.0.0.4", "127.0.0.5")
	})
	wait("TCP and UDP recovered without operator action", 10, verify)
	want := []string{"127.0.0.2/32", "127.0.0.3/32", "127.0.0.4/32", "127.0.0.5/32", "192.0.2.27/32"}
	fmt.Println("verified ACL", transitACL())
	check(slices.Equal(transitACL(), want), "only observed IPs and literal allowed")
	generation.Store(0)
	wait("rotation back reuses still-valid previous NAT IPs", 8, verify)
	stop(c)
	c = nil
	check(verify(), "not working offline")
	c = startCtl()
	wait("only previous verified IPs after restart", 12, func() bool { return slices.Equal(transitACL(), want) && verify() })
}

// Simulate port-specific SNAT without touching the host routing or firewall.
func natFixture(port int, generation *atomic.Int32) {
	public := fmt.Sprintf("127.0.0.10:%d", port)
	private := fmt.Sprintf("127.0.0.11:%d", port)
	ln, err := net.Listen("tcp4", public)
	must(err)
	go func() {
		for {
			in, e := ln.Accept()
			if e != nil {
				return
			}
			go func() {
				defer in.Close()
				d := net.Dialer{Timeout: time.Second, LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, byte(2+generation.Load()))}}
				dst, e := d.Dial("tcp4", private)
				if e != nil {
					return
				}
				defer dst.Close()
				deadline := time.Now().Add(4 * time.Second)
				in.SetDeadline(deadline)
				dst.SetDeadline(deadline)
				go func() {
					io.Copy(dst, in)
					dst.(*net.TCPConn).CloseWrite()
				}()
				io.Copy(in, dst)
			}()
		}
	}()
	sock, e := net.ListenPacket("udp4", public)
	must(e)
	go func() {
		for {
			b := make([]byte, 512)
			n, addr, e := sock.ReadFrom(b)
			if e != nil {
				return
			}
			go func() {
				d := net.Dialer{Timeout: time.Second, LocalAddr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, byte(4+generation.Load()))}}
				dst, e := d.Dial("udp4", private)
				if e != nil {
					return
				}
				defer dst.Close()
				dst.SetDeadline(time.Now().Add(2 * time.Second))
				if _, e = dst.Write(b[:n]); e != nil {
					return
				}
				if m, e := dst.Read(b); e == nil {
					sock.WriteTo(b[:m], addr)
				}
			}()
		}
	}()
}
