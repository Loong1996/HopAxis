package spec

import "time"

const (
	PathProbeFeature = "observe-path-v2"
	AutoPortFeature  = "observe-auto-port-v1"
	IXFeature        = "ix-source-v1"
	MaxIXPeers       = 12 // retained separately for TCP and UDP
	MaxIXSources     = 64 + 2*MaxIXPeers
	IXSamples        = 3
)

// IXCommand is a short-lived, single-purpose task on the authenticated
// management session. Neither the task nor its tickets belong in assignments.
type IXCommand struct {
	ID         string    `json:"id"`
	Generation int64     `json:"generation"`
	Expires    time.Time `json:"expires"`
	Receive    bool      `json:"receive,omitempty"`
	Network    string    `json:"network"`
	Host       string    `json:"host"`
	Port       int       `json:"port"`
	Tickets    []string  `json:"tickets"`
}

type IXReport struct {
	Destinations []string `json:"destinations,omitempty"`
	ID           string   `json:"id"`
	Phase        string   `json:"phase"`
	Proofs       []string `json:"proofs,omitempty"`
	Sources      []string `json:"sources,omitempty"`
}
