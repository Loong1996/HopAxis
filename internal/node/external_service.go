package node

import (
	"context"
	"os"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type externalServiceReporter struct {
	next       time.Time
	earliest   time.Time
	generation int64
}

func (n *Node) externalServiceReport(ctx context.Context, r *spec.Report) {
	// Older controllers reject unknown JSON keys. Do not expose anything
	// until the controller has explicitly negotiated this capability.
	if !slices.Contains(n.features, spec.ExternalServiceFeature) || os.Getenv("HOPAXIS_TRANSPORT_FILE") == "" && len(n.settings.Active.Transports) == 0 {
		n.externalServices = externalServiceReporter{}
		return
	}
	r.Status.Drivers = append(r.Status.Drivers, spec.ExternalServiceFeature)
	a, now := &n.externalServices, time.Now()
	if now.Before(a.earliest) || now.Before(a.next) && a.generation == r.Applied {
		return
	}
	r.ExternalServices = n.driver.ExternalServices(ctx)
	a.next, a.earliest, a.generation = now.Add(15*time.Second), now.Add(5*time.Second), r.Applied
}
