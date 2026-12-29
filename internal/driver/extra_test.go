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
			if driver == "socat" {
				if m.Apply(t.Context(), []spec.Listener{s}) == nil {
					t.Fatal("socat accepted UDP")
				}
				s.Protocol = "tcp"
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
			apply(t, m)
		})
	}
}
