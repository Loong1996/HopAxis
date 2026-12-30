package node

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestCommunicationDeferredInventoryAfterRecovery(t *testing.T) {
	n := meterNode(t, t.TempDir())
	now := time.Now()
	adaptive(t, n, now)
	reports := make(chan spec.Pulse, 4)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var pulse spec.Pulse
		if r.URL.Path != "/api/v2/node/pulse" || json.NewDecoder(r.Body).Decode(&pulse) != nil {
			http.Error(w, "unexpected fallback", http.StatusBadRequest)
			return
		}
		reports <- pulse
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	n.client = server.Client()
	n.o.Controller = server.URL
	full := spec.Report{
		Status:           spec.NodeStatus{ID: "a", Drivers: []string{spec.CommunicationFeature}},
		Kernels:          &spec.KernelReport{Checked: now},
		ExternalServices: &spec.ExternalServiceReport{},
	}
	submit := func(report spec.Report) spec.Pulse {
		t.Helper()
		var reply spec.Reply
		if err := n.sendReport(t.Context(), report, &reply); err != nil {
			t.Fatal(err)
		}
		return <-reports
	}
	submit(full)
	// A recovered controller has no cached diagnostics. The first
	// reconciliation may precede both real 15-second readiness checks.
	n.streamNotice(streamNotice{ready: true})
	first := submit(spec.Report{Status: full.Status})
	if !first.Reconcile || first.Base == nil || first.KernelChecked != nil || first.ExternalChecked {
		t.Fatal("unexpected baseline after stream recovery")
	}
	// The first fresh diagnostic must not refer to an absent inventory.
	// An unnecessary 409 here would also discard a one-use observation.
	full.Sources = &spec.SourceReport{Ticket: "one-time"}
	next := submit(full)
	if next.KernelChecked != nil || next.ExternalChecked || next.Delta == nil ||
		next.Delta.Kernels == nil || next.Delta.ExternalServices == nil || next.Delta.Sources == nil {
		t.Fatal("referenced a pre-restart inventory")
	}
	full.Sources = nil
	compact := submit(full)
	if compact.KernelChecked == nil || !compact.ExternalChecked || compact.Delta != nil {
		t.Fatal("unchanged fresh inventory not compacted")
	}
}
