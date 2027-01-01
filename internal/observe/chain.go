package observe

import (
	"context"
	"net"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Every edge has a distinct one-use grant. Relays authenticate with their
// downstream before allowing the upstream measurement clock to start.
func next(c spec.ProbeCommand) spec.ProbeCommand {
	return spec.ProbeCommand{DialIP: c.DialIP, DialFamily: c.DialFamily, Kind: c.Kind, Endpoint: c.Endpoint, Port: c.NextPort, Secret: c.NextSecret}
}

func relayTCP(ctx context.Context, c spec.ProbeCommand, l spec.Listener, ready func(), meter *speedMeter) (*spec.Throughput, *spec.Throughput, error) {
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
	up, e := meter.tcp(ctx, 'u', incoming, outgoing)
	if e != nil {
		return up, nil, e
	}
	meter.report('u', up)
	down, e := meter.tcp(ctx, 'd', outgoing, incoming)
	return up, down, e
}

func relayUDP(ctx context.Context, c spec.ProbeCommand, l spec.Listener, ready func(), meter *speedMeter) (*spec.Throughput, *spec.Throughput, error) {
	var outgoing *datagrams
	incoming, e := udpHandshake(ctx, c, l, meter, ready, func() error {
		var err error
		outgoing, err = udpHandshake(ctx, next(c), l, meter, nil, nil)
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
	up, e := incoming.transfer(ctx, 'u', outgoing)
	if e != nil {
		return up, nil, e
	}
	meter.report('u', up)
	down, e := outgoing.transfer(ctx, 'd', incoming)
	return up, down, e
}
