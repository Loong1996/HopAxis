package spec

// HoldHeader lets a node opt in to a liveness-only reply on divergent
// snapshots. A legacy node needs an HTTP error to retain its local policy.
const HoldHeader = "X-HopAxis-Hold-Policy"

// Generation increases monotonically across failed changes and compensations.
type Assignment struct {
	Host         *HostPermit   `json:"host_permit,omitempty"`
	AccessGroups []AccessGroup `json:"access_groups,omitempty"`
	// Resolved from the compact controller-side assignment head only.
	AccessNames string     `json:"-"`
	Operation   string     `json:"operation"`
	Generation  int64      `json:"generation"`
	Revision    int64      `json:"revision"`
	Listeners   []Listener `json:"listeners"`
}
type Enrollment struct {
	Address string `json:"address,omitempty"`
	Name    string `json:"name,omitempty"`
	ID      string `json:"id"`
	Token   string `json:"token"`
	CSR     []byte `json:"csr"`
}
type Batch struct {
	ID    string  `json:"id"`
	Usage []Usage `json:"usage"`
}
type Report struct {
	Settings         *NodeSettingsReceipt   `json:"node_settings,omitempty"`
	Download         *DownloadProgress      `json:"download,omitempty"`
	Flows            *FlowReport            `json:"flows,omitempty"`
	IX               *IXReport              `json:"ix_probe,omitempty"`
	Queue            *UsageQueue            `json:"usage_queue,omitempty"`
	PublicExit       *PublicExitSample      `json:"public_exit,omitempty"`
	AccessDigest     string                 `json:"access_digest,omitempty"`
	Carrier          *CarrierResult         `json:"carrier_check,omitempty"`
	Power            *PowerReport           `json:"power,omitempty"`
	Ingress          *IngressReceipt        `json:"ingress,omitempty"`
	Support          *SupportReceipt        `json:"support,omitempty"`
	HealthChecks     *HealthReport          `json:"health_checks,omitempty"`
	ManagedWG        *ManagedWGReceipt      `json:"managed_wg,omitempty"`
	EntryGate        string                 `json:"entry_gate,omitempty"`
	SharedUsage      []SharedSample         `json:"shared_usage,omitempty"`
	Kernels          *KernelReport          `json:"kernels,omitempty"`
	ManagementRelay  *ManagementRelayReport `json:"management_relay,omitempty"`
	ExternalServices *ExternalServiceReport `json:"external_services,omitempty"`
	Sources          *SourceReport          `json:"sources,omitempty"`
	AccountLimits    *AccountReport         `json:"account_limits,omitempty"`
	Plugin           *PluginReceipt         `json:"plugin,omitempty"`
	Maintenance      *MaintenanceReceipt    `json:"maintenance,omitempty"`
	Probe            *ProbeResult           `json:"probe,omitempty"`
	Operation        string                 `json:"operation"`
	Status           NodeStatus             `json:"status"`
	Applied          int64                  `json:"applied"`
	Rejected         int64                  `json:"rejected"`
	Batch            *Batch                 `json:"batch,omitempty"`
}
type Reply struct {
	Audit           *AuditLease            `json:"audit,omitempty"`
	Secure          *SecureSelection       `json:"secure_link,omitempty"`
	Settings        *NodeSettingsCommand   `json:"node_settings,omitempty"`
	SettingsAck     string                 `json:"node_settings_ack,omitempty"`
	Flows           *FlowRequest           `json:"flows,omitempty"`
	IX              *IXCommand             `json:"ix_probe,omitempty"`
	OfflinePolicy   *OfflinePolicy         `json:"offline_policy,omitempty"`
	IngressHost     *HostPermit            `json:"ingress_host,omitempty"`
	AccessDNS       *AccessDNS             `json:"access_dns,omitempty"`
	Carrier         *CarrierCommand        `json:"carrier_check,omitempty"`
	Power           *PowerChallenge        `json:"power,omitempty"`
	Ingress         *IngressCommand        `json:"ingress,omitempty"`
	Support         *SupportRequest        `json:"support,omitempty"`
	SupportAck      string                 `json:"support_ack,omitempty"`
	HealthChecks    *HealthCommand         `json:"health_checks,omitempty"`
	ManagedWG       *ManagedWGCommand      `json:"managed_wg,omitempty"`
	ManagedWGAck    *ManagedWGReceipt      `json:"managed_wg_ack,omitempty"`
	EntryGate       *EntryGate             `json:"entry_gate,omitempty"`
	SharedLeases    []SharedLease          `json:"shared_leases,omitempty"`
	Communication   *Communication         `json:"communication,omitempty"`
	Kernels         *KernelReply           `json:"kernels,omitempty"`
	ManagementRelay *ManagementRelayConfig `json:"management_relay,omitempty"`
	// A stale controller may record liveness, but cannot consume receipts.
	Diverged      bool           `json:"diverged,omitempty"`
	Sources       *SourcePolicy  `json:"sources,omitempty"`
	AccountLimits []AccountLimit `json:"account_limits,omitempty"`
	NativeTCPDown []string       `json:"native_tcp_down,omitempty"`
	StopNative    []string       `json:"stop_native,omitempty"`
	BlockedRelays []string       `json:"blocked_relays,omitempty"`

	Plugin         *PluginReply  `json:"plugin,omitempty"`
	Maintenance    *Maintenance  `json:"maintenance,omitempty"`
	MaintenanceAck string        `json:"maintenance_ack,omitempty"`
	Features       []string      `json:"features,omitempty"`
	Probe          *ProbeCommand `json:"probe,omitempty"`
	ProbeAck       string        `json:"probe_ack,omitempty"`
	Target         *Assignment   `json:"target,omitempty"`
	Interfaces     []string      `json:"interfaces"`
	Ack            string        `json:"ack,omitempty"`
}
