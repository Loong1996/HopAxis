package observe

import (
	"context"
	"errors"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/sys/unix"
	"math"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestResourceSamples(t *testing.T) {
	var s Sampler
	if s.cpu("cpu 11 5 3 100 0 0 0 0 20 1") != nil {
		t.Fatal("baseline reported")
	}
	if x := s.cpu("cpu 21 5 3 130 0 0 0 0 20 2"); x == nil || *x != 25 {
		t.Fatal(x)
	}
	if s.cpu("cpu 1 1 1 1 1 1") != nil {
		t.Fatal("counter reset")
	}
	total, p := memory("MemTotal: 100 kB\nMemAvailable: 50 kB")
	if p == nil || *p != 50 || total != 102400 {
		t.Fatal(p, total)
	}
	if _, p := memory("MemTotal: 10 kB"); p != nil {
		t.Fatal("missing available")
	}
	if v := field("UDP6: inuse 8", "UDP6", "inuse"); v == nil || *v != 8 {
		t.Fatal(v)
	}
	if v := established("Tcp: Open CurrEstab\nTcp: 105 4"); v == nil || *v != 4 {
		t.Fatal(v)
	}
	dir := t.TempDir()
	v := s.Read(dir)
	if v.Disk == nil || v.DiskBytes == 0 || v != s.Read(dir) {
		t.Fatal(v)
	}
	if _, e := os.Stat("/proc/stat"); e == nil {
		s.last = nil
		if y := s.Read(dir); y.Memory == nil || !y.HasLoad || y.TCP == nil || y.UDP == nil {
			t.Fatalf("bad live Linux stats %+v", y)
		}
	}
}
func TestProbeRestricted(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	l := []spec.Listener{{ID: "id", NodeID: "A", Target: ln.Addr().String(), Protocol: "both"}}
	var r spec.ProbeResult
	save := func(x spec.ProbeResult) { r = x }
	c := spec.ProbeCommand{ID: "test", ListenerID: "id", Endpoint: "example.invalid:9", Kind: "tcp"}
	Run(ctx, c, "A", l, save)
	if r.Status != "failed" || r.Attempts != 0 {
		t.Fatal(r)
	}
	c.Endpoint = l[0].Target
	Run(ctx, c, "A", l, save)
	if r.Status != "done" || r.Received != 3 || r.Average < r.Min || r.Average > r.Max {
		t.Fatal(r)
	}
	l[0].Protocol = "udp"
	Run(ctx, c, "A", l, save)
	if r.Status != "failed" || r.Attempts != 0 {
		t.Fatal(r)
	}
}
func TestLocalPing(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	err := ping(ctx, "127.0.0.1")
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPROTONOSUPPORT) || errors.Is(err, unix.EAFNOSUPPORT) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
}
func TestBandwidthLoopback(t *testing.T) {
	for _, mode := range []string{"tcp-rate", "udp-rate"} {
		t.Run(mode, func(t *testing.T) {
			var port int
			if mode == "tcp-rate" {
				ln, e := net.Listen("tcp4", "127.0.0.1:0")
				if e != nil {
					t.Fatal(e)
				}
				port = ln.Addr().(*net.TCPAddr).Port
				ln.Close()
			} else {
				ln, e := net.ListenPacket("udp4", "127.0.0.1:0")
				if e != nil {
					t.Fatal(e)
				}
				port = ln.LocalAddr().(*net.UDPAddr).Port
				ln.Close()
			}
			t.Setenv("HOPAXIS_OBSERVE_PORT", strconv.Itoa(port))
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			token := strings.Repeat("test", 10)
			srv := spec.ProbeCommand{Kind: mode, ID: "receiver", Port: port, Receive: true, Peer: "127.0.0.1", ListenerID: "x", Secret: token}
			ln := spec.Listener{NodeID: "IX", Role: "transit", ID: "x", Bind: "127.0.0.1", Allow: []string{"127.0.0.1/32"}}
			denied := srv
			denied.Peer = "127.0.0.2"
			if _, e := match(denied, "IX", []spec.Listener{ln}); e == nil {
				t.Fatal("missing source check")
			}
			replies := make(chan spec.ProbeResult, 3)
			go Run(ctx, srv, "IX", []spec.Listener{ln}, func(r spec.ProbeResult) { replies <- r })
			if r := <-replies; r.Status != "ready" {
				t.Fatal(r)
			}
			req := spec.ProbeCommand{Kind: mode, ID: "sender", Port: port, Endpoint: "127.0.0.1:20001", ListenerID: "a", Secret: token}
			var client spec.ProbeResult
			Run(ctx, req, "A", []spec.Listener{{NodeID: "A", ID: "a", Target: req.Endpoint}}, func(r spec.ProbeResult) { client = r })
			server := <-replies
			if client.Status != "done" || server.Status != "done" || client.Download == nil || server.Upload == nil {
				t.Fatal(client, server)
			}
			for _, v := range []*spec.Throughput{client.Download, server.Upload} {
				if v.Bytes <= 0 || v.Mbps <= 0 || math.IsNaN(v.Loss) || v.Loss >= 100 || v.Jitter < 0 {
					t.Fatal(v)
				}
				t.Logf("%s %.1f Mbps loss %.2f%% jitter %.2f ms", mode, v.Mbps, v.Loss, v.Jitter)
			}
		})
	}
}
