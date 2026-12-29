package control

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestDivergedSnapshotPreservesOutbox(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "a")
	usage := spec.Usage{Day: time.Now().UTC().Format(time.DateOnly), NodeID: "a", Role: "entry", ServiceID: "latest", ListenerID: "tcp", RX: 1554, TX: 1766}
	batch := &spec.Batch{ID: identity.Random(), Usage: []spec.Usage{usage}}
	r := spec.Report{Status: spec.NodeStatus{ID: "a", Interfaces: []string{"eth0", "eth1"}}, Batch: batch,
		Maintenance: &spec.MaintenanceReceipt{ID: identity.Random()}, Plugin: &spec.PluginReceipt{ID: identity.Random()}}
	for _, gen := range []int64{5, 0} {
		r.Applied, r.Operation = gen, "unknown-operation"
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		for _, enhanced := range []bool{true, false} {
			req := httptest.NewRequest("POST", "https://localhost/api/v2/node/exchange", bytes.NewReader(raw))
			req.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{peer}}}
			if enhanced {
				req.Header.Set(spec.HoldHeader, "1")
			}
			obj, err := s.nodeAPI(req, "/node/exchange")
			if !enhanced {
				response := httptest.NewRecorder()
				write(response, obj, err)
				if response.Code != http.StatusConflict {
					t.Fatal("old node was allowed to consume policy", response.Code)
				}
				continue
			}
			reply, ok := obj.(spec.Reply)
			if err != nil || !ok || !reply.Diverged || reply.Ack != "" || reply.MaintenanceAck != "" || reply.Plugin != nil || reply.Target != nil || reply.Probe != nil || reply.Interfaces != nil || reply.Features != nil {
				t.Fatalf("stale snapshot returned an instruction or accepted a receipt: %+v %v", reply, err)
			}
		}
		st, err := status(s.db, "a")
		if err != nil || !st.Diverged || st.LastSeen == nil {
			t.Fatal("divergence was not recorded", st, err)
		}
		state, err := s.state("", true)
		if err != nil || len(state.Usage) != 0 {
			t.Fatal("reported a new usage batch to an older snapshot", err)
		}
	}
	r.Applied, r.Operation = 0, ""
	for range 2 {
		reply, err := s.exchange(peer, r)
		if err != nil || reply.Diverged || reply.Ack != batch.ID || reply.MaintenanceAck != r.Maintenance.ID || reply.Plugin == nil || reply.Plugin.Ack != r.Plugin.ID {
			t.Fatal("matching controller failed to acknowledge retry", reply, err)
		}
	}
	state, err := s.state("", true)
	if err != nil || len(state.Usage) != 1 || state.Usage[0].RX != usage.RX || state.Usage[0].TX != usage.TX {
		t.Fatal("usage should be recorded once", err, state.Usage)
	}
}
