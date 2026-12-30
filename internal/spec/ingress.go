package spec

// Only managed business entry sockets that already belong to this Node can be selected.
// Neither a plugin manifest nor a controller can supply firewall commands.
const (
	IngressFeature  = "ingress-v1"
	IngressManaged  = "ingress-managed-v1"
	IngressNFT      = "ingress-nft-v1"
	IngressIPTables = "ingress-iptables-v1"
)

type IngressRule struct {
	// Empty means native for compatibility with v1 policy snapshots.
	Driver   string `json:"driver,omitempty"`
	Listener string `json:"listener"`
	Service  string `json:"service"`
	Bind     string `json:"bind"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	Mode     string `json:"mode"`
}

type IngressPolicy struct {
	Backend   string        `json:"backend"`
	Digest    string        `json:"sha256"`
	Mainland  bool          `json:"mainland,omitempty"`
	Provinces []string      `json:"provinces,omitempty"`
	ASNs      []uint32      `json:"asns,omitempty"`
	Add       []string      `json:"add,omitempty"`
	Exclude   []string      `json:"exclude,omitempty"`
	Rules     []IngressRule `json:"rules"`
}

type IngressCommand struct {
	ID     string         `json:"id"`
	Lease  bool           `json:"lease,omitempty"`
	Policy *IngressPolicy `json:"policy,omitempty"`
}
type IngressReceipt struct {
	ID     string `json:"id"`
	Active string `json:"active,omitempty"`
	Error  string `json:"error,omitempty"`
}
