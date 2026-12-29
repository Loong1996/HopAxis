package driver

import (
	"context"
	"math"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/time/rate"
)

type nicSample struct {
	at     time.Time
	rx, tx uint64
}

// Only the manager's monitor updates samples and the report, under Manager.mu.
// Data-plane goroutines use the same concurrent limiter throughout a ramp.
// Replacing it at each step would repeatedly refill the token bucket.
type nicController struct {
	cfg          spec.DynamicLimit
	report       spec.NICLimitReport
	last, window nicSample
	restricted   bool
	limiter      *rate.Limiter
	pending      chan struct{}
}

func newNICController(d spec.DynamicLimit) *nicController {
	if d.Direction == "" {
		d.Direction = "tx"
	}
	if d.BurstMS == 0 {
		d.BurstMS = 5
	}
	if d.StepMbps == 0 {
		d.StepMbps = (d.TriggerMbps - d.LimitMbps + 3) / 4
	}
	c := &nicController{cfg: d, pending: make(chan struct{}, 1)}
	c.report = spec.NICLimitReport{
		Interface: d.Interface, Direction: d.Direction, State: "sampling",
		CapMbps: d.TriggerMbps, BurstBytes: c.burst(d.TriggerMbps),
	}
	c.limiter = rate.NewLimiter(rate.Limit(d.TriggerMbps)*125000, c.report.BurstBytes)
	return c
}

// Leave room for a standard MTU even on slow links. Larger UDP packets
// exceeding the current budget are dropped whole. Avoid overflowing int on
// 32-bit OpenWrt targets at high configured rates.
func (c *nicController) burst(mbps int) int {
	return int(min(int64(math.MaxInt), max(int64(1500), int64(mbps)*125*int64(c.cfg.BurstMS))))
}

func (c *nicController) wait(ctx context.Context, n int) error {
	// Bound outstanding reservations at the previous rate to one chunk.
	// Queued clients observe the latest cap when they reach the front.
	select {
	case c.pending <- struct{}{}:
		defer func() { <-c.pending }()
		return c.limiter.WaitN(ctx, n)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *nicController) setCap(now time.Time, mbps int) {
	if c.report.CapMbps != mbps {
		c.report.CapMbps, c.report.BurstBytes = mbps, c.burst(mbps)
		c.limiter.SetLimitAt(now, rate.Limit(mbps)*125000)
		c.limiter.SetBurstAt(now, c.report.BurstBytes)
	}
}

func (c *nicController) degrade(now time.Time, baseline nicSample, reason string) {
	c.last, c.window = baseline, baseline
	c.restricted = true
	c.setCap(now, c.cfg.LimitMbps)
	c.report.RXRate, c.report.TXRate = 0, 0
	c.report.State, c.report.Error = "degraded", reason
}

func (c *nicController) tick(now time.Time, read func(string) (uint64, uint64, error)) {
	rx, tx, err := read(c.cfg.Interface)
	if err != nil {
		c.degrade(now, nicSample{}, "无法读取反馈网卡，请检查网卡名称和读取权限")
		return
	}
	s := nicSample{at: now, rx: rx, tx: tx}
	if c.last.at.IsZero() {
		// A new baseline alone is not evidence that the interface is idle.
		c.last, c.window = s, s
		return
	}
	elapsed := now.Sub(c.last.at)
	if elapsed <= 0 || elapsed > 5*time.Second {
		c.degrade(now, s, "网卡采样间隔异常，正在重新观察")
		return
	}
	if rx < c.last.rx || tx < c.last.tx {
		c.degrade(now, s, "网卡计数已重置，正在重新观察")
		return
	}
	c.report.RXRate = uint64(float64(rx-c.last.rx) / elapsed.Seconds())
	c.report.TXRate = uint64(float64(tx-c.last.tx) / elapsed.Seconds())
	c.last, c.report.Error = s, ""

	d := c.cfg
	window := d.TriggerSeconds
	if c.restricted {
		window = d.ReleaseSeconds
	}
	if duration := now.Sub(c.window.at); duration >= time.Duration(window)*time.Second {
		// Compare the larger *window total* for max, not the sum of
		// individual peaks. RX and TX can alternate within a window.
		bytes := tx - c.window.tx
		switch d.Direction {
		case "rx":
			bytes = rx - c.window.rx
		case "max":
			bytes = max(bytes, rx-c.window.rx)
		}
		avg := float64(bytes) / 125000 / duration.Seconds()
		if !c.restricted && avg >= float64(d.TriggerMbps) {
			c.restricted = true
		} else if c.restricted && avg <= float64(d.ReleaseMbps) {
			c.restricted = false
		}
		c.window = s
	}
	if c.restricted {
		c.setCap(now, max(d.LimitMbps, c.report.CapMbps-d.StepMbps))
		c.report.State = "reducing"
		if c.report.CapMbps == d.LimitMbps {
			c.report.State = "limited"
		}
	} else {
		c.setCap(now, min(d.TriggerMbps, c.report.CapMbps+d.StepMbps))
		c.report.State = "recovering"
		if c.report.CapMbps == d.TriggerMbps {
			c.report.State = "normal"
		}
	}
}
