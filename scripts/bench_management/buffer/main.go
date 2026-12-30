// Command buffer is confined to a generated management-test network.
// Accept a single named fixture Node and its own Controller, whose addresses
// must both be private. Observe only encrypted byte counts and timestamps.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

type phase struct {
	Action string `json:"action"`
	ID     uint64 `json:"id"`
	Delay  int    `json:"delay"`
}
type link struct {
	id                 uint64
	front, server      net.Conn
	up, down, at, back atomic.Int64
	buffered           atomic.Bool
}

var mode atomic.Pointer[phase]
var sequence, rejected atomic.Uint64
var mu sync.Mutex
var active = map[uint64]*link{}
var target, endpoint string
var client net.IP

func (x *link) close() {
	x.front.Close()
	x.server.Close()
}
func (x *link) relay(to net.Conn, from io.Reader, download bool) {
	defer x.close()
	b := make([]byte, 16<<10)
	for {
		n, e := from.Read(b)
		if e != nil {
			return
		}
		now := time.Now().UnixMilli()
		if download {
			x.down.Add(int64(n))
			x.back.Store(now)
		} else {
			x.up.Add(int64(n))
			x.at.Store(now)
		}
		stage := mode.Load()
		if stage.Action == "hold" && stage.ID == x.id && download {
			x.buffered.Store(true)
			start := time.Now()
			for mode.Load().Action == "hold" && time.Since(start) < 55*time.Second {
				time.Sleep(30 * time.Millisecond)
			}
			x.buffered.Store(false)
		}
		if stage.Action == "delay" {
			time.Sleep(time.Duration(min(250, max(0, stage.Delay))) * time.Millisecond)
		}
		if _, e = to.Write(b[:n]); e != nil {
			return
		}
	}
}
func accept(front net.Conn) {
	defer front.Close()
	if !front.RemoteAddr().(*net.TCPAddr).IP.Equal(client) {
		return
	}
	front.SetReadDeadline(time.Now().Add(4 * time.Second))
	input := bufio.NewReader(io.LimitReader(front, 1<<12))
	req, e := http.ReadRequest(input)
	if e != nil || req.Method != "CONNECT" || req.Host != target || req.RequestURI != target || req.ContentLength != 0 || mode.Load().Action == "cut" || input.Buffered() != 0 {
		rejected.Add(1)
		return
	}
	front.SetReadDeadline(time.Time{})
	server, e := net.DialTimeout("tcp4", endpoint, 3*time.Second)
	if e != nil {
		return
	}
	defer server.Close()
	mu.Lock()
	if len(active) >= 12 {
		mu.Unlock()
		return
	}
	x := &link{id: sequence.Add(1), front: front, server: server}
	active[x.id] = x
	mu.Unlock()
	defer func() { mu.Lock(); delete(active, x.id); mu.Unlock() }()
	if _, e = io.WriteString(front, "HTTP/1.1 200 Connection Established\r\n\r\n"); e != nil {
		return
	}
	go x.relay(server, front, false)
	x.relay(front, server, true)
}

func inspect() {
	for {
		if raw, e := os.ReadFile("/tmp/gate"); e == nil {
			var p phase
			if json.Unmarshal(raw, &p) == nil && slices.Contains([]string{"pass", "cut", "delay", "hold", "close"}, p.Action) {
				mode.Store(&p)
			}
		}
		policy := mode.Load()
		state := map[string]any{"mode": policy.Action, "rejected": rejected.Load(), "created": sequence.Load()}
		var all []map[string]any
		mu.Lock()
		for _, x := range active {
			if policy.Action == "cut" || policy.Action == "close" && policy.ID == x.id {
				x.close()
			}
			all = append(all, map[string]any{"id": x.id, "tx": x.up.Load(), "rx": x.down.Load(), "last_tx": x.at.Load(), "last_rx": x.back.Load(), "held": x.buffered.Load()})
		}
		mu.Unlock()
		state["links"] = all
		state["at"] = time.Now().UnixMilli()
		data, _ := json.Marshal(state)
		if os.WriteFile("/tmp/links.new", data, 0600) == nil {
			_ = os.Rename("/tmp/links.new", "/tmp/links")
		}
		time.Sleep(120 * time.Millisecond)
	}
}
func main() {
	if len(os.Args) != 2 || !regexp.MustCompile("^hx-m-[a-f0-9]{12}$").MatchString(os.Args[1]) {
		panic("requires a generated internal fixture")
	}
	prefix := os.Args[1]
	target = prefix + "-cp:9443"
	resolve := func(name string) net.IP {
		addrs, e := net.LookupIP(name)
		if e != nil || len(addrs) != 1 || !addrs[0].IsPrivate() || addrs[0].To4() == nil {
			panic("missing private IPv4 address")
		}
		return addrs[0].To4()
	}
	endpoint = net.JoinHostPort(resolve(prefix+"-cp").String(), "9443")
	client = resolve(prefix + "-edge")
	addr := resolve(prefix + "-buffer")
	mode.Store(&phase{Action: "pass"})
	l, e := net.Listen("tcp4", net.JoinHostPort(addr.String(), "3128"))
	if e != nil {
		panic(e)
	}
	defer l.Close()
	go inspect()
	fmt.Println("ready")
	for {
		front, e := l.Accept()
		if e != nil {
			return
		}
		go accept(front)
	}
}
