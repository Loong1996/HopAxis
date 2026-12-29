package observe

import (
	"context"
	"errors"
	"io"
	"net"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/time/rate"
)

// Every edge has a distinct one-use grant. Relays authenticate with their
// downstream before allowing the upstream measurement clock to start.
func next(c spec.ProbeCommand) spec.ProbeCommand {
	return spec.ProbeCommand{Kind: c.Kind, Endpoint: c.Endpoint, Port: c.NextPort, Secret: c.NextSecret}
}

func relayTCP(ctx context.Context, c spec.ProbeCommand, l spec.Listener, ready func()) (*spec.Throughput, *spec.Throughput, error) {
	var outgoing net.Conn
	incoming, e := tcpHandshake(ctx, c, l, ready, func() error {
		var err error
		outgoing, err = tcpHandshake(ctx, next(c), l, nil, nil)
		return err
	})
	if outgoing != nil {
		defer outgoing.Close()
	}
	if e != nil {
		return nil, nil, e
	}
	defer incoming.Close()
	stop := context.AfterFunc(ctx, func() { incoming.Close(); outgoing.Close() })
	defer stop()
	// Regenerate the fixed test pattern locally. No arbitrary payload,
	// application stream or user-provided endpoint is proxied here.
	forward := func(dst, src net.Conn) (*spec.Throughput, error) {
		var chunk [32 << 10]byte
		start := time.Now()
		lim := rate.NewLimiter(12500000, len(chunk))
		for i := 0; i < tcpVolume; i += len(chunk) {
			if _, err := io.ReadFull(src, chunk[:]); err != nil {
				return nil, err
			}
			if chunk != [32 << 10]byte{} {
				return nil, errors.New("收到非测速数据，已停止")
			}
			if err := lim.WaitN(ctx, len(chunk)); err != nil {
				return nil, err
			}
			if _, err := dst.Write(chunk[:]); err != nil {
				return nil, err
			}
		}
		return result(tcpVolume, time.Since(start)), nil
	}
	up, e := forward(outgoing, incoming)
	if e != nil {
		return nil, nil, e
	}
	down, e := forward(incoming, outgoing)
	return up, down, e
}

func relayUDP(ctx context.Context, c spec.ProbeCommand, l spec.Listener, ready func()) (*spec.Throughput, *spec.Throughput, error) {
	var outgoing *datagrams
	incoming, e := udpHandshake(ctx, c, l, ready, func() error {
		var err error
		outgoing, err = udpHandshake(ctx, next(c), l, nil, nil)
		return err
	})
	if outgoing != nil {
		defer outgoing.conn.Close()
	}
	if e != nil {
		return nil, nil, e
	}
	defer incoming.conn.Close()
	stop := context.AfterFunc(ctx, func() { incoming.conn.Close(); outgoing.conn.Close() })
	defer stop()
	up, e := incoming.transfer('u', outgoing)
	if e != nil {
		return nil, nil, e
	}
	down, e := outgoing.transfer('d', incoming)
	return up, down, e
}
