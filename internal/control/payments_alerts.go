package control

import (
	"fmt"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/payments"
)

// Installed at startup by the notification module. Never pass merchant data,
// request bodies, user identifiers, amounts or raw errors to the dispatcher.
var paymentAlertHook func(*Server, string)

const paymentPaid = "收款已入账"

type paymentAlerts struct {
	mu           sync.Mutex
	sent         map[string]time.Time
	inFlight     int
	loaded       bool
	paid, failed bool
}

// Cache only the two switches. Invalid callbacks must not cause a database
// read per request. The settings handler invalidates the cache after commit.
func (p *paymentServer) alertsEnabled(paid bool) bool {
	a := &p.alerts
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loaded {
		cfg, err := paymentConfig(p.db)
		if err != nil {
			return false
		}
		a.paid, a.failed, a.loaded = cfg.AlertPaid, cfg.AlertFailed, true
	}
	return paid && a.paid || !paid && a.failed
}

// Only a committed transition can trigger a receipt. Failures (including
// unsolicited webhooks) share one key per configured channel and stage.
// Separate budgets prevent invalid callbacks from exhausting receipt slots.
func (a *paymentAlerts) allow(now time.Time, paid bool, key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sent == nil {
		a.sent = make(map[string]time.Time)
	}
	prefix, limit, slots := "F/", 5, 3
	if paid {
		prefix, limit, slots = "P/", 10, 4
	}
	count := 0
	for k, at := range a.sent {
		if now.Sub(at) >= 5*time.Minute {
			delete(a.sent, k)
		} else if k[:2] == prefix && now.Sub(at) < time.Minute {
			count++
		}
	}
	if _, seen := a.sent[prefix+key]; seen || count >= limit || a.inFlight >= slots {
		return false
	}
	a.sent[prefix+key] = now
	a.inFlight++
	return true
}

func (a *paymentAlerts) done() {
	a.mu.Lock()
	a.inFlight--
	a.mu.Unlock()
}

func (p *paymentServer) alert(g payments.Gateway, stage, id string) {
	send := paymentAlertHook
	if send == nil || !g.Live {
		return
	}
	paid := stage == paymentPaid
	if !p.alertsEnabled(paid) {
		return
	}
	key := g.Kind + "/" + stage
	if paid {
		key = id
	}
	if !p.alerts.allow(time.Now(), paid, key) {
		return
	}
	msg := fmt.Sprintf("支付 · %s · %s", g.Kind, stage)
	if len(id) >= 8 {
		msg += " · 订单尾号 " + id[len(id)-8:]
	}
	go func() {
		defer p.alerts.done()
		send(p.Server, msg)
	}()
}
