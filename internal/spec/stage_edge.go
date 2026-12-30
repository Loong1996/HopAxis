package spec

import "slices"

// Each edge joins two separately administered service listeners. A Node can
// authorize a diagnostic only to the exact neighbor in its active assignment.
type StageEdge struct {
	Listener string `json:"listener"`
	Endpoint string `json:"endpoint"`
}

const StageFeature = "group-speed-v1"

func (l Listener) StageEndpoint(id, address string) bool {
	return id != "" && id != l.ID && address != "" && l.SpeedAllowed() && slices.Contains(l.StageEdges, StageEdge{Listener: id, Endpoint: address})
}
