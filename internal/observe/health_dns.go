package observe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/net/dns/dnsmessage"
)

// The comparison is diagnostic only. Nothing returned by the secondary
// source becomes a connection target, a retry address or a controller field.
func comparePublicDNS(ctx context.Context, t spec.HealthTask, resolver string, primary []netip.Addr, dial healthDial, roots *x509.CertPool) string {
	host := publicHosts[t.Endpoint.Target]
	if host == "" || !t.CompareDNS || t.Family != 4 && t.Family != 6 || healthDenied(t, resolver) || spec.SelfHostProtected(t.Protected, host) || len(primary) == 0 || len(primary) > 64 {
		return "unknown"
	}
	kind := dnsmessage.TypeA
	if t.Family == 6 {
		kind = dnsmessage.TypeAAAA
	}
	q := dnsmessage.Question{Name: dnsmessage.MustNewName(host + "."), Type: kind, Class: dnsmessage.ClassINET}
	query := dnsmessage.Message{Header: dnsmessage.Header{RecursionDesired: true}, Questions: []dnsmessage.Question{q}}
	raw, err := query.Pack()
	if err != nil {
		return "unknown"
	}
	child, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
	defer cancel()
	wire, err := dial(child, "tcp", net.JoinHostPort(resolver, "853"))
	if err != nil {
		return "unknown"
	}
	defer wire.Close()
	stop := context.AfterFunc(child, func() { wire.Close() })
	defer stop()
	deadline, _ := child.Deadline()
	if wire.SetDeadline(deadline) != nil {
		return "unknown"
	}
	conn := tls.Client(wire, &tls.Config{ServerName: resolver, RootCAs: roots, MinVersion: tls.VersionTLS12})
	if _, err = conn.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(raw))), raw...)); err != nil {
		return "unknown"
	}
	var size [2]byte
	if _, err = io.ReadFull(conn, size[:]); err != nil {
		return "unknown"
	}
	n := binary.BigEndian.Uint16(size[:])
	if n < 12 || n > 4096 {
		return "unknown"
	}
	packet := make([]byte, int(n))
	if _, err = io.ReadFull(conn, packet); err != nil {
		return "unknown"
	}
	var m dnsmessage.Message
	if m.Unpack(packet) != nil || !m.Response || m.ID != query.ID || m.OpCode != 0 || m.RCode != dnsmessage.RCodeSuccess || m.Truncated || len(m.Questions) != 1 || m.Questions[0] != q || len(m.Answers) > 64 {
		return "unknown"
	}
	name := q.Name.String()
	var other []netip.Addr
	for _, a := range m.Answers {
		if a.Header.Class != dnsmessage.ClassINET || !strings.EqualFold(a.Header.Name.String(), name) {
			return "unknown"
		}
		switch body := a.Body.(type) {
		case *dnsmessage.CNAMEResource:
			if len(other) > 0 {
				return "unknown"
			}
			name = body.CNAME.String()
		case *dnsmessage.AResource:
			other = append(other, netip.AddrFrom4(body.A))
		case *dnsmessage.AAAAResource:
			other = append(other, netip.AddrFrom16(body.AAAA))
		default:
			return "unknown"
		}
	}
	return publicDNSDiff(t, primary, other)
}
func publicDNSDiff(t spec.HealthTask, primary, other []netip.Addr) string {
	if len(primary) == 0 || len(other) == 0 {
		return "unknown"
	}
	overlap, same := false, true
	for _, pair := range [][2][]netip.Addr{{primary, other}, {other, primary}} {
		for _, ip := range pair[0] {
			if ip.Is4In6() || ip.Is4() != (t.Family == 4) || healthDenied(t, ip.String()) {
				return "unsafe"
			}
			if slices.Contains(pair[1], ip) {
				overlap = true
			} else {
				same = false
			}
		}
	}
	if same {
		return "same"
	}
	if overlap {
		return "partial"
	}
	return "different"
}
