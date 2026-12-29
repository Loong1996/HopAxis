package driver

import "sync/atomic"

// An immutable mask is shared by new and running policies. It only affects
// selection on the next connection, never live flows or fixed paths.
type dispatchMask struct {
	current atomic.Pointer[map[string]bool]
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
