package observe

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/time/rate"
)

// Each participant independently derives the same bounded workload. The
// latest reported counters always describe reads, never writes or timers.
type speedMeter struct {
	extended          bool
	private           CarrierSockets
	connected         func()
	volume, perSecond int
	current           spec.ProbeResult
	publish           func(spec.ProbeResult)
}

func newMeter(c spec.ProbeCommand, report func(spec.ProbeResult)) (*speedMeter, error) {
	var profile *spec.SpeedProfile
	if c.Speed != nil {
		profile = c.Speed.Profile
		if ttl := time.Until(c.Expires); ttl <= 0 || ttl > profile.Lease(30*time.Second) {
			return nil, errors.New("测速任务已过期或时间异常")
		}
	} else {
		report = nil // original protocol has no progress state
	}
	volume, perSecond, e := profile.Budget(c.Kind)
	if e != nil {
		return nil, e
	}
	return &speedMeter{extended: profile.Extended(), volume: volume, perSecond: perSecond, current: spec.ProbeResult{ID: c.ID, Status: "running"}, publish: report}, nil
}

type speedWindow struct {
	meter       *speedMeter
	start, last time.Time
	samples     []spec.SpeedSample
}

func (m *speedMeter) window() *speedWindow {
	now := time.Now()
	return &speedWindow{meter: m, start: now, last: now}
}

// Keep snapshots immutable while the management goroutine marshals them.
// Do not emit a second sample in the same window for each incoming packet.
func (w *speedWindow) read(bytes int, now time.Time, final bool) *spec.Throughput {
	if bytes == 0 {
		return nil
	}
	// Always reserve the final slot, including on a congested path.
	if !final && (w.meter.publish == nil || len(w.samples) >= spec.MaxSpeedSamples-1 || now.Sub(w.last) < 250*time.Millisecond || bytes == w.meter.volume) {
		return nil
	}
	elapsed := max(time.Millisecond, now.Sub(w.start))
	if n := len(w.samples); n > 0 && int64(bytes) != w.samples[n-1].Bytes && elapsed.Microseconds() <= w.samples[n-1].ElapsedUS {
		elapsed = time.Duration(w.samples[n-1].ElapsedUS+1) * time.Microsecond
	}
	x := result(int64(bytes), elapsed)
	if w.meter.publish != nil {
		if n := len(w.samples); n < spec.MaxSpeedSamples && (n == 0 || w.samples[n-1].Bytes != int64(bytes)) {
			w.samples = append(w.samples, spec.SpeedSample{ElapsedUS: elapsed.Microseconds(), Bytes: int64(bytes)})
		}
		x.Samples = slices.Clone(w.samples)
	}
	w.last = now
	return x
}

func (m *speedMeter) report(direction byte, x *spec.Throughput) {
	if x == nil || m.publish == nil {
		return
	}
	if direction == 'u' {
		m.current.Upload = x
	} else {
		m.current.Download = x
	}
	m.publish(m.current)
}

// Relays only regenerate zero-filled data in bounded chunks. A full-sized
// final write is never assumed, even when the byte budget is not aligned.
func (m *speedMeter) tcp(ctx context.Context, direction byte, src, dst net.Conn) (*spec.Throughput, error) {
	// Keep handshake deadlines short. Only an authenticated long transfer
	// may use the remaining lease, including both sockets of each relay.
	if m.extended {
		end := time.Now().Add(80 * time.Second)
		if limit, ok := ctx.Deadline(); ok && limit.Before(end) {
			end = limit
		}
		for _, c := range []net.Conn{src, dst} {
			if c != nil {
				if e := c.SetDeadline(end); e != nil {
					return nil, e
				}
			}
		}
	}
	var chunk [32 << 10]byte
	block := min(len(chunk), m.perSecond/50)
	limiter := rate.NewLimiter(rate.Limit(m.perSecond), block)
	w := m.window()
	// Start the source with an empty bucket, otherwise a short run
	// receives one unpaced chunk on top of its configured rate.
	if src == nil && m.publish != nil {
		limiter.AllowN(w.start, block)
	}
	received := 0
	var err error
	var last time.Time
	for sent := 0; sent < m.volume; {
		size := min(block, m.volume-sent)
		if src != nil {
			if _, err = io.ReadFull(src, chunk[:size]); err != nil {
				break
			}
			if chunk != [32 << 10]byte{} {
				err = errors.New("收到非测速数据，已停止")
				break
			}
			last = time.Now()
			received += size
			m.report(direction, w.read(received, last, false))
		}
		if dst != nil {
			if err = limiter.WaitN(ctx, size); err != nil {
				break
			}
			if _, err = dst.Write(chunk[:size]); err != nil {
				break
			}
		}
		sent += size
	}
	return w.read(received, last, true), err
}
