// Package spec defines the versioned API shared by the planner, controller and Nodes.
package spec

type Catalog struct {
	Nodes     []Node     `json:"nodes"`
	Mappings  []Mapping  `json:"mappings"`
	Templates []Template `json:"templates"`
	Services  []Service  `json:"services"`
}

type Node struct {
	UpMbps     int       `json:"up_mbps,omitempty"`
	DownMbps   int       `json:"down_mbps,omitempty"`
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Address    string    `json:"address"`
	Bind       string    `json:"bind"`
	EgressIP   string    `json:"egress_ip"`
	Pool       string    `json:"pool"`
	Excluded   []int     `json:"excluded"`
	NAT        []PortMap `json:"nat"`
	Interfaces []string  `json:"interfaces,omitempty"`
}
type PortMap struct {
	Port     int `json:"port"`
	External int `json:"external"`
}
type Mapping struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Endpoint  string   `json:"endpoint"`
	Target    string   `json:"target"`
	Protocol  string   `json:"protocol"`
	Confirmed bool     `json:"confirmed"`
	Sources   []string `json:"sources"`
}
type Template struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Driver       string   `json:"driver"`
	Protocol     string   `json:"protocol"`
	Paths        []Path   `json:"paths"`
	Allow        []string `json:"allow"`
	Meter        bool     `json:"meter"`
	TransitMeter bool     `json:"transit_meter"`
}
type Path struct {
	Entry   string   `json:"entry"`
	Hops    []string `json:"hops"`
	Mapping string   `json:"mapping"`
}
type Service struct {
	UpMbps     int    `json:"up_mbps,omitempty"`
	DownMbps   int    `json:"down_mbps,omitempty"`
	ID         string `json:"id"`
	Name       string `json:"name"`
	TemplateID string `json:"template_id"`
	Target     string `json:"target"`
	Owner      string `json:"owner"`
	Port       int    `json:"port"`
	Disabled   bool   `json:"disabled"`
	WarnBytes  uint64 `json:"warn_bytes,omitempty"`
}
type Plan struct {
	Listeners []Listener `json:"listeners"`
	Routes    []Route    `json:"routes"`
	Order     []string   `json:"order"`
	Changes   []string   `json:"changes"`
}
type Route struct {
	ServiceID   string   `json:"service_id"`
	Entry       string   `json:"entry"`
	Port        int      `json:"port"`
	Endpoint    string   `json:"endpoint"`
	Via         []string `json:"via"`
	Target      string   `json:"target"`
	ListenerIDs []string `json:"listener_ids"`
}
type Listener struct {
	NodeUpMbps   int      `json:"node_up_mbps,omitempty"`
	NodeDownMbps int      `json:"node_down_mbps,omitempty"`
	UpMbps       int      `json:"up_mbps,omitempty"`
	DownMbps     int      `json:"down_mbps,omitempty"`
	ID           string   `json:"id"`
	NodeID       string   `json:"node_id"`
	Driver       string   `json:"driver"`
	Bind         string   `json:"bind"`
	Target       string   `json:"target"`
	Protocol     string   `json:"protocol"`
	Port         int      `json:"port"`
	Allow        []string `json:"allow"`
	Meter        bool     `json:"meter"`
	ServiceID    string   `json:"service_id"`
	Role         string   `json:"role"`
	Tunnel       *Tunnel  `json:"tunnel,omitempty"`
}

// Tunnel credentials only travel on authenticated Node sessions.
type Tunnel struct {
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
	ID    string `json:"id"`
	RX    uint64 `json:"rx"`
	TX    uint64 `json:"tx"`
	Epoch string `json:"epoch"`
}
