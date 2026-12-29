package driver

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestAccountLimitsLiveGates(t *testing.T) {
	m := manager(t, Options{})
	target := echo(t)
	a := rule(t, "a", target)
	apply(t, m, a)
	client := dial(t, "tcp", endpoint(a))
	defer client.Close()
	if err := roundtrip(client, []byte("before")); err != nil {
		t.Fatal(err)
	}
	group := spec.AccountLimit{Pool: "group", Entries: []string{"a", "b"}, BytesPerSecond: 125000}
	m.SetAccountLimits([]spec.AccountLimit{group})
	b := rule(t, "b", target)
	apply(t, m, a, b)
	single := rule(t, "c", target)
	apply(t, m, a, b, single)
	m.mu.Lock()
	workerA, workerB := m.running[a.ID], m.running[b.ID]
	m.mu.Unlock()
	if workerA.flow.up.account.active.Load() != workerB.flow.down.account.active.Load() {
		t.Fatal("new and existing listeners do not share capacity")
	}
	if err := roundtrip(client, []byte("after")); err != nil {
		t.Fatal(err)
	}
	udp := dial(t, "udp", endpoint(b))
	defer udp.Close()
	if err := roundtrip(udp, []byte("udp")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		sample := m.AccountLimitReport().Pools[0]
		return sample.Entries == 2 && sample.Bytes == 2*uint64(len("beforeafterudp")) && sample.BytesPerSecond == 125000
	}, time.Second)
	group.BytesPerSecond = 0
	group.Paused = true
	m.SetAccountLimits([]spec.AccountLimit{group})
	if err := roundtrip(client, []byte("denied")); err == nil {
		t.Fatal("open stream escaped pause")
	}
	another := dial(t, "tcp", endpoint(b))
	defer another.Close()
	if err := roundtrip(another, []byte("denied")); err == nil {
		t.Fatal("new stream escaped pause")
	}
	_ = udp.SetDeadline(time.Now().Add(100 * time.Millisecond))
	if err := roundtrip(udp, []byte("denied")); err == nil {
		t.Fatal("open datagram stream escaped pause")
	}
	ping(t, endpoint(single), 16)
	if s := m.AccountLimitReport().Pools[0]; !s.Paused || s.Bytes != 2*uint64(len("beforeafterudp")) {
		t.Fatal("paused/unrelated bytes included", s)
	}
	m.SetAccountLimits(nil)
	ping(t, endpoint(a), 16)
	ping(t, endpoint(b), 16)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running[a.ID] != workerA || m.running[b.ID] != workerB {
		t.Fatal("rebuilt listeners during policy change")
	}
}

func TestAccountLimitsSharedBurstAndCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &Manager{running: map[string]*worker{}}
		for _, id := range []string{"one", "two", "other"} {
			w := &worker{}
			m.attachAccountLimit(&w.flow, &config{Listener: spec.Listener{ID: id, Meter: true}})
			m.running[id] = w
		}
		policies := []spec.AccountLimit{{Pool: "group", Entries: []string{"one", "two"}, BytesPerSecond: 125000}, {Pool: "separate", Entries: []string{"other"}, BytesPerSecond: 125000}}
		m.SetAccountLimits(policies)
		a, b, c := m.running["one"].flow, m.running["two"].flow, m.running["other"].flow
		if !a.up.packet(700) || !b.down.packet(550) || b.up.packet(1) || !c.down.packet(1250) {
			t.Fatal("burst shared incorrectly")
		}
		m.SetAccountLimits(policies)
		if a.down.packet(1) {
			t.Fatal("identical policy refilled bucket")
		}
		done := make(chan error)
		go func() { done <- b.up.wait(context.Background(), 12500) }()
		synctest.Wait()
		policies[0] = spec.AccountLimit{Pool: "group", Entries: []string{"one", "two"}, Paused: true}
		start := time.Now()
		m.SetAccountLimits(policies)
		if err := <-done; !errors.Is(err, errAccountPaused) || !start.Equal(time.Now()) {
			t.Fatal("stale queued reservation", err)
		}
		if a.up.packet(1) || b.down.packet(1) {
			t.Fatal("paused packets allowed")
		}
		m.SetAccountLimits(nil)
		if !a.up.packet(1) || !b.down.packet(1) {
			t.Fatal("not recovered")
		}
	})
}
