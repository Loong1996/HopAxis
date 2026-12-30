package driver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A TCP-only branch cannot assume UDP connectivity. Confirm the configured
// exit across the entire fixed path, before assigning a client to its child.
// A separate message label distinguishes the check from UDP reachability.
const tcpRouteLabel = "\x00HAX-TCP\x01"

func (w *worker) routeTCPClient(c *net.TCPConn) net.Conn {
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	defer c.SetDeadline(time.Time{})
	r := bufio.NewReaderSize(c, 256)
	for i := range len(tcpRouteLabel) {
		b, e := r.Peek(i + 1)
		if e != nil {
			return nil
		}
		if b[i] != tcpRouteLabel[i] {
			return &bufferedClient{c, r}
		}
	}
	var packet [len(tcpRouteLabel) + 1 + 16 + sha256.Size]byte
	if _, e := io.ReadFull(r, packet[:]); e != nil {
		return nil
	}
	body := packet[:len(packet)-sha256.Size]
	key := w.cfg.FXP.Key
	if body[len(tcpRouteLabel)] != 0 || !hmac.Equal(packet[len(body):], routeMAC(key, body)) || w.child == nil || !w.child.alive() {
		return nil
	}
	body[len(tcpRouteLabel)] = 1
	copy(packet[len(body):], routeMAC(key, body))
	_, _ = c.Write(packet[:])
	return nil
}
func (t *routeTest) checkFXP(ctx context.Context, d *net.Dialer, link *spec.FXPLink) (time.Duration, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return 0, e
	}
	if time.Since(t.last) < 250*time.Millisecond {
		return t.duration, t.err
	}
	start := time.Now()
	t.err = checkTCPExit(ctx, d, link)
	t.last = time.Now()
	t.duration = t.last.Sub(start)
	return t.duration, t.err
}
func checkTCPExit(ctx context.Context, d *net.Dialer, link *spec.FXPLink) error {
	conn, e := d.DialContext(ctx, "tcp", link.Endpoint)
	if e != nil {
		return e
	}
	defer conn.Close()
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(time.Second)
	}
	if e = conn.SetDeadline(deadline); e != nil {
		return e
	}
	var b [len(tcpRouteLabel) + 1 + 16 + sha256.Size]byte
	copy(b[:], tcpRouteLabel)
	msg := b[:len(b)-sha256.Size]
	rand.Read(msg[len(tcpRouteLabel)+1:])
	copy(b[len(msg):], routeMAC(link.Key, msg))
	if _, e := conn.Write(b[:]); e != nil {
		return e
	}
	var answer [len(b)]byte
	if _, e = io.ReadFull(conn, answer[:]); e != nil {
		return e
	}
	msg[len(tcpRouteLabel)] = 1
	if !bytes.Equal(answer[:len(msg)], msg) || !hmac.Equal(answer[len(msg):], routeMAC(link.Key, msg)) {
		return errors.New("FXP TCP path confirmation failed")
	}
	return nil
}
