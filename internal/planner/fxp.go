package planner

import "github.com/Loong1996/HopAxis/v2/internal/spec"

func fxpV3Label(link *spec.FXPLink) string {
	var label string
	switch link.V3Transport {
	case "http":
		label = "HTTP（外层明文）"
	case "ws":
		label = "WebSocket 握手（外层明文）"
	default:
		label = "TLS"
	}
	switch link.Protocol {
	case "udp":
		return "FXP V3 · UDP 数据报"
	case "both":
		return "FXP V3 · TCP " + label + " / UDP 数据报"
	default:
		return "FXP V3 · TCP " + label
	}
}
