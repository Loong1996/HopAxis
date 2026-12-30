package driver

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func filterWindow(p *spec.NodeLimits) time.Duration {
	if p.HandshakeMS == 0 {
		return 650 * time.Millisecond
	}
	return time.Duration(p.HandshakeMS) * time.Millisecond
}

// Only complete, structurally validated first responses count. Never log
// the material and never interpret an arbitrary two-byte binary greeting as
// a SOCKS negotiation.
func recognizeResponse(b []byte, p *spec.NodeLimits) (string, int) {
	if len(b) == 0 {
		return "", 1
	}
	switch {
	case p.BlockHTTP && b[0] == 'H':
		const a = "HTTP/1.0 "
		const v = "HTTP/1.1 "
		if len(b) < len(a) {
			if bytes.HasPrefix([]byte(a), b) || bytes.HasPrefix([]byte(v), b) {
				return "", len(b) + 1
			}
			return "", 0
		}
		if !bytes.HasPrefix(b, []byte(a)) && !bytes.HasPrefix(b, []byte(v)) {
			return "", 0
		}
		if len(b) < 13 {
			return "", 13
		}
		if b[9] < '1' || b[9] > '5' || b[10] < '0' || b[10] > '9' || b[11] < '0' || b[11] > '9' || b[12] != ' ' && b[12] != '\r' {
			return "", 0
		}
		line, _, ok := bytes.Cut(b[12:], []byte("\r\n"))
		if !ok {
			if len(b) >= protocolPrefixLimit {
				return "", 0
			}
			return "", len(b) + 1
		}
		for _, v := range line {
			if v < 32 && v != '\t' || v == 127 {
				return "", 0
			}
		}
		return "http", 0
	case p.BlockTLS && b[0] == 22:
		if len(b) < 9 {
			return "", 9
		}
		if b[1] != 3 || b[2] > 4 || b[5] != 2 || b[6] != 0 {
			return "", 0
		}
		record, hello := int(binary.BigEndian.Uint16(b[3:])), int(binary.BigEndian.Uint16(b[7:]))
		if hello < 38 || hello+9 > protocolPrefixLimit || record < hello+4 || record > 16384 {
			return "", 0
		}
		if len(b) < hello+9 {
			return "", hello + 9
		}
		h := b[9 : hello+9]
		if h[0] != 3 || h[1] > 4 || h[34] > 32 {
			return "", 0
		}
		pos := 35 + int(h[34])
		if pos+3 > len(h) || binary.BigEndian.Uint16(h[pos:]) == 0 || h[pos+2] != 0 {
			return "", 0
		}
		pos += 3
		if pos == len(h) || pos+2 <= len(h) && int(binary.BigEndian.Uint16(h[pos:])) == len(h)-pos-2 {
			return "tls", 0
		}
	case p.BlockSOCKS && b[0] == 0:
		if len(b) < 2 {
			return "", 2
		}
		if b[1] < 90 || b[1] > 93 {
			return "", 0
		}
		if len(b) < 8 {
			return "", 8
		}
		return "socks", 0
	case p.BlockSOCKS && b[0] == 5:
		if len(b) < 4 {
			return "", 4
		}
		if b[1] > 8 || b[2] != 0 {
			return "", 0
		}
		n := 0
		switch b[3] {
		case 1:
			n = 10
		case 4:
			n = 22
		case 3:
			if len(b) < 5 {
				return "", 5
			}
			if b[4] == 0 {
				return "", 0
			}
			n = 7 + int(b[4])
		default:
			return "", 0
		}
		if len(b) < n {
			return "", n
		}
		return "socks", 0
	}
	return "", 0
}

type responseStream struct {
	net.Conn
	counts *protocolCounts
	policy *spec.NodeLimits
	// A half-close in the upload goroutine may set a read deadline while
	// the download goroutine is classifying the initial response.
	mu               sync.Mutex
	deadline, window time.Time
	read             sync.Mutex
	checked, denied  bool
	prefix           *bufio.Reader
}

func (r *responseStream) setDeadline(w time.Time) error {
	if !r.window.IsZero() && (w.IsZero() || w.After(r.window)) {
		w = r.window
	}
	return r.Conn.SetReadDeadline(w)
}
func (r *responseStream) SetReadDeadline(d time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deadline = d
	return r.setDeadline(d)
}
func (r *responseStream) SetDeadline(d time.Time) error {
	if err := r.SetReadDeadline(d); err != nil {
		return err
	}
	return r.Conn.SetWriteDeadline(d)
}
func (r *responseStream) during(d time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.window = d
	_ = r.setDeadline(r.deadline)
}
func (r *responseStream) CloseWrite() error {
	if half, ok := r.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return nil
}

var errProtocolDenied = errors.New("response denied by configured protocol policy")

func (r *responseStream) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	r.read.Lock()
	defer r.read.Unlock()
	if !r.checked {
		// Start the window on the first response byte so client-first services
		// can receive their requests without waiting for a server greeting.
		if r.prefix == nil {
			r.prefix = bufio.NewReaderSize(r.Conn, protocolPrefixLimit)
		}
		if _, err := r.prefix.Peek(1); err != nil {
			return 0, err
		}
		r.during(time.Now().Add(filterWindow(r.policy)))
		r.denied = !r.counts.allowPrefix(r.prefix, r.policy, recognizeResponse)
		r.during(time.Time{})
		r.checked = true
		if r.denied {
			r.counts.replies.Add(1)
			r.prefix = nil
		}
	}
	if r.denied {
		return 0, errProtocolDenied
	}
	if r.prefix != nil {
		if r.prefix.Buffered() > 0 {
			return r.prefix.Read(dst)
		}
		r.prefix = nil
	}
	return r.Conn.Read(dst)
}
