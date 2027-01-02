package nodechannel

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

// A dedicated SSH subsystem, never a shell or a generic tunnel. The same
// authenticated transport works over a socket and HTTP(S) Upgrade. The
// SSH implementation owns key exchange, record encryption and rekeying.
const SecurePath = "/api/v2/node/secure"
const SecureProtocol = "hopaxis.node.secure.v1"
const streamType = "control-v1@hopaxis"
const ClientVersion = "SSH-2.0-HopAxis_1"

type hello struct {
	ID    string
	Cert  []byte
	Proof []byte
}

type secureConn struct {
	net.Conn
	lane ssh.Channel
}

func (c *secureConn) Read(b []byte) (int, error)  { return c.lane.Read(b) }
func (c *secureConn) Write(b []byte) (int, error) { return c.lane.Write(b) }
func Secure(c net.Conn) bool                      { _, ok := c.(*secureConn); return ok }

// net/http cancels the pending background read at the end of each
// HTTP/1 response by setting an expired read deadline, then clearing it.
// Propagating this transient deadline to SSH kills its sole packet reader
// and forces a new handshake for every request. Bound the virtual stream
// read independently. Writes still complete on the authenticated channel.
type serverStream struct {
	*secureConn
	reader net.Conn
}

func serverChannel(raw net.Conn, lane ssh.Channel) net.Conn {
	reader, writer := net.Pipe()
	go func() {
		defer writer.Close()
		_, _ = io.Copy(writer, lane)
	}()
	return &serverStream{&secureConn{raw, lane}, reader}
}
func (c *serverStream) Read(b []byte) (int, error)        { return c.reader.Read(b) }
func (c *serverStream) SetReadDeadline(t time.Time) error { return c.reader.SetReadDeadline(t) }
func (c *serverStream) SetDeadline(t time.Time) error {
	return errors.Join(c.SetReadDeadline(t), c.SetWriteDeadline(t))
}
func (c *serverStream) Close() error { _ = c.reader.Close(); return c.Conn.Close() }

func transportConfig() ssh.Config {
	return ssh.Config{Ciphers: []string{"aes128-gcm@openssh.com", "aes256-gcm@openssh.com"}, KeyExchanges: []string{"curve25519-sha256"}}
}

var reject = errors.New("管理通道认证失败")

func publicID(k ssh.PublicKey) string {
	key, ok := k.(ssh.CryptoPublicKey)
	if !ok {
		return ""
	}
	b, err := x509.MarshalPKIXPublicKey(key.CryptoPublicKey())
	if err != nil {
		return ""
	}
	return identity.Hash(string(b))
}

func registrationProof(id, digest string, challenge []byte) []byte {
	mac := hmac.New(sha256.New, []byte(digest))
	mac.Write([]byte(SecureProtocol + "/enroll/" + id + "\x00"))
	mac.Write(challenge)
	return mac.Sum(nil)
}

type recoveryStream struct{ net.Conn }

func IsRecovery(c net.Conn) bool { _, ok := c.(*recoveryStream); return ok }

// Accept verifies the certificate chain and binds the leaf to the key
// which signed this SSH handshake. The caller checks live revocation too.
func Accept(raw net.Conn, server tls.Certificate, roots *x509.CertPool, token func(string) string) (net.Conn, *x509.Certificate, error) {
	return AcceptRecovery(raw, server, roots, token, false)
}

// Anonymous recovery can use one restricted HTTP stream only. It cannot
// authenticate as a Node, use enrollment, or reach any management handler.
func AcceptRecovery(raw net.Conn, server tls.Certificate, roots *x509.CertPool, token func(string) string, allowRecovery bool) (net.Conn, *x509.Certificate, error) {
	signer, e := ssh.NewSignerFromKey(server.PrivateKey)
	if e != nil {
		return nil, nil, e
	}
	cfg := &ssh.ServerConfig{Config: transportConfig(), ServerVersion: ClientVersion, MaxAuthTries: 2, NoClientAuth: true,
		NoClientAuthCallback: func(m ssh.ConnMetadata) (*ssh.Permissions, error) {
			if m.User() != "enroll" && !(allowRecovery && m.User() == "rejoin") {
				return nil, reject
			}
			return &ssh.Permissions{}, nil
		},
		PublicKeyCallback: func(m ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			if m.User() != "node" || publicID(k) == "" {
				return nil, reject
			}
			return &ssh.Permissions{Extensions: map[string]string{"key": publicID(k)}}, nil
		}}
	cfg.AddHostKey(signer)
	sc, channels, requests, e := ssh.NewServerConn(raw, cfg)
	if e != nil {
		return nil, nil, e
	}
	go ssh.DiscardRequests(requests)
	in, ok := <-channels
	if !ok || in.ChannelType() != streamType || len(in.ExtraData()) > 16384 {
		return nil, nil, reject
	}
	var h hello
	if json.Unmarshal(in.ExtraData(), &h) != nil || h.ID == "" || len(h.ID) > 64 {
		return nil, nil, reject
	}
	var peer *x509.Certificate
	switch sc.User() {
	case "rejoin":
		if !allowRecovery || h.ID != "rejoin" || len(h.Cert)+len(h.Proof) != 0 {
			return nil, nil, reject
		}
	case "enroll":
		digest := token(h.ID)
		if digest == "" || len(h.Cert) > 0 || !hmac.Equal(h.Proof, registrationProof(h.ID, digest, sc.SessionID())) {
			return nil, nil, reject
		}
	case "node":
		peer, e = x509.ParseCertificate(h.Cert)
		if e != nil || peer.Subject.CommonName != h.ID || roots == nil || sc.Permissions == nil || !identity.Matches(sc.Permissions.Extensions["key"], identity.Fingerprint(peer)) {
			return nil, nil, reject
		}
		if _, e = peer.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); e != nil {
			return nil, nil, reject
		}
	default:
		return nil, nil, reject
	}
	ch, msg, e := in.Accept()
	if e != nil {
		return nil, nil, e
	}
	go ssh.DiscardRequests(msg)
	go func() {
		for next := range channels {
			_ = next.Reject(ssh.Prohibited, "one control channel")
		}
	}()
	stream := serverChannel(raw, ch)
	if sc.User() == "rejoin" {
		return &recoveryStream{stream}, nil, nil
	}
	return stream, peer, nil
}

func connect(raw net.Conn, addr, pin, id, token string, certs []tls.Certificate) (net.Conn, error) {
	return connectMode(raw, addr, pin, id, token, certs, false)
}
func connectMode(raw net.Conn, addr, pin, id, token string, certs []tls.Certificate, recovery bool) (net.Conn, error) {
	h := hello{ID: id}
	cfg := &ssh.ClientConfig{Config: transportConfig(), ClientVersion: ClientVersion, User: "enroll", HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
		// The first public challenge contains no node information. All
		// subsequent requests pin the advertised key and require a sealed grant.
		if recovery && pin == "" && publicID(key) != "" {
			return nil
		}
		if pin == "" || !identity.Matches(pin, publicID(key)) {
			return identity.ErrControllerPin
		}
		return nil
	}}
	if recovery {
		cfg.User = "rejoin"
		h.ID = "rejoin"
	} else if len(certs) > 0 {
		signer, ok := certs[0].PrivateKey.(crypto.Signer)
		if !ok || len(certs[0].Certificate) == 0 {
			return nil, reject
		}
		k, e := ssh.NewSignerFromSigner(signer)
		if e != nil {
			return nil, e
		}
		h.Cert = certs[0].Certificate[0]
		cfg.User = "node"
		cfg.Auth = []ssh.AuthMethod{ssh.PublicKeys(k)}
	} else if token == "" {
		return nil, reject
	}
	cc, chs, reqs, e := ssh.NewClientConn(raw, addr, cfg)
	if e != nil {
		return nil, e
	}
	if !recovery && len(h.Cert) == 0 {
		h.Proof = registrationProof(id, identity.Hash(token), cc.SessionID())
	}
	payload, e := json.Marshal(h)
	if e != nil {
		return nil, e
	}
	go ssh.DiscardRequests(reqs)
	go func() {
		for ch := range chs {
			_ = ch.Reject(ssh.Prohibited, "no reverse channels")
		}
	}()
	ch, msg, e := cc.OpenChannel(streamType, payload)
	if e != nil {
		return nil, e
	}
	go ssh.DiscardRequests(msg)
	return &secureConn{raw, ch}, nil
}

func Endpoint(address string) (*url.URL, error) {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || len(address) > 300 ||
		(u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "tcp") || u.Scheme == "tcp" && u.Port() == "" {
		return nil, errors.New("请填写 tcp://主机:端口、http://主机:端口 或 https://主机:端口")
	}
	return u, nil
}

// The URL used by the HTTP stack stays the logical controller authority.
// An explicit endpoint never falls back to a less restrictive transport.
func ConfigureSecure(t *http.Transport, origin, address, pin, id, token string, roots *x509.CertPool) error {
	return configureSecure(t, origin, address, pin, id, token, roots, false)
}
func ConfigureRecovery(t *http.Transport, origin, address, pin string, roots *x509.CertPool) error {
	return configureSecure(t, origin, address, pin, "", "", roots, true)
}
func configureSecure(t *http.Transport, origin, address, pin, id, token string, roots *x509.CertPool, recovery bool) error {
	u, e := Endpoint(address)
	if e != nil {
		return e
	}
	logical, e := url.Parse(origin)
	if e != nil || logical.Scheme != "https" || logical.Hostname() == "" || t.TLSClientConfig == nil {
		return reject
	}
	target := logical.Host
	if logical.Port() == "" {
		target = net.JoinHostPort(logical.Hostname(), "443")
	}
	pin = strings.ToLower(strings.ReplaceAll(pin, ":", ""))
	dial := t.DialContext
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	certs := t.TLSClientConfig.Certificates
	tlsOuter := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, NextProtos: []string{"http/1.1"}}
	if roots == nil && u.Scheme == "https" {
		tlsOuter, e = identity.Pin(pin)
		if e != nil {
			return e
		}
		tlsOuter.NextProtos = []string{"http/1.1"}
	}
	outer := &http.Client{Transport: &http.Transport{DialContext: dial, TLSClientConfig: tlsOuter, DisableCompression: true, MaxResponseHeaderBytes: 16384, ResponseHeaderTimeout: 8 * time.Second, IdleConnTimeout: time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Proxy = nil
	t.ForceAttemptHTTP2 = false
	t.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	t.DialTLSContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != target {
			return nil, reject
		}
		ctx, stop := context.WithTimeout(ctx, 9*time.Second)
		defer stop()
		var raw net.Conn
		var err error
		if u.Scheme == "tcp" {
			raw, err = dial(ctx, network, u.Host)
		} else {
			var remote net.Addr
			handshake, done := context.WithCancel(context.Background())
			defer done()
			cancel := context.AfterFunc(ctx, done)
			defer cancel()
			handshake = httptrace.WithClientTrace(handshake, &httptrace.ClientTrace{GotConn: func(v httptrace.GotConnInfo) { remote = v.Conn.RemoteAddr() }})
			ws, _, e := websocket.Dial(handshake, "ws"+strings.TrimPrefix(address, "http")+SecurePath, &websocket.DialOptions{HTTPClient: outer, Subprotocols: []string{SecureProtocol}, CompressionMode: websocket.CompressionDisabled})
			if e != nil {
				return nil, e
			}
			if ws.Subprotocol() != SecureProtocol {
				ws.CloseNow()
				return nil, reject
			}
			raw = Stream(context.Background(), ws)
			raw.(*stream).remote = remote
		}
		if err != nil {
			return nil, err
		}
		interrupt := context.AfterFunc(ctx, func() { raw.Close() })
		out, err := connectMode(raw, u.Host, pin, id, token, certs, recovery)
		if !interrupt() || err != nil {
			raw.Close()
			if err == nil {
				err = ctx.Err()
			}
			return nil, err
		}
		return out, nil
	}
	return nil
}
