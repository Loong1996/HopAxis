// Package hostguard contains only the bounded messages for a local adapter.
// No credential, network endpoint or command can be supplied by a claimant.
package hostguard

import (
	"encoding/hex"
	"net/netip"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const Recovery = "local-address-v1"
const Conntrack = "source-conntrack-v1"

type Order struct {
	Operation string `json:"operation"`
	RequestID string `json:"request_id"`
	Instance  string `json:"instance"`
	Previous  string `json:"previous"`
}
type Answer struct {
	RequestID string `json:"request_id"`
	State     string `json:"state"`
	Address   string `json:"address,omitempty"`
	Charged   bool   `json:"charged"`
}
type Poll struct {
	Node   string  `json:"node"`
	Permit string  `json:"permit"`
	Result *Answer `json:"result,omitempty"`
}
type Claim struct {
	Node     string `json:"node"`
	Executor string `json:"executor"`
	Permit   string `json:"permit"`
	Expires  int64  `json:"expires"`
	Order    *Order `json:"order,omitempty"`
	Received string `json:"received,omitempty"`
}

func Digest(v string) bool {
	_, e := hex.DecodeString(v)
	return len(v) == 64 && e == nil
}
func (a Answer) Valid(o Order) bool {
	if a.RequestID != o.RequestID || !spec.HealthIP(o.Previous) {
		return false
	}
	if a.Address != "" && (!spec.HealthIP(a.Address) || netip.MustParseAddr(a.Address).BitLen() != netip.MustParseAddr(o.Previous).BitLen()) {
		return false
	}
	switch a.State {
	case "accepted":
		return a.Address != o.Previous
	case "changed":
		return a.Address != "" && a.Address != o.Previous
	case "rejected":
		return a.Address == "" && !a.Charged
	case "unchanged":
		return a.Address == "" || a.Address == o.Previous
	case "unknown":
		return a.Address == ""
	}
	return false
}
