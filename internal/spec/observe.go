package spec

import (
	"errors"
	"math"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// Resources is a Node's latest host sample. A nil percentage or count means
// unavailable; zero remains a valid reading. Addresses are interface addresses.
type Resources struct {
	Primary           *PrimaryAddresses `json:"primary,omitempty"`
	AppliedGeneration int64             `json:"applied_generation,omitempty"`
	SampledAt         time.Time         `json:"sampled_at"`
	CPU               *float64          `json:"cpu,omitempty"`
	Memory            *float64          `json:"memory,omitempty"`
	MemoryBytes       uint64            `json:"memory_bytes,omitempty"`
	Disk              *float64          `json:"disk,omitempty"`
	DiskBytes         uint64            `json:"disk_bytes,omitempty"`
	Load              [3]float64        `json:"load"`
	HasLoad           bool              `json:"has_load,omitempty"`
	TCP               *uint64           `json:"tcp,omitempty"`
	UDP               *uint64           `json:"udp,omitempty"`
	Uptime            uint64            `json:"uptime,omitempty"`
	Addresses         []string          `json:"addresses,omitempty"`
	Public            []string          `json:"public,omitempty"`
	Speed             bool              `json:"speed_v2,omitempty"`
	Chain             bool              `json:"chain,omitempty"`
	ProbePort         int               `json:"probe_port,omitempty"`
	LinuxTools        *LinuxTools       `json:"linux_tools,omitempty"`
}

// LinuxTools reports local executable discovery only. No command is run.
type LinuxTools struct {
	Builtin      bool `json:"builtin,omitempty"`
	Traceroute   bool `json:"traceroute"`
	MTR          bool `json:"mtr"`
	TraceEnabled bool `json:"trace_enabled,omitempty"`
}

// TraceBinding binds a one-shot route diagnostic to an applied assignment.
type TraceBinding struct {
	Addresses  string `json:"addresses,omitempty"`
	Generation int64  `json:"generation"`
	Operation  string `json:"operation"`
	Node       string `json:"node"`
	Listener   string `json:"listener"`
}

const TraceOutputLimit = 8192
const TraceFeature = "observe-trace-v1"
const RouteProbeFeature = "observe-route-v1"

// TraceEndpoint returns only a deterministic forward edge. A chained entry
// can dial its first relay directly, never the selected exit behind it.
func (l Listener) TraceEndpoint(nextID string) string {
	if l.Driver == "external" || l.ExternalProfile != "" || l.WireGuard != "" || l.RelayHop || nextID == "" || (l.Role != "entry" && l.Role != "transit") {
		return ""
	}
	if l.Native != nil && l.Role == "entry" {
		for _, br := range l.Native.Branches {
			if br.Mapping == "" && br.ListenerID == nextID {
				return br.Endpoint
			}
		}
		return ""
	}
	if len(l.RelayChain) > 0 {
		first := l.RelayChain[0]
		if l.Role == "entry" && first.RelayID == nextID && (l.Strategy == "chain-fixed" || l.Strategy == "chain-failover" || l.Strategy == "chain-round_robin" || l.Strategy == "chain-latency" || l.Strategy == "chain-random" || l.Strategy == "chain-ip_hash") {
			return first.Endpoint
		}
		return ""
	}
	if l.Role == "entry" && l.FXP != nil && l.FXP.Routed {
		if l.FXP.Next == nextID {
			return l.FXP.Endpoint
		}
		for _, v := range l.FXPAlternates {
			if v.Next == nextID {
				return v.Endpoint
			}
		}
		return ""
	}
	if l.Strategy != "" || len(l.Alternatives) != 0 {
		return ""
	}
	if l.FXP != nil {
		if l.FXP.LinkID == nextID && l.Role == "entry" {
			return l.FXP.Endpoint
		}
		return ""
	}
	if l.Tunnel == nil {
		return l.Target
	}
	if l.Tunnel.RelayID == nextID {
		return l.Tunnel.Endpoint
	}
	return ""
}

// ProbeCommand is only delivered over the authenticated management channel.
// It carries a listener reference so the Node can verify its own active route.
type ProbeCommand struct {
	// Only a receiver holding this recent IX lease can use its temporary port.
	IXLease      string `json:"ix_lease,omitempty"`
	VerifiedPort bool   `json:"-"`
	// LocalProbePort is filled by this Node only, never by a network peer.
	LocalProbePort *int `json:"-"`
	// Hint is intersected with DNS results on the sending node.
	DialIP     string           `json:"dial_ip,omitempty"`
	DialFamily string           `json:"dial_family,omitempty"`
	Datagram   *DatagramBinding `json:"datagram,omitempty"`
	Speed      *SpeedBinding    `json:"speed,omitempty"`
	Trace      *TraceBinding    `json:"trace,omitempty"`
	ID         string           `json:"id"`
	Kind       string           `json:"kind"`
	ListenerID string           `json:"listener_id"`
	Endpoint   string           `json:"endpoint,omitempty"`
	NextPort   int              `json:"next_port,omitempty"`
	NextSecret string           `json:"next_secret,omitempty"`
	Receive    bool             `json:"receive,omitempty"`
	Port       int              `json:"port,omitempty"`
	Peer       string           `json:"peer,omitempty"`
	Secret     string           `json:"secret,omitempty"`
	Expires    time.Time        `json:"expires"`
}

type ProbeResult struct {
	Datagram *DatagramMeasurement `json:"datagram,omitempty"`
	Output   string               `json:"output,omitempty"`
	ID       string               `json:"id"`
	Status   string               `json:"status"`
	Error    string               `json:"error,omitempty"`
	Attempts int                  `json:"attempts,omitempty"`
	Received int                  `json:"received,omitempty"`
	Average  float64              `json:"average_ms,omitempty"`
	Min      float64              `json:"min_ms,omitempty"`
	Max      float64              `json:"max_ms,omitempty"`
	Upload   *Throughput          `json:"upload,omitempty"`
	Download *Throughput          `json:"download,omitempty"`
}

type Throughput struct {
	Samples []SpeedSample `json:"samples,omitempty"`
	Bytes   int64         `json:"bytes"`
	Seconds float64       `json:"seconds"`
	Mbps    float64       `json:"mbps"`
	Loss    float64       `json:"loss_pct"`
	Jitter  float64       `json:"jitter_ms"`
}

// SpeedFeature is negotiated through the management channel. Neither a
// custom budget nor partial reports may be sent to a v1 peer.
const (
	SpeedFeature    = "observe-speed-v2"
	SpeedPacketSize = 1200
	MaxSpeedSamples = 128
)

type SpeedProfile struct {
	Mbps    float64 `json:"mbps"`
	Seconds int     `json:"seconds"`
}

// A nil profile is exactly the v1 transfer, even between two v2 Nodes.
// Volume is derived independently at each end, never supplied by a client.
func (p *SpeedProfile) Budget(kind string) (bytes, bytesPerSecond int, err error) {
	udp := kind == "udp-rate" || kind == "udp-chain-rate"
	if !udp && kind != "tcp-rate" && kind != "tcp-chain-rate" {
		return 0, 0, errors.New("负载设置仅适用于带宽测试")
	}
	if p == nil {
		if udp {
			return 1000 * SpeedPacketSize, 1000 * SpeedPacketSize, nil
		}
		return 8 << 20, 12500000, nil
	}
	if p.Seconds < 1 || p.Seconds > 30 || p.Mbps < 1 || p.Mbps > 500 || math.Round(p.Mbps*10) != p.Mbps*10 || udp && p.Mbps > 50 {
		return 0, 0, errors.New("每方向限 1–30 秒，TCP 速率 1–500、UDP 速率 1–50 Mbit/s，最多一位小数")
	}
	bytesPerSecond = int(math.Round(p.Mbps*10)) * 12500
	bytes = bytesPerSecond * p.Seconds
	if udp {
		bytes -= bytes % SpeedPacketSize
	}
	if bytes > 128<<20 {
		return 0, 0, errors.New("每方向最多 128 MiB，请降低速率或缩短时长")
	}
	return bytes, bytesPerSecond, nil
}

// SpeedBinding ties the measurement to the local assignment and, where
// applicable, the immediate downstream listener. It stays off the admin API.
type SpeedBinding struct {
	ExtraPeers   []string      `json:"extra_peers,omitempty"`
	Generation   int64         `json:"generation"`
	Operation    string        `json:"operation"`
	NextListener string        `json:"next_listener,omitempty"`
	Profile      *SpeedProfile `json:"profile,omitempty"`
}

// SpeedSample is a cumulative local receive counter. It uses monotonic time
// relative to this direction's start, independent of clock skew across hosts.
type SpeedSample struct {
	ElapsedUS int64 `json:"elapsed_us"`
	Bytes     int64 `json:"bytes"`
}

func (l Listener) SpeedAllowed() bool {
	return l.Driver != "external" && l.ExternalProfile == "" && l.WireGuard == "" &&
		!strings.HasPrefix(l.Strategy, "reverse") && (l.Role == "entry" || l.Role == "transit")
}

// SpeedEndpoint only accepts a direct neighbor. Tunnel.Targets on a terminal
// GOST exit are business destinations and can never be used here.
func (l Listener) SpeedEndpoint(next, endpoint string) bool {
	if !l.SpeedAllowed() || endpoint == "" || next == "" || next == l.ID {
		return false
	}
	if l.Native != nil && l.Role == "entry" {
		return l.TraceEndpoint(next) == endpoint
	}
	if l.StageEndpoint(next, endpoint) {
		return true
	}
	if l.FXP != nil {
		if l.FXP.Routed {
			return l.Role == "entry" && (l.FXP.Next == next && l.FXP.Endpoint == endpoint || slices.ContainsFunc(l.FXPAlternates, func(v FXPLink) bool { return v.Next == next && v.Endpoint == endpoint }))
		}
		return l.Role == "entry" && l.FXP.LinkID == next && l.FXP.Endpoint == endpoint
	}
	if l.RelayHop {
		return l.Role == "transit" && l.Tunnel != nil && l.Tunnel.Protocol == "tcp" && l.Tunnel.Endpoint == "" && slices.Contains(l.Tunnel.Targets, endpoint)
	}
	matches := func(t Tunnel) bool { return t.RelayID == next && t.Endpoint == endpoint }
	if len(l.RelayChain) > 0 {
		return l.Role == "entry" && (matches(l.RelayChain[0]) || slices.ContainsFunc(l.RelayPaths, func(path RelayPath) bool {
			return len(path.RelayChain) > 0 && matches(path.RelayChain[0])
		}))
	}
	if l.Tunnel != nil {
		return l.Role == "entry" && (matches(*l.Tunnel) || slices.ContainsFunc(l.Alternatives, matches))
	}
	return l.Strategy == "" && l.Target == endpoint
}

func (l Listener) SpeedSource(peer string) bool {
	ip, e := netip.ParseAddr(peer)
	if e != nil || ip.Zone() != "" || ip.Is4In6() || (!ip.IsGlobalUnicast() && !ip.IsLoopback()) || !l.SpeedAllowed() || l.Role != "transit" && !(l.Role == "entry" && l.GroupReceiver && strings.HasPrefix(l.ServiceID, "ha-fg-")) {
		return false
	}
	return slices.ContainsFunc(l.Allow, func(s string) bool {
		p, e := netip.ParsePrefix(s)
		return e == nil && p.Contains(ip) && (!l.GroupReceiver || p.IsSingleIP())
	})
}
