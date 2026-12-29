package node

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Rolling a controller back must not require restarting an otherwise healthy
// node. A stale optional feature cannot cause an endless HTTP 400 loop.
func TestExchangeRenegotiation(t *testing.T) {
	const feature = spec.SpeedFeature
	for _, tc := range []struct {
		path  string
		code  int
		reset bool
	}{{"exchange", 400, true}, {"renew", 400, false}, {"exchange", 403, false}, {"exchange", 503, false}} {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.code)
		}))
		n := Node{o: Options{Controller: srv.URL}, client: srv.Client(), features: []string{feature}, applied: spec.Assignment{Generation: 41}, backlog: true}
		err := n.post(t.Context(), tc.path, spec.Report{}, &spec.Reply{})
		srv.Close()
		if err == nil || slices.Contains(n.features, feature) == tc.reset || n.applied.Generation != 41 || !n.backlog {
			t.Fatalf("%s %d lost state or reset wrong capabilities: %v", tc.path, tc.code, n.features)
		}
	}
}

func TestRetainReceiptsAcrossRollback(t *testing.T) {
	dir := t.TempDir()
	db, err := persist.Open(dir, "node", nodeSchema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	n := Node{db: db, features: []string{spec.PluginFeature, "observe-v1"}}
	n.o.Driver.DataDir = dir
	n.observer.latest = &spec.ProbeResult{ID: "sample", Download: &spec.Throughput{Samples: []spec.SpeedSample{{Bytes: 1000}}}}
	if err = persist.Save(db, pluginReceiptKey, spec.PluginReceipt{ID: "plugin", Current: &spec.BBRParameters{TCPMTUProbing: "1"}}); err != nil {
		t.Fatal(err)
	}
	var r spec.Report
	n.observeReport(&r)
	if r.Status.Resources.Speed || r.Probe != nil || n.pluginReport(&r.Status) != nil {
		t.Fatal("older controller received an extension it cannot decode")
	}
	n.features = append(n.features, spec.SpeedFeature, spec.PluginBBRFeature)
	n.observeReport(&r)
	got := n.pluginReport(&r.Status)
	if got == nil || got.ID != "plugin" || r.Probe == nil || r.Probe.ID != "sample" || !r.Status.Resources.Speed {
		t.Fatal("pending receipt did not survive renegotiation")
	}
}
