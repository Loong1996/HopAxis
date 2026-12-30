package observe

import (
	"context"
	"errors"
	"net"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A native WireGuard test uses only these authorized userspace sockets.
// Other carriers use loopback sockets behind the independently created
// real runtime; the workload can never name an external endpoint.
type CarrierSockets interface {
	PrivateTCP(context.Context) (net.Conn, error)
	PrivateListen() (net.Listener, error)
	PrivateUDP() (net.PacketConn, error)
}

func CarrierTransfer(ctx context.Context, node string, path spec.CarrierPath, cmd spec.CarrierCommand, private CarrierSockets, publish func(spec.CarrierResult)) spec.CarrierResult {
	result := spec.CarrierResult{ID: cmd.ID, Phase: "failed", Code: "permission"}
	at := path.Index(node)
	last := len(path.Nodes) - 1
	if path.Validate() != nil || cmd.Path != path.Digest() || at != 0 && at != last || len(cmd.Secret) < 24 || len(cmd.Secret) > 128 || publish == nil {
		return result
	}
	if _, _, e := cmd.Budget(); e != nil {
		return result
	}
	primary := path.Nodes[0]
	c := spec.ProbeCommand{ID: cmd.ID, Kind: cmd.Kind(), Secret: cmd.Secret, Receive: at == last, Port: primary.Port, Expires: cmd.Expires, Speed: &spec.SpeedBinding{Profile: &cmd.Profile}}
	if cap := time.Now().Add(cmd.Profile.Lease(29 * time.Second)); cap.Before(c.Expires) {
		c.Expires = cap
	}
	local := spec.Listener{Bind: "127.0.0.1"}
	c.Peer = "127.0.0.1"
	c.Endpoint = net.JoinHostPort("127.0.0.1", strconv.Itoa(primary.Port))
	if c.Receive {
		c.Port = path.Sink
	}
	if path.Driver == "native" {
		if private == nil || path.WireGuard == "" {
			return result
		}
		c.Peer = primary.Address
		c.Port = path.Nodes[last].Port
		c.Endpoint = net.JoinHostPort(path.Nodes[last].Address, strconv.Itoa(c.Port))
		local.Bind = path.Nodes[last].Address
	}
	meter, e := newMeter(c, func(v spec.ProbeResult) {
		if v.Upload != nil {
			result.Upload = v.Upload
		}
		if v.Download != nil {
			result.Download = v.Download
		}
		publish(spec.CarrierResult{ID: cmd.ID, Phase: "running", Upload: result.Upload, Download: result.Download, HandshakeMS: result.HandshakeMS})
	})
	if e != nil {
		return result
	}
	if path.Driver == "native" {
		meter.private = private
	}
	ready := func() { publish(spec.CarrierResult{ID: cmd.ID, Phase: "ready"}) }
	var sample *spec.Throughput
	start := time.Now()
	meter.connected = func() {
		if !c.Receive {
			result.HandshakeMS = time.Since(start).Milliseconds()
		}
	}
	if cmd.Mode == "probe" {
		if cmd.Protocol == "tcp" {
			var conn net.Conn
			conn, e = tcpHandshakeWith(ctx, c, local, ready, nil, meter.private)
			if conn != nil {
				conn.Close()
			}
		} else {
			var d *datagrams
			d, e = udpHandshake(ctx, c, local, meter, ready, nil)
			if d != nil {
				d.conn.Close()
			}
		}
		if e == nil {
			meter.connected()
		}
	} else if cmd.Protocol == "tcp" {
		sample, e = testTCP(ctx, c, local, ready, meter)
	} else {
		sample, e = testUDP(ctx, c, local, ready, meter)
	}
	if e == nil && ctx.Err() == nil {
		if cmd.Mode == "speed" {
			if sample == nil || sample.Bytes == 0 {
				result.Code = "empty"
				return result
			}
			if c.Receive {
				result.Upload = sample
			} else {
				result.Download = sample
			}
		}
		result.Code, result.Phase = "", "done"
	} else {
		result.Code = "connection"
		if ctx.Err() != nil || errors.Is(e, context.DeadlineExceeded) {
			result.Code = "timeout"
		}
	}
	return result
}
