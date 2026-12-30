package driver

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"net"
	"sync/atomic"
	"time"
)

const protocolPrefixLimit = 8192

type protocolCounts struct{ http, socks, tls, unknown, replies atomic.Uint64 }
type checkedStream struct {
	net.Conn
	in *bufio.Reader
}

func (s checkedStream) Read(p []byte) (int, error) { return s.in.Read(p) }
func (s checkedStream) CloseWrite() error {
	if c, ok := s.Conn.(interface{ CloseWrite() error }); ok {
		return c.CloseWrite()
	}
	return nil
}

// Return the smallest complete prefix still needed. Unknown or incomplete
// evidence is forwarded without modification. No bytes are copied to logs.
func recognizePrefix(b []byte, policy *spec.NodeLimits) (name string, need int) {
	if len(b) == 0 {
		return "", 1
	}
	if policy.BlockSOCKS {
		switch b[0] {
		case 5:
			if len(b) < 2 {
				return "", 2
			}
			n := int(b[1])
			if n == 0 {
				return "", 0
			}
			if len(b) < n+2 {
				return "", n + 2
			}
			for _, m := range b[2 : 2+n] {
				if m > 9 && m < 128 || m == 255 {
					return "", 0
				}
			}
			return "socks", 0
		case 4:
			if len(b) < 9 {
				return "", 9
			}
			if (b[1] != 1 && b[1] != 2) || binary.BigEndian.Uint16(b[2:]) == 0 {
				return "", 0
			}
			if bytes.IndexByte(b[8:], 0) >= 0 {
				return "socks", 0
			}
			if len(b) < 264 {
				return "", len(b) + 1
			}
		}
	}
	if policy.BlockTLS && b[0] == 22 {
		if len(b) < 9 {
			return "", 9
		}
		if b[1] != 3 || b[2] > 4 || b[5] != 1 || b[6] != 0 {
			return "", 0
		}
		record := int(binary.BigEndian.Uint16(b[3:5]))
		length := int(binary.BigEndian.Uint16(b[7:9]))
		if record < length+4 || record > 16384 || length < 41 || length+9 > protocolPrefixLimit {
			return "", 0
		}
		if len(b) < length+9 {
			return "", length + 9
		}
		h := b[9 : 9+length]
		if h[0] != 3 || h[1] > 4 || h[34] > 32 {
			return "", 0
		}
		off := 35 + int(h[34])
		if off+2 > len(h) {
			return "", 0
		}
		count := int(binary.BigEndian.Uint16(h[off:]))
		if count < 2 || count%2 != 0 {
			return "", 0
		}
		off += 2 + count
		if off >= len(h) || h[off] == 0 {
			return "", 0
		}
		off += 1 + int(h[off])
		if off == len(h) || off+2 <= len(h) && int(binary.BigEndian.Uint16(h[off:])) == len(h)-off-2 {
			return "tls", 0
		}
		return "", 0
	}
	if policy.BlockHTTP && b[0] >= 'A' && b[0] <= 'Z' {
		const preface = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"
		if bytes.HasPrefix(b, []byte(preface)) {
			return "http", 0
		}
		if bytes.HasPrefix([]byte(preface), b) {
			return "", len(b) + 1
		}
		method, rest, space := bytes.Cut(b, []byte(" "))
		if !space {
			if len(method) < 8 && bytes.IndexFunc(method, func(r rune) bool { return r < 'A' || r > 'Z' }) < 0 {
				return "", len(b) + 1
			}
			return "", 0
		}
		switch string(method) {
		case "GET", "HEAD", "POST", "PUT", "DELETE", "CONNECT", "OPTIONS", "TRACE", "PATCH":
		default:
			return "", 0
		}
		line, _, end := bytes.Cut(rest, []byte("\r\n"))
		if !end {
			if len(b) < protocolPrefixLimit {
				return "", len(b) + 1
			}
			return "", 0
		}
		path, version, ok := bytes.Cut(line, []byte(" "))
		if ok && len(path) > 0 && (bytes.Equal(version, []byte("HTTP/1.1")) || bytes.Equal(version, []byte("HTTP/1.0"))) {
			for _, c := range path {
				if c <= 32 || c == 127 {
					return "", 0
				}
			}
			if path[0] == '/' || bytes.Equal(path, []byte("*")) || bytes.HasPrefix(path, []byte("http://")) || bytes.HasPrefix(path, []byte("https://")) || string(method) == "CONNECT" && bytes.Contains(path, []byte(":")) {
				return "http", 0
			}
		}
	}
	return "", 0
}
func (c *protocolCounts) screen(conn net.Conn, policy *spec.NodeLimits) (net.Conn, bool) {
	if !policy.Filtering() {
		return conn, true
	}
	reader := bufio.NewReaderSize(conn, protocolPrefixLimit)
	defer conn.SetReadDeadline(time.Time{})
	_ = conn.SetReadDeadline(time.Now().Add(filterWindow(policy)))
	if !c.allowPrefix(reader, policy, recognizePrefix) {
		return nil, false
	}
	return checkedStream{conn, reader}, true
}
func (c *protocolCounts) allowPrefix(reader *bufio.Reader, policy *spec.NodeLimits, match func([]byte, *spec.NodeLimits) (string, int)) bool {
	for need := 1; need > 0 && need <= protocolPrefixLimit; {
		head, err := reader.Peek(need)
		if err != nil {
			c.unknown.Add(1)
			break
		}
		if reader.Buffered() > len(head) {
			head, _ = reader.Peek(reader.Buffered())
		}
		var label string
		label, need = match(head, policy)
		switch label {
		case "http":
			c.http.Add(1)
			return false
		case "socks":
			c.socks.Add(1)
			return false
		case "tls":
			c.tls.Add(1)
			return false
		}
	}
	return true
}
