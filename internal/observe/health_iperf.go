package observe

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// One fixed-source TCP upload to a private, one-off iperf3 receiver. No
// arbitrary backend, route, shell, listen address or client-controlled tool
// option is accepted. The public-facing listener remains owned by Go; the
// receiver never opens the public port, including during shutdown or crash.
func init() { healthMethods["iperf3"] = runIperf }
func runIperf(ctx context.Context, run healthRun) spec.HealthResult {
	task, p := run.task, run.task.Iperf
	if p == nil || p.Validate() != nil || !run.local.Iperf || !slices.Contains(run.local.Policy.Iperf, *p) || task.Binding != nil || task.Expected != 0 || task.Family != 0 || task.Endpoint != (spec.HealthEndpoint{}) || task.TimeoutMS != p.Seconds*1000 ||
		!healthLocal(p.Address) || healthDenied(task, p.Client) {
		return healthUnavailable("authorization")
	}
	for _, l := range run.assignment.Listeners {
		if l.Port == p.Port {
			return healthFailure("conflict")
		}
	}
	bin := healthIperfBinary()
	if bin == "" {
		return healthUnavailable("unsupported")
	}
	ln, err := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(netip.AddrPortFrom(netip.MustParseAddr(p.Address), uint16(p.Port))))
	if err != nil {
		return healthFailure("conflict")
	}
	defer ln.Close()
	if run.progress != nil {
		run.progress(spec.HealthResult{State: "running", Code: "listening"})
	}
	return iperfSession(ctx, ln, *p, bin, runTraceCommand, run.progress)
}

type iperfProfile struct {
	TCP      bool   `json:"tcp"`
	Omit     int    `json:"omit"`
	Seconds  int    `json:"time"`
	Bytes    int64  `json:"num"`
	Blocks   int    `json:"blockcount"`
	Parallel int    `json:"parallel"`
	Length   int    `json:"len"`
	Rate     int64  `json:"bandwidth"`
	Pacing   int    `json:"pacing_timer"`
	Version  string `json:"client_version"`
}

func iperfParameters(raw []byte, p spec.HealthIperf) (iperfProfile, bool) {
	// Re-encode only the supported profile. Even duplicate keys, oversized
	// integers or unsupported flags cannot reach the receiver unchanged.
	if len(raw) > 2048 {
		return iperfProfile{}, false
	}
	// Exact JSON names only. The standard struct decoder also accepts
	// case-insensitive aliases and duplicate keys, which are ambiguous here.
	fields := json.NewDecoder(bytes.NewReader(raw))
	if first, err := fields.Token(); err != nil || first != json.Delim('{') {
		return iperfProfile{}, false
	}
	seen := map[string]bool{}
	for fields.More() {
		token, err := fields.Token()
		name, ok := token.(string)
		if err != nil || !ok || seen[name] || name != strings.ToLower(name) {
			return iperfProfile{}, false
		}
		seen[name] = true
		var value json.RawMessage
		if fields.Decode(&value) != nil || string(value) == "null" {
			return iperfProfile{}, false
		}
	}
	var v iperfProfile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&v) != nil || dec.Decode(new(any)) != io.EOF || !v.TCP || v.Parallel != 1 || v.Omit != 0 || v.Seconds < 1 || v.Seconds > 5 || v.Bytes != 0 || v.Blocks != 0 ||
		v.Length < 1024 || v.Length > 128<<10 || v.Rate < 1000 || v.Rate > int64(p.Mbps)*1000000 || int64(v.Seconds)*v.Rate/8+int64(v.Length) > int64(p.MiB)<<20 {
		return iperfProfile{}, false
	}
	v.Pacing = 1000
	v.Version = "3.12"
	return v, true
}
func iperfAccept(ctx context.Context, ln *net.TCPListener, client netip.Addr) (*net.TCPConn, error) {
	for range 24 {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		conn, e := ln.AcceptTCP()
		if e != nil {
			return nil, e
		}
		if conn.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap() == client {
			return conn, nil
		}
		conn.Close()
	}
	return nil, spec.ErrHealthPermit
}

const iperfCookieSize = 37

func iperfHandshake(c net.Conn, p spec.HealthIperf) ([iperfCookieSize]byte, iperfProfile, bool) {
	var cookie [iperfCookieSize]byte
	var bad iperfProfile
	if _, e := io.ReadFull(c, cookie[:]); e != nil || cookie[iperfCookieSize-1] != 0 {
		return cookie, bad, false
	}
	for _, x := range cookie[:iperfCookieSize-1] {
		if x < 33 || x > 126 {
			return cookie, bad, false
		}
	}
	if _, e := c.Write([]byte{9}); e != nil {
		return cookie, bad, false
	}
	var size uint32
	if binary.Read(c, binary.BigEndian, &size) != nil || size > 2048 || size < 2 {
		return cookie, bad, false
	}
	raw := make([]byte, size)
	if _, e := io.ReadFull(c, raw); e != nil {
		return cookie, bad, false
	}
	params, ok := iperfParameters(raw, p)
	return cookie, params, ok
}
func iperfControl(backend net.Conn, cookie [iperfCookieSize]byte, profile iperfProfile) bool {
	if _, e := backend.Write(cookie[:]); e != nil {
		return false
	}
	var ack [1]byte
	if _, err := io.ReadFull(backend, ack[:]); err != nil || ack[0] != 9 {
		return false
	}
	raw, e := json.Marshal(profile)
	if e != nil || binary.Write(backend, binary.BigEndian, uint32(len(raw))) != nil {
		return false
	}
	_, e = backend.Write(raw)
	return e == nil
}

type iperfCapture struct {
	buffer   bytes.Buffer
	overflow bool
}

func (b *iperfCapture) Write(raw []byte) (int, error) {
	if len(raw)+b.buffer.Len() > 64<<10 {
		b.overflow = true
		return 0, io.ErrShortBuffer
	}
	return b.buffer.Write(raw)
}
func (b *iperfCapture) result(p spec.HealthIperf) spec.HealthResult {
	var parsed struct {
		End struct {
			Received struct {
				Bytes   int64   `json:"bytes"`
				Seconds float64 `json:"seconds"`
			} `json:"sum_received"`
		} `json:"end"`
		Error string `json:"error"`
	}
	if b.overflow || json.Unmarshal(b.buffer.Bytes(), &parsed) != nil || parsed.Error != "" {
		return healthFailure("process")
	}
	got := parsed.End.Received
	if got.Bytes <= 0 || got.Seconds <= 0 || got.Seconds > float64(p.Seconds) || got.Bytes > int64(p.MiB)<<20 {
		return healthFailure("budget")
	}
	return spec.HealthResult{State: "ok", Code: "reachable", Bytes: got.Bytes, DurationMS: max(1, int64(got.Seconds*1000))}
}

// Pace the one data stream before it enters iperf3. Treat the byte cap as
// a hard ceiling, independent of the rate advertised by the client.
func iperfData(ctx context.Context, out io.Writer, in io.Reader, p spec.HealthIperf) error {
	amount := int64(0)
	start := time.Now()
	var buf [16384]byte
	for {
		n, e := in.Read(buf[:])
		if n > 0 {
			amount += int64(n)
			if amount > int64(p.MiB)<<20 {
				return spec.ErrHealthPermit
			}
			due := start.Add(time.Duration(amount) * 8 * time.Second / (time.Duration(p.Mbps) * 1000000))
			if delay := time.Until(due); delay > 0 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(delay):
				}
			}
			if _, err := out.Write(buf[:n]); err != nil {
				return err
			}
		}
		if e != nil {
			return e
		}
	}
}
func iperfSession(ctx context.Context, ln *net.TCPListener, p spec.HealthIperf, bin string, start func(*exec.Cmd) error, progress func(spec.HealthResult)) spec.HealthResult {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { cancel(); ln.Close(); wg.Wait() }()
	context.AfterFunc(ctx, func() { ln.Close() })
	own := func(conn net.Conn) {
		context.AfterFunc(ctx, func() { conn.Close() })
		if until, ok := ctx.Deadline(); ok {
			conn.SetDeadline(until)
		}
	}
	peer := netip.MustParseAddr(p.Client)
	blocked := func() spec.HealthResult {
		if ctx.Err() != nil {
			return healthNetworkError(ctx, ctx.Err())
		}
		return healthUnavailable("authorization")
	}
	external, e := iperfAccept(ctx, ln, peer)
	if e != nil {
		return blocked()
	}
	own(external)
	external.SetDeadline(time.Now().Add(4 * time.Second))
	cookie, profile, ok := iperfHandshake(external, p)
	if !ok {
		return blocked()
	}
	// Allocate a loopback-only backend after the approved client connects.
	// The public port stays bound to the gate for this entire session.
	temp, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return healthFailure("conflict")
	}
	local := temp.Addr().String()
	_, port, _ := net.SplitHostPort(local)
	temp.Close()
	child, stop := context.WithTimeout(ctx, time.Duration(profile.Seconds+8)*time.Second)
	defer stop()
	cmd := exec.CommandContext(child, bin, "-s", "-1", "-4", "-B", "127.0.0.1", "-p", port, "-J", "--server-bitrate-limit", strconv.Itoa(p.Mbps)+"M")
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/usr/sbin", "LC_ALL=C", "HOME=/nonexistent"}
	cmd.WaitDelay = time.Second
	var capture iperfCapture
	cmd.Stdout = &capture
	done := make(chan error, 1)
	wg.Go(func() { done <- start(cmd) })
	var internal net.Conn
	for range 100 {
		select {
		case <-done:
			return healthFailure("process")
		case <-child.Done():
			return blocked()
		case <-time.After(10 * time.Millisecond):
		}
		internal, e = (&net.Dialer{}).DialContext(child, "tcp4", local)
		if e == nil {
			break
		}
	}
	if internal == nil {
		return healthFailure("process")
	}
	own(internal)
	internal.SetDeadline(time.Now().Add(3 * time.Second))
	if !iperfControl(internal, cookie, profile) {
		return healthFailure("process")
	}
	until, _ := child.Deadline()
	internal.SetDeadline(until)
	external.SetDeadline(until)
	downstream := make(chan struct{})
	wg.Go(func() { defer close(downstream); _, _ = io.Copy(external, io.LimitReader(internal, 32<<10)) })
	wg.Go(func() { _, _ = io.Copy(internal, io.LimitReader(external, 32<<10)) })
	ln.SetDeadline(minDeadline(until, time.Now().Add(4*time.Second)))
	data, e := iperfAccept(child, ln, peer)
	if e != nil {
		return blocked()
	}
	own(data)
	// No further connection (including the same source) may join.
	ln.Close()
	data.SetDeadline(minDeadline(until, time.Now().Add(3*time.Second)))
	var echo [iperfCookieSize]byte
	if _, e := io.ReadFull(data, echo[:]); e != nil || echo != cookie {
		return blocked()
	}
	data.SetDeadline(until)
	if progress != nil {
		progress(spec.HealthResult{State: "running", Code: "running"})
	}
	received, e := (&net.Dialer{}).DialContext(child, "tcp4", local)
	if e != nil {
		return healthFailure("process")
	}
	own(received)
	if _, e = received.Write(echo[:]); e != nil {
		return healthFailure("process")
	}
	limit := make(chan bool, 1)
	wg.Go(func() {
		if e := iperfData(child, received, data, p); errors.Is(e, spec.ErrHealthPermit) {
			limit <- true
		}
		received.Close()
	})
	select {
	case <-limit:
		return healthFailure("budget")
	case <-child.Done():
		return healthNetworkError(child, child.Err())
	case err := <-done:
		if err != nil {
			return healthFailure("process")
		}
		select {
		case <-downstream:
		case <-time.After(250 * time.Millisecond):
		}
		return capture.result(p)
	}
}
func minDeadline(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
