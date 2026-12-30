package driver

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestSourceKernelReadOnlyDeltas(t *testing.T) {
	for _, driver := range []string{"iptables", "nftables"} {
		for _, proto := range []string{"tcp", "udp"} {
			entry := spec.Listener{Role: "entry", Driver: driver, Bind: "192.0.2.10", Port: 2345, Protocol: proto, Target: "192.0.2.30:443", ID: "nat"}
			index := kernelTupleIndex([]spec.Listener{entry})
			row := func(rx, tx int) string {
				return fmt.Sprintf("ipv4 2 %s 6 60 ESTABLISHED src=198.51.100.9 dst=192.0.2.10 sport=50000 dport=2345 packets=3 bytes=%d src=192.0.2.30 dst=192.0.2.11 sport=443 dport=50000 packets=5 bytes=%d [ASSURED] mark=0 use=2", proto, rx, tx)
			}
			m := sourceMeter{rows: map[sourceKey]sourceCounts{}}
			merge := func(grant string, rx, tx int) {
				data := row(rx, tx)
				unrelated := strings.Replace(data, "dport=2345", "dport=2346", 1)
				stale := strings.Replace(data, "sport=443", "sport=8443", 1)
				rows, gap := readKernelSources(strings.NewReader(data+"\n"+unrelated+"\n"+stale+"\n"), index)
				if gap || len(rows) != 1 {
					t.Fatal("scope failed", gap, len(rows))
				}
				m.kernelMerge(grant, rows, gap)
			}
			merge("grant", 50, 70)
			if len(m.rows) != 0 {
				t.Fatal("counted pre-consent traffic")
			}
			merge("grant", 110, 100)
			merge("grant", 110, 100)
			merge("grant", 12, 20)
			merge("changed", 400, 500)
			if !m.limited || len(m.rows) != 1 {
				t.Fatal("counter reset or attribution")
			}
			for key, v := range m.rows {
				if key.ip.String() != "198.51.100.9" || key.listener != "nat" || v.rx != 60 || v.tx != 30 {
					t.Fatal(key, v)
				}
			}
			m.clear()
			if m.kernel.rows != nil {
				t.Fatal("retained kernel observations")
			}
			if _, _, ok := kernelLine(row(1, 1), kernelTupleIndex([]spec.Listener{entry, entry})); ok {
				t.Fatal("ambiguous attribution")
			}
			if _, gap := readKernelSources(strings.NewReader(strings.ReplaceAll(row(1, 1), "bytes=", "nocounter=")), index); !gap {
				t.Fatal("missing bytes not reported")
			}
		}
	}
}
