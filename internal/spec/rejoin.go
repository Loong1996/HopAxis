package spec

// Rejoin never carries a panel password, a password hash, or a TOTP
// secret. Only the original authenticated link delivers a node's own key.
const RejoinPath = "/api/v2/node/rejoin"

type Escrow struct {
	Version string `json:"version"`
	Salt    string `json:"salt"`
	Ticket  string `json:"ticket"`
	Key     string `json:"key"`
}
type EscrowSync struct {
	Version string          `json:"version"`
	Held    bool            `json:"held,omitempty"`
	Ports   []RecoveredPort `json:"ports,omitempty"`
}
type RecoveredPort struct {
	Role     string `json:"role"`
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
}
type Rejoin struct {
	Window string `json:"window,omitempty"`
	Salt   string `json:"salt,omitempty"`
	Ticket string `json:"ticket,omitempty"`
	Proof  string `json:"proof,omitempty"`
}
type RejoinReply struct {
	Window  string `json:"window"`
	Pin     string `json:"pin"`
	Expires int64  `json:"expires"`
	Grant   string `json:"grant,omitempty"`
}
type RejoinProof struct {
	CSR       []byte
	Signature []byte
	Challenge string
	Ports     []RecoveredPort
}
type RejoinGrant struct {
	Cert      string
	Challenge string
}

func RejoinScope(window, pin string) string { return "HopAxis/rejoin/v1/" + window + "/" + pin }
