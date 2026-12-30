package observe

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestHealthIperfProfile(t *testing.T) {
	p := spec.HealthIperf{Address: "45.244.171.2", Client: "45.244.171.4", Port: 29080, Mbps: 6, MiB: 4, Seconds: 30}
	valid := `{"tcp":true,"omit":0,"time":2,"num":0,"blockcount":0,"parallel":1,"len":16384,"bandwidth":6000000,"pacing_timer":1000,"client_version":"3.20"}`
	params, ok := iperfParameters([]byte(valid), p)
	if !ok || params.Rate != 6000000 || params.Length != 16384 || params.Seconds != 2 {
		t.Fatal(params)
	}
	for _, issue := range []string{`"udp":true`, `"reverse":true`, `"bidirectional":true`, `"parallel":2`, `"bandwidth":6000001`, `"time":6`, `"time":0`, `"num":1`, `"blockcount":1`, `"omit":2`, `"len":-1`, `"len":900000`, `"extra_data":"secret"`, `"time":2`, `"TIME":2`, `"omit":null`} {
		if _, allowed := iperfParameters([]byte(valid[:len(valid)-1]+","+issue+"}"), p); allowed {
			t.Fatal("unsafe profile", issue)
		}
	}
	p.MiB = 1
	if _, ok := iperfParameters([]byte(valid), p); ok {
		t.Fatal("byte budget overrun")
	}
	var limited iperfCapture
	if _, err := io.Copy(&limited, io.LimitReader(bytes.NewReader(make([]byte, 70<<10)), 70<<10)); err == nil || !limited.overflow || limited.buffer.Len() > 64<<10 {
		t.Fatal("iperf output exceeded hard cap")
	}
	var raw iperfCapture
	raw.Write([]byte(`{"end":{"sum_received":{"bytes":1048577,"seconds":1}}}`))
	if raw.result(p).State == "ok" {
		t.Fatal("excessive receipt accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if e := iperfData(ctx, io.Discard, bytes.NewReader(make([]byte, 8192)), p); !errors.Is(e, context.Canceled) {
		t.Fatal("rate timer ignored cancellation", e)
	}
}

func TestHealthIperfSourceAndTimeout(t *testing.T) {
	ln, e := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	ln.SetDeadline(time.Now().Add(600 * time.Millisecond))
	closed := make(chan error, 1)
	go func() {
		c, e := iperfAccept(t.Context(), ln, netip.MustParseAddr("45.244.171.3"))
		if c != nil {
			c.Close()
		}
		closed <- e
	}()
	c, e := net.DialTimeout("tcp4", ln.Addr().String(), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	c.SetReadDeadline(time.Now().Add(time.Second))
	defer c.Close()
	if n, e := c.Read(make([]byte, 16)); n != 0 || e == nil {
		t.Fatal("unauthorized source received payload")
	}
	if e := <-closed; e == nil {
		t.Fatal("unauthorized source accepted")
	}
}
