// Black-box test for scripts/test_ix_sources_linux.sh. All processes, DNS
// answers, node identities and controller data live inside one offline guest.
package main

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"slices"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/net/dns/dnsmessage"
)

const ctl = "https://127.0.0.1:19800"

var pw = rand.Text()
var web *http.Client
var phase atomic.Int32
var hits [3]atomic.Int64

type M = map[string]any

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func check(ok bool, why string) {
	if !ok {
		panic(why)
	}
}

func wait(name string, seconds int, f func() bool) {
	t := time.Now()
	for time.Since(t) < time.Duration(seconds)*time.Second {
		if f() {
			fmt.Printf("PASS %s %.3fs\n", name, time.Since(t).Seconds())
			return
		}
		time.Sleep(240 * time.Millisecond)
	}
	panic("timeout " + name)
}

func launch(args ...string) *exec.Cmd {
	cmd := exec.Command("/qa/hopaxis", args...)
	cmd.Env = append(os.Environ(), "HOPAXIS_ALLOW_OFFICIAL_PACKAGES=0", "HOPAXIS_PROFILE=full")
	if args[0] == "controller" {
		cmd.Env = append(cmd.Env, "HOPAXIS_ADMIN_PASSWORD="+pw)
	}
	must(cmd.Start())
	return cmd
}

func stop(c *exec.Cmd) {
	if c != nil {
		_ = c.Process.Signal(os.Interrupt)
		timer := time.AfterFunc(6*time.Second, func() { _ = c.Process.Kill() })
		_ = c.Wait()
		timer.Stop()
	}
}

func call(path string, data any, res any) {
	body, err := json.Marshal(data)
	must(err)
	method := "POST"
	if data == nil {
		body = nil
		method = "GET"
	}
	req, err := http.NewRequest(method, ctl+"/api/v2/"+path, bytes.NewReader(body))
	must(err)
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := web.Do(req)
	must(err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	must(err)
	if resp.StatusCode != 200 {
		panic(fmt.Sprintf("%s %s %d", method, path, resp.StatusCode))
	}
	if res != nil {
		must(json.Unmarshal(b, res))
	}
}

func startCtl() *exec.Cmd {
	c := launch("controller", "--listen", "127.0.0.1:19800", "--data", "/tmp/controller")
	wait("controller listener", 9, func() bool {
		conn, e := net.DialTimeout("tcp4", "127.0.0.1:19800", time.Second)
		if e != nil {
			return false
		}
		conn.Close()
		return true
	})
	ca, err := os.ReadFile("/tmp/controller/controller-ca.pem")
	must(err)
	roots := x509.NewCertPool()
	check(roots.AppendCertsFromPEM(ca), "bad ca")
	jar, err := cookiejar.New(nil)
	must(err)
	web = &http.Client{Timeout: 6 * time.Second, Jar: jar, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}}}
	call("login", M{"password": pw}, nil)
	return c
}

func state() (out spec.State) {
	call("state", nil, &out)
	return out
}

func commit(c spec.Catalog) {
	var p spec.Preview
	call("plans", M{"catalog": c, "revision": state().Revision}, &p)
	var res struct{ Job spec.Job }
	call("plans/"+p.ID+"/apply", M{}, &res)
	wait("job commit", 24, func() bool {
		v := state()
		for _, j := range v.Jobs {
			if j.ID == res.Job.ID && j.Status == "failed" {
				panic(j.Error)
			}
		}
		return v.Revision == res.Job.Revision
	})
}

func dnsServer() {
	l, err := net.ListenPacket("udp4", "127.0.0.1:53")
	must(err)
	go func() {
		var buf [2048]byte
		for {
			n, a, e := l.ReadFrom(buf[:])
			if e != nil {
				return
			}
			var msg dnsmessage.Message
			if msg.Unpack(buf[:n]) != nil || len(msg.Questions) != 1 {
				continue
			}
			q := msg.Questions[0]
			step := int(phase.Load())
			msg.Response = true
			msg.RecursionAvailable = true
			msg.Authoritative = true
			if q.Name.String() != "edge.ix.test." {
				msg.RCode = dnsmessage.RCodeNameError
			} else {
				hits[step].Add(1)
				if step == 2 || step == 1 && q.Type == dnsmessage.TypeAAAA {
					msg.RCode = dnsmessage.RCodeServerFailure
				} else {
					for _, num := range []byte{31, 32} {
						rr := dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: q.Name, Type: q.Type, Class: dnsmessage.ClassINET, TTL: 15}}
						if q.Type == dnsmessage.TypeA {
							rr.Body = &dnsmessage.AResource{A: [4]byte{192, 0, 2, num + 20*byte(step)}}
						} else if q.Type == dnsmessage.TypeAAAA {
							rr.Body = &dnsmessage.AAAAResource{AAAA: [16]byte{0x20, 1, 0xd, 0xb8, 15: num}}
						} else {
							continue
						}
						msg.Answers = append(msg.Answers, rr)
					}
				}
			}
			b, e := msg.Pack()
			if e == nil {
				l.WriteTo(b, a)
			}
		}
	}()
}

func echo() {
	tcp, err := net.Listen("tcp4", "127.0.0.1:23510")
	must(err)
	udp, err := net.ListenPacket("udp4", "127.0.0.1:23510")
	must(err)
	go func() {
		for {
			c, e := tcp.Accept()
			if e != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	go func() {
		b := make([]byte, 128)
		for {
			n, p, e := udp.ReadFrom(b)
			if e != nil {
				return
			}
			udp.WriteTo(b[:n], p)
		}
	}()
}

func register(n spec.Node) *exec.Cmd {
	var grant struct {
		Token string `json:"token"`
		FP    string `json:"fingerprint"`
	}
	call("nodes/"+n.ID+"/enroll", M{}, &grant)
	file := "/tmp/" + n.ID + ".token"
	must(os.WriteFile(file, []byte(grant.Token), 0600))
	return launch("node", "--data", "/tmp/"+n.ID, "--controller", ctl, "--fingerprint", grant.FP, "--id", n.ID, "--token-file", file)
}

func waitNodes(count int) {
	wait(fmt.Sprintf("%d registered nodes", count), 24, func() bool {
		v := state()
		return len(v.Nodes) == count && !slices.ContainsFunc(v.Nodes, func(n spec.NodeStatus) bool {
			return !n.Online || !slices.Contains(n.Drivers, spec.IXFeature)
		})
	})
}

func verifyPort(port, network string) bool {
	c, e := net.DialTimeout(network, "127.0.0.1:"+port, time.Second)
	if e != nil {
		return false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(1200 * time.Millisecond))
	tx := rand.Text()
	if _, e = c.Write([]byte(tx)); e != nil {
		return false
	}
	b := make([]byte, len(tx))
	_, e = io.ReadFull(c, b)
	return e == nil && string(b) == tx
}

func verify() bool {
	for _, p := range []string{"19100", "19101"} {
		if !verifyPort(p, "tcp4") || !verifyPort(p, "udp4") {
			return false
		}
	}
	return true
}

func main() {
	check(os.Getenv("HOPAXIS_IX_ISOLATED") == "1" && os.Getuid() != 0, "use the isolated test launcher")
	if len(os.Args) == 2 && os.Args[1] == "--rotation" {
		rotation()
		return
	}
	check(len(os.Args) == 1, "unexpected test option")
	dnsServer()
	echo()
	c := startCtl()
	defer func() { stop(c) }()
	cat := spec.Catalog{Nodes: []spec.Node{
		{ID: "front", Address: "edge.ix.test", Bind: "127.0.0.1", Pool: "19100-19101"},
		{ID: "ix4", Address: "127.0.0.1", Bind: "127.0.0.1", Pool: "24200-24220"},
		{ID: "ix6", Address: "::1", Bind: "::1", Pool: "24300-24320"},
	}}
	commit(cat)
	for _, n := range cat.Nodes {
		defer stop(register(n))
	}
	waitNodes(len(cat.Nodes))
	for _, name := range []string{"ix4", "ix6"} {
		cat.Templates = append(cat.Templates, spec.Template{ID: "tpl" + name, Driver: "native", Protocol: "both", Paths: []spec.Path{{Entry: "front", Hops: []string{name}}}, Allow: []string{"127.0.0.1"}})
	}
	commit(cat)
	type entry struct {
		To            string `json:"to"`
		DNS, Observed []string
		Cached        bool
	}
	get := func() []entry {
		var res struct{ Items []entry }
		call("ix-sources?node=front", nil, &res)
		return res.Items
	}
	wait("two A, two AAAA and independently observed IPv4 and IPv6", 45, func() bool {
		items := get()
		if len(items) != 2 {
			return false
		}
		for _, v := range items {
			if len(v.DNS) != 2 || len(v.Observed) != 1 {
				return false
			}
		}
		return true
	})
	fmt.Println("First records", get())
	for i, name := range []string{"ix4", "ix6"} {
		cat.Services = append(cat.Services, spec.Service{ID: "svc" + name, Port: 19100 + i, TemplateID: "tpl" + name, Target: "127.0.0.1:23510"})
	}
	commit(cat)
	wait("two TCP and two UDP paths", 12, verify)
	matches := func(plan spec.Plan, last bool) bool {
		if len(plan.Listeners) != 4 {
			return false
		}
		v4 := []string{"127.0.0.1/32", "192.0.2.31/32", "192.0.2.32/32"}
		if last {
			v4 = []string{"127.0.0.1/32", "192.0.2.51/32", "192.0.2.52/32"}
		}
		seen := map[int]bool{}
		for _, l := range plan.Listeners {
			if seen[l.Port] {
				return false
			}
			seen[l.Port] = true
			switch l.NodeID {
			case "ix4":
				if l.Port != 24200 || !slices.Equal(l.Allow, v4) {
					return false
				}
			case "ix6":
				if l.Port != 24300 || !slices.Equal(l.Allow, []string{"2001:db8::1f/128", "2001:db8::20/128", "::1/128"}) {
					return false
				}
			case "front":
				if (l.Port != 19100 && l.Port != 19101) || !slices.Equal(l.Allow, []string{"127.0.0.1/32"}) {
					return false
				}
			default:
				return false
			}
		}
		return true
	}
	check(matches(state().Plan, false), "unexpected initial ACL or port")
	rev := state().Revision
	phase.Store(1)
	wait("actual one-minute refresh A rotated while AAAA failed", 88, func() bool {
		if hits[1].Load() < 2 {
			return false
		}
		v := state()
		if v.Revision <= rev {
			return false
		}
		return matches(v.Plan, true)
	})
	check(state().Revision == rev+1, "one answer produced multiple versions")
	wait("echo after rotation", 6, verify)
	phase.Store(2)
	stop(c)
	c = nil
	check(verify(), "forwarding while offline")
	fmt.Println("PASS controller down and forwarding intact")
	c = startCtl()
	wait("controller reload with all DNS failed", 30, func() bool {
		v := get()
		return hits[2].Load() >= 2 && len(v) == 2 && v[0].Cached && v[1].Cached
	})
	fmt.Println("Fallback records", get(), "DNS calls", hits[0].Load(), hits[1].Load(), hits[2].Load())
	check(matches(state().Plan, true), "last good ACLs were not preserved")
	wait("business after restart", 10, verify)
}
