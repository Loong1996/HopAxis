package driver

import (
	"bufio"
	"bytes"
	"errors"
	"net"
	"time"
)

// The supported runtime omits Host from its local HTTP/1.1 request.
// Supply an explicit, validated virtual host once on its private socket.
// The bridge has already connected to the fixed, assigned endpoint, and
// this function cannot change the peer or read user application headers.
func fxpRequestHost(local net.Conn, r *bufio.Reader, out net.Conn, host string) error {
	bad := errors.New("invalid local FXP handshake")
	if len(host) == 0 || len(host) > 260 || bytes.ContainsAny([]byte(host), "\r\n\x00") {
		return bad
	}
	if err := local.SetReadDeadline(time.Now().Add(4 * time.Second)); err != nil {
		return err
	}
	defer local.SetReadDeadline(time.Time{})
	var header bytes.Buffer
	for total := 0; total < 32<<10; {
		line, e := r.ReadSlice('\n')
		if e != nil || !bytes.HasSuffix(line, []byte("\r\n")) || total+len(line) > 32<<10 {
			return bad
		}
		if total == 0 {
			if !bytes.HasPrefix(line, []byte("GET /")) || !bytes.HasSuffix(line, []byte(" HTTP/1.1\r\n")) {
				return bad
			}
			header.Write(line)
			header.WriteString("Host: " + host + "\r\n")
		} else if len(line) == 2 {
			header.Write(line)
			if err := out.SetWriteDeadline(time.Now().Add(4 * time.Second)); err != nil {
				return err
			}
			defer out.SetWriteDeadline(time.Time{})
			_, err := header.WriteTo(out)
			return err
		} else {
			name, _, ok := bytes.Cut(line, []byte(":"))
			if !ok || len(name) == 0 || !bytes.Equal(bytes.TrimSpace(name), name) {
				return bad
			}
			if !bytes.EqualFold(name, []byte("host")) {
				header.Write(line)
			}
		}
		total += len(line)
	}
	return bad
}
