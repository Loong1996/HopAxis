package observe

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"time"
)

type pathResolver interface {
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}

// Resolve only the committed hostname. A successful answer for another
// address cannot be substituted for the approved interface or NAT receipt.
func verifiedAddress(ctx context.Context, r pathResolver, host, family, approved string, loop bool) (netip.Addr, error) {
	var zero netip.Addr
	if host == "" || len(host) > 253 || len(approved) > 1400 || strings.ContainsAny(host, " /\\@%\n\t") {
		return zero, errors.New("相邻节点的主机名无效")
	}
	network := "ip"
	switch family {
	case "ipv4":
		network = "ip4"
	case "ipv6":
		network = "ip6"
	case "":
	default:
		return zero, errors.New("相邻节点的地址族无效")
	}
	fixed, literalErr := netip.ParseAddr(host)
	addrs := []netip.Addr{fixed}
	if literalErr != nil {
		child, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		var err error
		addrs, err = r.LookupNetIP(child, network, host)
		if err != nil || len(addrs) == 0 || len(addrs) > 64 {
			return zero, errors.New("无法解析已登记的相邻节点，请检查节点 DNS 后重试")
		}
	}
	eligible := strings.Split(approved, ",")
	if len(eligible) > 32 {
		return zero, errors.New("相邻节点地址过多")
	}
	for _, a := range addrs {
		if a.Is4In6() && literalErr == nil {
			continue
		}
		a = a.Unmap()
		if a.Zone() != "" || !a.IsGlobalUnicast() && !(loop && a.IsLoopback()) || family != "" && a.Is4() != (family == "ipv4") {
			continue
		}
		if approved == "" || slices.Contains(eligible, a.String()) {
			return a, nil
		}
	}
	return zero, errors.New("域名解析结果与相邻节点网卡或已核验入口不符，请在中转来源重新核验")
}
