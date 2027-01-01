// Package spec defines the versioned API shared by the planner, controller and Nodes.
package spec

// MaxServices bounds one controller catalog, independently of a single import.
const MaxServices = 12000

type Location struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}
type Destination struct {
	Location *Location `json:"location,omitempty"`
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Target   string    `json:"target"`
}

type EntryGroup struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Nodes []string `json:"nodes"`
}
type ExitGroup = EntryGroup

type Catalog struct {
	AccessGroups []AccessGroup `json:"access_groups,omitempty"`
	EntryGroups  []EntryGroup  `json:"entry_groups,omitempty"`
	ExitGroups   []ExitGroup   `json:"exit_groups,omitempty"`
	Destinations []Destination `json:"destinations,omitempty"`
	Nodes        []Node        `json:"nodes"`
	Mappings     []Mapping     `json:"mappings"`
	Templates    []Template    `json:"templates"`
	Services     []Service     `json:"services"`
}

type Node struct {
	IXProbePort   int               `json:"ix_probe_port,omitempty"`
	PrimaryIPv4   string            `json:"primary_ipv4,omitempty"`
	PrimaryIPv6   string            `json:"primary_ipv6,omitempty"`
	Location      *Location         `json:"location,omitempty"`
	Limits        *NodeLimits       `json:"limits,omitempty"`
	ReachableFrom map[string]string `json:"reachable_from,omitempty"`
	UpMbps        int               `json:"up_mbps,omitempty"`
	DownMbps      int               `json:"down_mbps,omitempty"`
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Address       string            `json:"address"`
	Bind          string            `json:"bind"`
	EgressIP      string            `json:"egress_ip"`
	Pool          string            `json:"pool"`
	Excluded      []int             `json:"excluded"`
	NAT           []PortMap         `json:"nat"`
	Interfaces    []string          `json:"interfaces,omitempty"`
}
type PortMap struct {
	Port     int `json:"port"`
	External int `json:"external"`
}
type Mapping struct {
	Pool      string    `json:"pool,omitempty"`
	ExpiresAt int64     `json:"expires_at,omitempty"`
	Location  *Location `json:"location,omitempty"`
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Endpoint  string    `json:"endpoint"`
	Target    string    `json:"target"`
	Protocol  string    `json:"protocol"`
	Confirmed bool      `json:"confirmed"`
	Sources   []string  `json:"sources"`
}
type Template struct {
	FXPV3Options    *FXPV3Options `json:"fxp_v3_options,omitempty"`
	ListenFamily    string        `json:"listen_family,omitempty"`
	TargetFamily    string        `json:"target_family,omitempty"`
	AccessGroup     string        `json:"access_group,omitempty"`
	StreamProfile   string        `json:"stream_profile,omitempty"`
	FXPV3Transport  string        `json:"fxp_v3_transport,omitempty"`
	Carrier         string        `json:"carrier,omitempty"`
	EntryGroup      string        `json:"entry_group,omitempty"`
	ExitGroup       string        `json:"exit_group,omitempty"`
	GroupPath       *Path         `json:"group_path,omitempty"`
	ExternalProfile string        `json:"external_profile,omitempty"`
	WireGuard       string        `json:"wireguard,omitempty"`
	Policy          *ExitPolicy   `json:"policy,omitempty"`
	Transport       *Transport    `json:"transport,omitempty"`
	ID              string        `json:"id"`
	Name            string        `json:"name"`
	Driver          string        `json:"driver"`
	Protocol        string        `json:"protocol"`
	Paths           []Path        `json:"paths"`
	Allow           []string      `json:"allow"`
	Meter           bool          `json:"meter"`
	TransitMeter    bool          `json:"transit_meter"`
}
type Path struct {
	HopCandidates [][]string `json:"hop_candidates,omitempty"`
	Entry         string     `json:"entry"`
	Hops          []string   `json:"hops"`
	Mapping       string     `json:"mapping"`
}

// TargetPool contains the primary Service.Target followed by authorized
// alternatives. A nil pool preserves the original fixed destination.
type TargetPool struct {
	ProbeSeconds   int      `json:"probe_seconds,omitempty"`
	FailSeconds    int      `json:"fail_seconds,omitempty"`
	RecoverSeconds int      `json:"recover_seconds,omitempty"`
	NoFailback     bool     `json:"no_failback,omitempty"`
	KeepSessions   bool     `json:"keep_sessions,omitempty"`
	Strategy       string   `json:"strategy"`
	Addresses      []string `json:"addresses"`
}
type Service struct {
	NextStage     string         `json:"next_stage,omitempty"`
	ListenFamily  string         `json:"listen_family,omitempty"`
	TargetFamily  string         `json:"target_family,omitempty"`
	Self          *SelfRule      `json:"self,omitempty"`
	SharedQuota   *SharedQuota   `json:"shared_quota,omitempty"`
	GrantQuota    *SharedQuota   `json:"grant_quota,omitempty"`
	Targets       *TargetPool    `json:"targets,omitempty"`
	DestinationID string         `json:"destination_id,omitempty"`
	Groups        []string       `json:"groups,omitempty"`
	RestartToken  string         `json:"restart_token,omitempty"`
	Limits        *ServiceLimits `json:"limits,omitempty"`
	UpMbps        int            `json:"up_mbps,omitempty"`
	DownMbps      int            `json:"down_mbps,omitempty"`
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	TemplateID    string         `json:"template_id"`
	Target        string         `json:"target"`
	Owner         string         `json:"owner"`
	Port          int            `json:"port"`
	Disabled      bool           `json:"disabled"`
	WarnBytes     uint64         `json:"warn_bytes,omitempty"`
}
type Plan struct {
	// Private controller observations. Never accepted from an API catalog,
	// included in a public plan or copied to an unrelated Node.
	IXSources map[string][]string     `json:"-"`
	ManagedWG ManagedWGRoutes         `json:"-"`
	SelfHolds map[string]SelfPortHold `json:"-"`
	// Rehydrated from the billing ledger on every controller snapshot read.
	// Never accept these private holds from a catalog or send them to Nodes.
	EntryHolds map[string]EntryHold     `json:"-"`
	MeterPools map[string]SharedBinding `json:"-"`
	Listeners  []Listener               `json:"listeners"`
	Routes     []Route                  `json:"routes"`
	Order      []string                 `json:"order"`
	Changes    []string                 `json:"changes"`
}
type EntryHold struct {
	Owner string
	Ports map[string]EntryPort // entry node -> local and advertised tuple
}
type EntryPort struct {
	Port     int
	Endpoint string
}
type Route struct {
	RelayPaths  []RelayBranch `json:"relay_paths,omitempty"`
	Exits       []ExitBranch  `json:"exits,omitempty"`
	ServiceID   string        `json:"service_id"`
	Entry       string        `json:"entry"`
	Port        int           `json:"port"`
	Endpoint    string        `json:"endpoint"`
	Via         []string      `json:"via"`
	Target      string        `json:"target"`
	ListenerIDs []string      `json:"listener_ids"`
}

// FXPLink binds a private external runtime to one authorized exit.
// Key is attached only to a per-Node assignment, like Tunnel credentials.
const FXPRouteFeature = "fxp-v2-route-v1"

type FXPLink struct {
	V3Options   *FXPV3Options `json:"v3_options,omitempty"`
	Routed      bool          `json:"routed,omitempty"`
	Next        string        `json:"next,omitempty"`
	V3Transport string        `json:"v3_transport,omitempty"`
	LinkID      string        `json:"link_id"`
	Protocol    string        `json:"protocol"`
	Endpoint    string        `json:"endpoint,omitempty"`
	Key         string        `json:"key,omitempty"`
}

func FXPDriver(driver string) bool {
	switch driver {
	case "fxp-v1", "fxp-v2udp", "fxp-v3":
		return true
	}
	return false
}

type Listener struct {
	Native          *NativeRoute    `json:"native_route,omitempty"`
	GroupReceiver   bool            `json:"group_receiver,omitempty"`
	StageEdges      []StageEdge     `json:"stage_edges,omitempty"`
	FXPRelayNext    string          `json:"fxp_relay_next,omitempty"`
	DrainService    string          `json:"drain_service,omitempty"`
	ListenFamily    string          `json:"listen_family,omitempty"`
	TargetFamily    string          `json:"target_family,omitempty"`
	AccessGroup     string          `json:"access_group,omitempty"`
	AccessRevision  string          `json:"access_revision,omitempty"`
	Stream          *StreamLink     `json:"stream,omitempty"`
	FXPAlternates   []FXPLink       `json:"fxp_alternates,omitempty"`
	WGVersion       uint64          `json:"wireguard_revision,omitempty"`
	Shared          []SharedBinding `json:"shared,omitempty"`
	SelfTargets     *SelfDialPolicy `json:"self_targets,omitempty"`
	RelayPaths      []RelayPath     `json:"relay_paths,omitempty"`
	ExternalProfile string          `json:"external_profile,omitempty"`
	FXP             *FXPLink        `json:"fxp,omitempty"`
	RelayHop        bool            `json:"relay_hop,omitempty"`
	Targets         *TargetPool     `json:"targets,omitempty"`
	RelayChain      []Tunnel        `json:"relay_chain,omitempty"`
	WireGuard       string          `json:"wireguard,omitempty"`
	Strategy        string          `json:"strategy,omitempty"`
	Alternatives    []Tunnel        `json:"alternatives,omitempty"`
	Transport       *Transport      `json:"transport,omitempty"`
	RestartToken    string          `json:"restart_token,omitempty"`
	NodeLimits      *NodeLimits     `json:"node_limits,omitempty"`
	Limits          *ServiceLimits  `json:"limits,omitempty"`
	NodeUpMbps      int             `json:"node_up_mbps,omitempty"`
	NodeDownMbps    int             `json:"node_down_mbps,omitempty"`
	UpMbps          int             `json:"up_mbps,omitempty"`
	DownMbps        int             `json:"down_mbps,omitempty"`
	ID              string          `json:"id"`
	NodeID          string          `json:"node_id"`
	Driver          string          `json:"driver"`
	Bind            string          `json:"bind"`
	Target          string          `json:"target"`
	Protocol        string          `json:"protocol"`
	Port            int             `json:"port"`
	Allow           []string        `json:"allow"`
	Meter           bool            `json:"meter"`
	ServiceID       string          `json:"service_id"`
	Role            string          `json:"role"`
	Tunnel          *Tunnel         `json:"tunnel,omitempty"`
}

// Tunnel credentials only travel on authenticated Node sessions.
type Tunnel struct {
	Carrier    string   `json:"carrier,omitempty"`
	RelayID    string   `json:"relay_id,omitempty"`
	Protocol   string   `json:"protocol,omitempty"`
	Endpoint   string   `json:"endpoint,omitempty"`
	Username   string   `json:"username,omitempty"`
	Password   string   `json:"password,omitempty"`
	CA         string   `json:"ca,omitempty"`
	Cert       string   `json:"cert,omitempty"`
	Key        string   `json:"key,omitempty"`
	ServerName string   `json:"server_name,omitempty"`
	Targets    []string `json:"targets,omitempty"`
}
type Counter struct {
	ID         string `json:"id"`
	RX         uint64 `json:"rx"`
	TX         uint64 `json:"tx"`
	Epoch      string `json:"epoch"`
	Incomplete bool   `json:"incomplete,omitempty"`
	// Retired counters may outlive their assignment. Keep attribution local.
	Role      string `json:"-"`
	ServiceID string `json:"-"`
}
