package driver

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"
)

const (
	maxMbps     = 1_000_000
	maxDatagram = 65535
	streamChunk = 32 << 10
)

type ceilings struct{ up, down *rate.Limiter }

func makeCeilings(up, down int) ceilings {
	return ceilings{bucket(up), bucket(down)}
}

func bucket(mbps int) *rate.Limiter {
	if mbps == 0 {
		return nil
	}
	// Always admit one complete UDP datagram. Start nearly empty, then
	// accumulate at most 10 ms of credit or a single large packet.
	bps := int64(mbps) * 125000
	burst := max(maxDatagram, int(bps/100))
	lim := rate.NewLimiter(rate.Limit(bps), burst)
	lim.AllowN(time.Now(), burst-min(burst, int(bps/100)))
	return lim
}

type lane struct {
	listener, node *rate.Limiter
	count          *atomic.Uint64
}

func (l lane) wait(ctx context.Context, n int) error {
	// Wait on the narrow rule first so one limited listener doesn't
	// reserve the entire host's future capacity while waiting on itself.
	if l.listener != nil {
		if err := l.listener.WaitN(ctx, n); err != nil {
			return err
		}
	}
	if l.node != nil {
		return l.node.WaitN(ctx, n)
	}
	return nil
}

func (l lane) packet(n int) bool {
	now := time.Now()
	return (l.listener == nil || l.listener.AllowN(now, n)) && (l.node == nil || l.node.AllowN(now, n))
}

func (l lane) add(n int) {
	if l.count != nil {
		l.count.Add(uint64(n))
	}
}

type flow struct{ up, down lane }

func newFlow(node ceilings, up, down int, c *counter) flow {
	f := flow{up: lane{listener: bucket(up), node: node.up}, down: lane{listener: bucket(down), node: node.down}}
	if c != nil {
		f.up.count = &c.rx
		f.down.count = &c.tx
	}
	return f
}

type streamWriter struct {
	ctx  context.Context
	dst  net.Conn
	lane lane
}

// Buffered copies are only needed for metering or shaping. Restrict the
// read size as well as the write size for steady progress on slow links.
func (w streamWriter) Write(b []byte) (int, error) {
	if err := w.lane.wait(w.ctx, len(b)); err != nil {
		return 0, err
	}
	n, err := w.dst.Write(b)
	w.lane.add(n)
	return n, err
}

var streamBuffers = sync.Pool{New: func() any { return new([streamChunk]byte) }}

func copyStream(ctx context.Context, dst, src net.Conn, l lane) error {
	if l.node == nil && l.listener == nil && l.count == nil {
		_, err := io.Copy(dst, src)
		return err
	}
	size := streamChunk
	for _, limit := range []*rate.Limiter{l.listener, l.node} {
		if limit != nil {
			size = min(size, int(limit.Limit()/64))
		}
	}
	buf := streamBuffers.Get().(*[streamChunk]byte)
	defer streamBuffers.Put(buf)
	_, err := io.CopyBuffer(streamWriter{ctx, dst, l}, struct{ io.Reader }{src}, buf[:size])
	return err
}

func pipeTCP(parent context.Context, client, server net.Conn, f flow) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	closeBoth := func() { client.Close(); server.Close() }
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	var wg sync.WaitGroup
	run := func(dst, src net.Conn, l lane) {
		if err := copyStream(ctx, dst, src, l); err != nil && !errors.Is(err, net.ErrClosed) {
			cancel()
			return
		}
		if half, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = half.CloseWrite()
		}
		// A peer can still reply after receiving EOF. Bound the time a
		// completely abandoned half-closed stream can block retirement.
		_ = dst.SetReadDeadline(time.Now().Add(5 * time.Minute))
	}
	wg.Go(func() { run(server, client, f.up) })
	run(client, server, f.down)
	wg.Wait()
}
