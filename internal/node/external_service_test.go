//go:build unix

package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestExternalServiceNegotiation(t *testing.T) {
	file := filepath.Join(t.TempDir(), "local.json")
	if err := os.WriteFile(file, []byte(`[{"name":"site","local":"127.0.0.1:22345","target":"private.invalid:443","protocol":"udp"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOPAXIS_TRANSPORT_FILE", file)
	n := Node{driver: &driver.Manager{}}
	send := func(gen int64, wantDriver, wantReport bool) {
		t.Helper()
		r := spec.Report{Applied: gen}
		n.externalServiceReport(t.Context(), &r)
		if slices.Contains(r.Status.Drivers, spec.ExternalServiceFeature) != wantDriver || (r.ExternalServices != nil) != wantReport {
			t.Fatalf("unexpected negotiation %+v", r)
		}
		raw, err := json.Marshal(r)
		if err != nil || strings.Contains(string(raw), "private.invalid") || strings.Contains(string(raw), "127.0.0.1") || strings.Contains(string(raw), file) {
			t.Fatalf("leaked endpoint %s", raw)
		}
		if wantReport && (len(r.ExternalServices.Profiles) != 1 || r.ExternalServices.Profiles[0].Health != "unchecked") {
			t.Fatalf("bad UDP report %+v", r.ExternalServices)
		}
	}
	send(1, false, false)
	n.features = []string{spec.ExternalServiceFeature}
	send(1, true, true)
	send(1, true, false)
	send(2, true, false)
	n.externalServices.earliest = time.Time{}
	send(2, true, true)
	n.externalServices = externalServiceReporter{}
	send(2, true, true)
	t.Setenv("HOPAXIS_TRANSPORT_FILE", "")
	send(2, false, false)
}
