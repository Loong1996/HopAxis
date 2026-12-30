package spec

// AccessFeature gates both the initial policy and subsequent DNS snapshots.
// Legacy listeners have no access_group and always use their explicit Allow list.
const AccessFeature = "access-groups-v1"

type AccessGroup struct {
	ID      string       `json:"id"`
	Name    string       `json:"name"`
	Default string       `json:"default"`
	Rules   []AccessRule `json:"rules"`
}

// Rules are ordered. Nonempty dimensions intersect; values within a dimension
// are alternatives. Sources can mix prefixes, IP literals and DNS host names.
type AccessRule struct {
	Action    string   `json:"action"`
	Sources   []string `json:"sources,omitempty"`
	Regions   []string `json:"regions,omitempty"`
	Operators []string `json:"operators,omitempty"`
	ASNs      []int64  `json:"asns,omitempty"`
	Note      string   `json:"note,omitempty"`
}

// AccessDNS contains only address data needed by this Node. Its transport
// generation is independent of catalog history and the assignment checksum.
type AccessDNS struct {
	Generation int64                   `json:"generation"`
	Answers    map[string]AccessAnswer `json:"answers"`
}
type AccessAnswer struct {
	IPv4   []string `json:"ipv4,omitempty"`
	IPv6   []string `json:"ipv6,omitempty"`
	NoA    bool     `json:"no_a,omitempty"`
	NoAAAA bool     `json:"no_aaaa,omitempty"`
}

func (l Listener) UsesAccess() bool {
	return l.AccessGroup != "" || l.SelfTargets != nil && l.SelfTargets.AccessGroup != ""
}
