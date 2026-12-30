package driver

// ForwardingActivity observes accepted business sessions even when a route
// does not collect billable counters. No addresses or payloads are recorded.
func (m *Manager) ForwardingActivity() (uint64, bool) {
	return m.slots.opened.Load(), len(m.slots.tcp) != 0 || len(m.slots.udp) != 0
}

// StatusChanged is bounded and never participates in forwarding locks. A
// single wake covers all local failures and quota transitions since a report.
func (m *Manager) StatusChanged() <-chan struct{} { return m.slots.changed }
func (m *Manager) notifyStatus() {
	if m.slots == nil {
		return
	}
	select {
	case m.slots.changed <- struct{}{}:
	default:
	}
}
