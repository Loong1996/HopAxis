package driver

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestOptionalLinuxWorkers(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_ADAPTERS") != "yes" {
		t.Skip("isolated optional workers")
	}
	m := manager(t, Options{})
	for _, driver := range []string{"nginx", "socat"} {
		t.Run(driver, func(t *testing.T) {
			if !slices.Contains(m.Capabilities(), driver) {
				t.Fatal("missing worker", m.Capabilities())
			}
			s := rule(t, driver, echo(t))
			s.Driver = driver
			if driver == "socat" && !slices.Contains(m.Capabilities(), spec.SocatUDPFeature) {
				t.Fatal("socat has no datagram support")
			}
			apply(t, m, s)
			verify := func() {
				for _, proto := range []string{"tcp", "udp"} {
					if s.Protocol == "tcp" && proto == "udp" {
						continue
					}
					c := dial(t, proto, endpoint(s))
					defer c.Close()
					if err := roundtrip(c, []byte("verified worker")); err != nil {
						t.Fatal(proto, err)
					}
				}
			}
			verify()
			m.mu.Lock()
			p := m.running[s.ID].child
			m.mu.Unlock()
			if e := p.cmd.Process.Kill(); e != nil {
				t.Fatal(e)
			}
			<-p.done
			waitFor(t, func() bool { return m.Health() == nil }, 6*time.Second)
			verify()
			if driver == "socat" {
				m.mu.Lock()
				aux := m.running[s.ID].udpChild
				m.mu.Unlock()
				if aux == nil {
					t.Fatal("datagram child missing")
				}
				if err := aux.cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
				<-aux.done
				waitFor(t, func() bool { return m.Health() == nil }, 6*time.Second)
				verify()
				s.Protocol = "udp"
				apply(t, m, s)
				c := dial(t, "udp", endpoint(s))
				defer c.Close()
				if err := roundtrip(c, make([]byte, 2048)); err != nil {
					t.Fatal(err)
				}
			}
			apply(t, m)
		})
	}
}
