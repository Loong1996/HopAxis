package driver

import (
	"sync/atomic"
	"time"
)

// An immutable mask is shared by new and running policies. It only affects
// selection on the next connection, never live flows or fixed paths.
type dispatchMask struct {
	current atomic.Pointer[map[string]bool]
	tcp     atomic.Pointer[nativeFailureSet]
}

func (mask *dispatchMask) snapshot() map[string]bool {
	if mask != nil {
		if state := mask.current.Load(); state != nil {
			return *state
		}
	}
	return nil
}
func (m *Manager) SetBlockedRelays(ids []string) {
	blocked := make(map[string]bool, len(ids))
	for _, id := range ids {
		blocked[id] = true
	}
	m.slots.dispatch.current.Store(&blocked)
}

// Fresh negative evidence is transient. Unlike quota withdrawals, a probe
// result must not survive restart or a prolonged loss of the controller.
type nativeFailureSet struct {
	ids   map[string]bool
	until time.Time
}

func (m *Manager) SetNativeTCPDown(ids []string) {
	if len(ids) == 0 {
		m.slots.dispatch.tcp.Store(nil)
		return
	}
	v := &nativeFailureSet{ids: make(map[string]bool, len(ids)), until: time.Now().Add(30 * time.Second)}
	for _, id := range ids {
		v.ids[id] = true
	}
	m.slots.dispatch.tcp.Store(v)
}

func (mask *dispatchMask) downstreamDown(id string, now time.Time) bool {
	if mask == nil {
		return false
	}
	v := mask.tcp.Load()
	return v != nil && now.Before(v.until) && v.ids[id]
}
