package node

import (
	"bufio"
	"context"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const communicationMeterKey = "management-meter-v1"

// Separate the HTTP entity counters from transport bytes. This dialer sees
// ciphertext and TLS handshakes below the HTTP layer, not TCP/IP headers,
// acknowledgements or retransmissions. The system NIC remains independent.
type managementCounter struct {
	mu       sync.Mutex
	sample   spec.ManagementSample
	nextSave time.Time
}

func (m *managementCounter) roll(now time.Time) {
	d := now.UTC().Format(time.DateOnly)
	if d != m.sample.Day {
		if len(m.sample.Day) != 10 || d[:7] != m.sample.Day[:7] {
			m.sample.Month = spec.ManagementBytes{}
			m.sample.Since = now.Unix()
		}
		m.sample.Day = d
		m.sample.Today = spec.ManagementBytes{}
	}
}
func (m *managementCounter) add(f func(*spec.ManagementBytes)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.roll(time.Now())
	f(&m.sample.Month)
	f(&m.sample.Today)
}
func (m *managementCounter) get() spec.ManagementSample {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	m.roll(now)
	m.sample.At = now.Unix()
	return m.sample
}
func (m *managementCounter) save(store *persist.Store, force bool) {
	if !force && time.Now().Before(m.nextSave) {
		return
	}
	if err := persist.Save(store, communicationMeterKey, m.get()); err != nil {
		log.Print("管理通信统计未写入，请检查数据目录")
	}
	m.nextSave = time.Now().Add(time.Minute)
}
func (m *managementCounter) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	conn, err := d.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	return &countedManagementConn{Conn: conn, counter: m}, nil
}

type countedManagementConn struct {
	net.Conn
	counter *managementCounter
}

func (c *countedManagementConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.counter.add(func(v *spec.ManagementBytes) { v.Wire.In += uint64(n) })
	}
	return n, err
}
func (c *countedManagementConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if n > 0 {
		c.counter.add(func(v *spec.ManagementBytes) { v.Wire.Out += uint64(n) })
	}
	return n, err
}

func cpuModel() string {
	f, err := os.Open("/proc/cpuinfo")
	if err != nil {
		return ""
	}
	defer f.Close()
	scan := bufio.NewScanner(io.LimitReader(f, 128<<10))
	for scan.Scan() {
		name, value, ok := strings.Cut(scan.Text(), ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(name) {
		case "model name", "Hardware", "Processor":
			value = strings.Join(strings.Fields(value), " ")
			if len(value) <= 160 {
				return value
			}
		}
	}
	return ""
}
