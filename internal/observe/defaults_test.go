package observe

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
)

func TestObserveDefaultsAndOverrides(t *testing.T) {
	listeners := []spec.Listener{{NodeID: "a", Port: 19001}, {NodeID: "other", Port: 19002}}
	for raw, want := range map[string]int{"": 19002, "auto": 19002, "1": 19002, "0": 0, "off": 0, "xyz": 0, "1023": 0, "65536": 0, "12345": 12345} {
		t.Setenv("HOPAXIS_OBSERVE_PORT", raw)
		if got := ProbePortFor("a", listeners); got != want {
			t.Errorf("%q got %d want %d", raw, got, want)
		}
	}
	t.Setenv("HOPAXIS_OBSERVE_PORT", "auto")
	if ProbePort() != 19001 {
		t.Fatal(ProbePort())
	}
	for port := 19002; port <= 19016; port++ {
		listeners = append(listeners, spec.Listener{NodeID: "a", Port: port})
	}
	if ProbePortFor("a", listeners) != 0 {
		t.Fatal("all local ports occupied")
	}
	for raw, enable := range map[string]bool{"": true, "auto": true, "1": true, "true": true, "invalid": false, "0": false, "off": false} {
		t.Setenv("HOPAXIS_OBSERVE_TRACE", raw)
		if traceEnabled() != enable || TraceAllowed("source", "dest", "192.0.2.3:18080") != enable {
			t.Fatal(raw)
		}
	}
}
