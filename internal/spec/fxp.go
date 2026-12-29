package spec

import "errors"

const (
	FXPV3HTTPFeature = "fxp-v3-http-v1"
	FXPV3WSFeature   = "fxp-v3-ws-v1"
)

// NormalizeFXPV3 keeps TLS assignments byte-compatible with earlier Nodes.
// Only the TCP side of a V3 link has a selectable outer connection.
func NormalizeFXPV3(driver, protocol, transport string) (string, error) {
	if transport == "" {
		return "", nil
	}
	if driver != "fxp-v3" || protocol != "tcp" && protocol != "both" {
		return "", errors.New("FXP V3 连接类型仅适用于 FXP V3 的 TCP 或双协议业务")
	}
	switch transport {
	case "tls":
		return "", nil
	case "http", "ws":
		return transport, nil
	default:
		return "", errors.New("FXP V3 连接类型必须为 tls、http 或 ws")
	}
}

// V3Feature is the additional capability required on both peers of a
// validated link. Older Nodes already use TLS when no option is supplied.
func (link *FXPLink) V3Feature() string {
	if link != nil {
		switch link.V3Transport {
		case "http":
			return FXPV3HTTPFeature
		case "ws":
			return FXPV3WSFeature
		}
	}
	return ""
}
