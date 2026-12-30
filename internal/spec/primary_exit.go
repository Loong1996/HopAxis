package spec

// Negotiated only by observe-enabled controllers. The tag is renewed on
// each grant so a delayed answer cannot cross a revocation/re-approval.
const PublicExitFeature = "public-exit-v1/"

type PublicExitSample struct {
	Grant string `json:"grant"`
	At    int64  `json:"at"`
	IPv4  string `json:"ipv4,omitempty"`
	IPv6  string `json:"ipv6,omitempty"`
}
