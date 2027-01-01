package spec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

// CommunicationFeature is advertised as a capability string during the original
// exchange. A strict old decoder never sees new request fields before negotiation.
const CommunicationFeature = "pulse-v1"
const (
	LiveLease       = 12 * time.Second
	StreamKeepAlive = 25 * time.Second
	StreamSilence   = 37 * time.Second
)

// Intervals are in seconds. They do not extend the deadlines of tasks, leases,
// certificate renewals, quota control, or dispatch decisions.
type CommunicationPolicy struct {
	Mode      string `json:"mode"`
	PollOnly  bool   `json:"poll_only,omitempty"`
	Heartbeat int    `json:"heartbeat"`
	Idle      int    `json:"idle"`
	IdleAfter int    `json:"idle_after"`
	Reconcile int    `json:"reconcile"`
	Inventory int    `json:"inventory"`
	Resources int    `json:"resources"`
	Meter     int    `json:"meter"`
	Usage     int    `json:"usage"`
	IdleUsage int    `json:"idle_usage"`
}

// Resolve normalizes presets on the server. Clients validate the resolved
// policy again so a custom interval cannot lengthen time-critical feedback.
func (p CommunicationPolicy) Resolve() (CommunicationPolicy, error) {
	q := CommunicationPolicy{Mode: p.Mode, PollOnly: p.PollOnly, Heartbeat: 5, Idle: 10, IdleAfter: 60, Reconcile: 300, Inventory: 600, Resources: 60, Meter: 30, Usage: 60, IdleUsage: 300}
	switch p.Mode {
	case "legacy":
		q.PollOnly = true
		fallthrough
	case "realtime":
		q.Heartbeat, q.Idle, q.Resources, q.Meter, q.Usage, q.IdleUsage = 2, 2, 2, 10, 30, 30
	case "balanced":
		q.Idle, q.IdleUsage = 5, 60
	case "save":
		q.Heartbeat, q.Meter, q.IdleUsage = 10, 60, 60
	case "adaptive":
	case "custom":
		q = p
		if q.Heartbeat < 2 || q.Heartbeat > 10 || q.Idle < q.Heartbeat || q.Idle > 10 || q.IdleAfter < 15 || q.IdleAfter > 600 ||
			q.Reconcile < 30 || q.Reconcile > 300 || q.Inventory < 60 || q.Inventory > 600 || q.Resources < 2 || q.Resources > 60 ||
			q.Meter < 5 || q.Meter > 60 || q.Usage < 5 || q.Usage > 60 || q.IdleUsage < q.Usage || q.IdleUsage > 300 {
			return CommunicationPolicy{}, errors.New("自定义周期超出允许范围，空闲周期不能短于活跃周期")
		}
	default:
		return CommunicationPolicy{}, errors.New("未知的节点通信模式")
	}
	return q, nil
}

// Communication is a lease-free scheduling hint except for Live. Live must
// expire locally even if the controller disappears or the viewer logs out.
type Communication struct {
	Policy       CommunicationPolicy `json:"policy"`
	Billing      bool                `json:"billing,omitempty"`
	Priority     bool                `json:"priority,omitempty"`
	Live         bool                `json:"live,omitempty"`
	LiveServices []string            `json:"live_services,omitempty"`
}

// Pulse carries only changes against the last authenticated baseline. Nil
// fields retain prior values. A nonnil baseline replaces all its fields,
// including explicit clears. Receipts, commands and leases are never cached.
type Pulse struct {
	Queue           *UsageQueue       `json:"q,omitempty"`
	Configuration   string            `json:"c,omitempty"`
	Boot            string            `json:"b"`
	Applied         int64             `json:"g"`
	Known           string            `json:"k,omitempty"`
	Base            *PulseBase        `json:"s,omitempty"`
	Delta           *Report           `json:"d,omitempty"`
	Rates           *RateSample       `json:"r,omitempty"`
	Resources       *Resources        `json:"m,omitempty"`
	KernelChecked   *time.Time        `json:"i,omitempty"`
	ExternalChecked bool              `json:"x,omitempty"`
	Usage           *UsageDelta       `json:"u,omitempty"`
	Traffic         *ManagementSample `json:"t,omitempty"`
	Receipt         *DeliveryReceipt  `json:"a,omitempty"`
	Live            []LiveSample      `json:"l,omitempty"`
	Reconcile       bool              `json:"f,omitempty"`
}
type PulseBase struct {
	CPUModel  string     `json:"cpu_model,omitempty"`
	Operation string     `json:"o,omitempty"`
	Status    NodeStatus `json:"s"`
}
type RateSample struct {
	At int64  `json:"at"`
	RX uint64 `json:"rx"`
	TX uint64 `json:"tx"`
}

// DeliveryReceipt is diagnostic evidence only. The operation, generation
// and status in the regular report are required to advance a job.
type DeliveryReceipt struct {
	Event    uint64 `json:"event"`
	Notified int64  `json:"notified_ms"`
	Fetched  int64  `json:"fetched_ms"`
	Applied  int64  `json:"applied_ms"`
}
type LiveSample struct {
	Service    string `json:"s"`
	RX         uint64 `json:"r"`
	TX         uint64 `json:"t"`
	At         int64  `json:"at"`
	Incomplete bool   `json:"gap,omitempty"`
}
type BytePair struct {
	In  uint64 `json:"rx"`
	Out uint64 `json:"tx"`
}
type ManagementBytes struct {
	App        BytePair `json:"application"`
	Wire       BytePair `json:"wire"`
	Requests   uint64   `json:"requests"`
	Batches    uint64   `json:"batches"`
	Events     uint64   `json:"events"`
	Reconnects uint64   `json:"reconnects"`
	Retries    uint64   `json:"retries"`
	MeterBytes uint64   `json:"meter_bytes"`
	SSEBytes   uint64   `json:"sse_bytes"`
}
type ManagementSample struct {
	Mode        string              `json:"mode,omitempty"`
	Relays      map[string]BytePair `json:"relays,omitempty"`
	Day         string              `json:"day"`
	Today       ManagementBytes     `json:"today"`
	Month       ManagementBytes     `json:"month"`
	Since       int64               `json:"since"`
	At          int64               `json:"at"`
	Interval    int                 `json:"interval"`
	Idle        bool                `json:"idle,omitempty"`
	Stream      string              `json:"stream"`
	Reason      string              `json:"reason,omitempty"`
	Protocol    string              `json:"protocol,omitempty"`
	ReconnectMS int64               `json:"reconnect_ms,omitempty"`
}

// StableReply is the complete allow-list for response reuse. In particular
// an old task, quota grant, receipt or source-capture policy cannot be replayed
// merely because a response body was omitted.
const SecureFeature = "secure-link-v1"
const SecureCheckPath = "/api/v2/node/link-check"

type SecureSelection struct {
	Version int64  `json:"version"`
	Address string `json:"address"`
}
type SecureProbe struct {
	Version int64  `json:"version"`
	Nonce   string `json:"nonce"`
}
type StableReply struct {
	Audit         *AuditLease      `json:"audit,omitempty"`
	Secure        *SecureSelection `json:"secure_link,omitempty"`
	Features      []string         `json:"features,omitempty"`
	Interfaces    []string         `json:"interfaces"`
	NativeTCPDown []string         `json:"native_tcp_down,omitempty"`
	StopNative    []string         `json:"stop_native,omitempty"`
	BlockedRelays []string         `json:"blocked_relays,omitempty"`
	Communication *Communication   `json:"communication,omitempty"`
	OfflinePolicy *OfflinePolicy   `json:"offline_policy,omitempty"`
}

func (r *Reply) Stable() StableReply {
	return StableReply{r.Audit, r.Secure, r.Features, r.Interfaces, r.NativeTCPDown, r.StopNative, r.BlockedRelays, r.Communication, r.OfflinePolicy}
}
func (r *Reply) SetStable(stable StableReply) {
	r.Audit = stable.Audit
	r.Secure = stable.Secure
	r.Features, r.Interfaces, r.BlockedRelays, r.Communication = stable.Features, stable.Interfaces, stable.BlockedRelays, stable.Communication
	r.OfflinePolicy = stable.OfflinePolicy
	r.NativeTCPDown = stable.NativeTCPDown
	r.StopNative = stable.StopNative
}
func (s StableReply) Digest() string {
	b, _ := json.Marshal(s)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:12])
}

type PulseReply struct {
	Changed *StableReply `json:"s,omitempty"`
	Delta   *Reply       `json:"d,omitempty"`
}

// UsageDelta removes repeated node, day and column names while preserving
// record order. Expansion must reproduce the exact JSON digest of the outbox.
type UsageDelta struct {
	ID   string        `json:"id"`
	Day  string        `json:"day"`
	Rows []UsageChange `json:"rows"`
}
type UsageChange struct {
	Day        string `json:"d,omitempty"`
	Role       string `json:"k"`
	Service    string `json:"s,omitempty"`
	Listener   string `json:"l"`
	RX         uint64 `json:"r,omitempty"`
	TX         uint64 `json:"t,omitempty"`
	Incomplete bool   `json:"i,omitempty"`
}

func CompactUsage(b *Batch) *UsageDelta {
	if b == nil {
		return nil
	}
	u := &UsageDelta{ID: b.ID, Rows: make([]UsageChange, 0, len(b.Usage))}
	for i, x := range b.Usage {
		if i == 0 {
			u.Day = x.Day
		}
		d := x.Day
		if d == u.Day {
			d = ""
		}
		u.Rows = append(u.Rows, UsageChange{d, x.Role, x.ServiceID, x.ListenerID, x.RX, x.TX, x.Incomplete})
	}
	return u
}
func (u *UsageDelta) Expand(node string) *Batch {
	if u == nil {
		return nil
	}
	b := &Batch{ID: u.ID, Usage: make([]Usage, 0, len(u.Rows))}
	for _, x := range u.Rows {
		d := x.Day
		if d == "" {
			d = u.Day
		}
		b.Usage = append(b.Usage, Usage{Day: d, NodeID: node, Role: x.Role, ServiceID: x.Service, ListenerID: x.Listener, RX: x.RX, TX: x.TX, Incomplete: x.Incomplete})
	}
	return b
}

// ResourceInventory extracts only the fields that can be reused until a
// fresh local check changes them. Timed measurements carry their own clock.
func ResourceInventory(r *Resources) *Resources {
	if r == nil {
		return nil
	}
	out := &Resources{}
	MergeResourceInventory(out, r)
	return out
}
func MergeResourceInventory(out, inventory *Resources) {
	if inventory == nil {
		inventory = &Resources{}
	}
	out.MemoryBytes, out.DiskBytes = inventory.MemoryBytes, inventory.DiskBytes
	out.Primary, out.Addresses, out.Public = inventory.Primary, inventory.Addresses, inventory.Public
	out.Speed, out.Chain, out.ProbePort = inventory.Speed, inventory.Chain, inventory.ProbePort
	out.LinuxTools = inventory.LinuxTools
	out.AppliedGeneration = inventory.AppliedGeneration
}

// ConfigurationDigest is used only at explicit reconciliation boundaries.
// It includes the exact assignment that was persisted on both ends, never
// credentials in clear text or the contents of a different Node's catalog.
func ConfigurationDigest(a Assignment) string {
	// The per-delivery host signature is minted after reading the controller
	// snapshot. A restart or a renewed signature must not change its identity.
	// Every listener field remains covered, including all network rules.
	a.Host = nil
	b, err := json.Marshal(a)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
