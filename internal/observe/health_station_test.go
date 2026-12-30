package observe

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
)

func TestHealthStationOutput(t *testing.T) {
	target := netip.MustParseAddr("45.244.171.3")
	for _, row := range []struct{ kind, raw string }{
		{"traceroute", "traceroute to 45.244.171.3 (45.244.171.3), 12 hops max\n  1  10.1.0.1  1.021 ms\n  2  *\n 3  45.244.171.3  15.44 ms\n"},
		{"mtr", "HOST: internal-host  Loss%   Snt   Last   Avg  Best  Wrst StDev\n  1.|-- 10.1.0.1 0.0% 3 4.0 5.0 4.0 6.0 1.0\n  2.|-- ??? 100.0% 3 0.0 0.0 0.0 0.0 0.0\n  3.|-- 45.244.171.3 33.3% 3 12.0 15.0 12.0 18.0 2.1"},
	} {
		v := traceHealthResult(row.kind, target, row.raw)
		raw, _ := json.Marshal(v)
		if v.State != "ok" || v.LatencyMS != 15 || len(v.Hops) != 3 || v.Hops[1].Received != 0 || strings.Contains(string(raw), "10.1.") || strings.Contains(string(raw), "internal-host") || strings.Contains(string(raw), "45.244.") {
			t.Fatal(string(raw))
		}
	}
	for _, bad := range []string{"", " 1  45.244.171.3  NaN ms", " 200  45.244.171.3  1 ms", strings.Repeat("a", 9000)} {
		if traceHealthResult("traceroute", target, bad).Code != "invalid" {
			t.Fatal("bad tool output accepted")
		}
	}
}
