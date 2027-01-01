// Package managementrelay forwards an end-to-end mTLS or HopAxis SSH stream
// to the front's own controller. An incoming request cannot select a destination.
package managementrelay

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/crypto/ssh"
)

const (
	leaseDuration   = 2 * time.Minute
	connectionLimit = 16
)

type Service struct {
	sent, received atomic.Uint64

	route  spec.ManagementRelayRoute
	origin string
	target string
	health *http.Client
	signer ssh.Signer
	mu     sync.Mutex
	state  spec.ManagementRelayStatus
	expiry time.Time
	probe  chan struct{}
	cancel context.CancelFunc
	done   chan struct{}
}

func Start(parent context.Context, r spec.ManagementRelayRoute, origin, pin string, key ed25519.PrivateKey) (*Service, error) {
	return start(parent, r, origin, pin, key, 0, identity.Pair{})
}

// StartTCP receives the port from the authenticated controller heartbeat.
// A front uses its own identity for readiness checks only. Each IX performs
// an independent, pinned handshake directly with the controller.
func StartTCP(parent context.Context, r spec.ManagementRelayRoute, origin, pin string, key ed25519.PrivateKey, tcpPort uint16, front identity.Pair) (*Service, error) {
	if !r.TCP() || tcpPort == 0 {
		return nil, errors.New("控制器未开启 TCP 管理监听")
	}
	return start(parent, r, origin, pin, key, tcpPort, front)
}

func start(parent context.Context, r spec.ManagementRelayRoute, origin, pin string, key ed25519.PrivateKey, tcpPort uint16, front identity.Pair) (*Service, error) {
	if r.TCP() != (tcpPort != 0) {
		return nil, errors.New("管理中继协议不匹配")
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	if !spec.ValidManagementEndpoint(origin) || r.Endpoint == origin {
		return nil, errors.New("控制器地址异常或形成回环")
	}
	u, _ := url.Parse(origin)
	port := u.Port()
	if r.TCP() {
		port = strconv.Itoa(int(tcpPort))
	}
	if port == "" {
		port = "443"
	}
	target := net.JoinHostPort(u.Hostname(), port)
	if target == r.Listen || "tcp://"+target == r.Endpoint {
		return nil, errors.New("不能监听控制器自身端口")
	}
	config, err := identity.Pin(pin)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{TLSClientConfig: config, DisableKeepAlives: true}
	if r.TCP() {
		cert, err := front.TLS()
		if err != nil || cert.Leaf == nil || cert.Leaf.Subject.CommonName != r.Front {
			return nil, errors.New("TCP 管理中继缺少本机节点证书")
		}
		config.Certificates = []tls.Certificate{cert}
		transport.DisableKeepAlives = false
		transport.IdleConnTimeout = 30 * time.Second
		if err = nodechannel.ConfigureSecure(transport, origin, "tcp://"+target, pin, r.Front, "", nil); err != nil {
			return nil, err
		}
	}
	s := &Service{route: r, origin: origin, target: target, expiry: time.Now().Add(leaseDuration),
		state: spec.ManagementRelayStatus{ID: r.ID}, probe: make(chan struct{}, 1), done: make(chan struct{}),
		health: &http.Client{Transport: transport, Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if r.Mode == "reverse_ssh" {
		if len(key) != ed25519.PrivateKeySize {
			return nil, errors.New("缺少中继专用密钥")
		}
		s.signer, err = ssh.NewSignerFromKey(key)
		if err != nil {
			return nil, err
		}
		s.state.PublicKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s.signer.PublicKey())))
	}
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel
	go s.loop(ctx)
	return s, nil
}

func (s *Service) Status() spec.ManagementRelayStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

func (s *Service) Renew(probe bool) bool {
	select {
	case <-s.done:
		return false
	default:
	}
	s.mu.Lock()
	s.expiry = time.Now().Add(leaseDuration)
	s.mu.Unlock()
	if probe {
		select {
		case s.probe <- struct{}{}:
		default:
		}
	}
	return true
}

func (s *Service) Close() { s.cancel(); <-s.done }

func (s *Service) set(ok bool, errCode string, latency int64) {
	s.mu.Lock()
	s.state.Ready = ok
	s.state.Error = errCode
	s.state.LatencyMS = latency
	s.mu.Unlock()
}

func (s *Service) loop(ctx context.Context) {
	defer close(s.done)
	defer s.cancel()
	defer s.health.CloseIdleConnections()
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.mu.Lock()
				expired := time.Now().After(s.expiry)
				s.mu.Unlock()
				if expired {
					s.cancel()
					return
				}
			}
		}
	}()
	delay := time.Second
	for ctx.Err() == nil {
		s.mu.Lock()
		s.state.Attempts++
		s.mu.Unlock()
		started := time.Now()
		code := s.serve(ctx)
		s.set(false, code, 0)
		if code == "host_changed" {
			// A changed host key needs a new human-approved route. A probe
			// or retry must never silently replace the existing trust anchor.
			<-ctx.Done()
			return
		}
		if time.Since(started) > 30*time.Second {
			delay = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-s.probe:
			delay = time.Second
		case <-time.After(delay):
			delay = min(delay*2, 15*time.Second)
		}
	}
}

func (s *Service) check(ctx context.Context) bool {
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.origin+"/healthz", nil)
	if err != nil {
		return false
	}
	res, err := s.health.Do(req)
	if err != nil {
		return false
	}
	_, err = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	res.Body.Close()
	if err != nil || res.StatusCode != 200 {
		return false
	}
	s.set(true, "", time.Since(start).Milliseconds())
	return true
}

func (s *Service) serve(parent context.Context) string {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var listener net.Listener
	var client *ssh.Client
	var err error
	if s.route.Mode == "reverse_ssh" {
		var code string
		client, listener, code = s.reverse(ctx)
		if code != "" {
			return code
		}
		defer client.Close()
	} else {
		listener, err = (&net.ListenConfig{}).Listen(ctx, "tcp", s.route.Listen)
		if err != nil {
			return "bind"
		}
	}
	closeListener := func() {
		if client != nil {
			_ = client.Close()
		}
		_ = listener.Close()
	}
	defer closeListener()
	stop := context.AfterFunc(ctx, closeListener)
	defer stop()
	if !s.check(ctx) {
		return "controller"
	}
	var workers sync.WaitGroup
	workers.Go(func() {
		ticker := time.NewTicker(12 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.probe:
			case <-ticker.C:
			}
			if client != nil && !alive(ctx, client) {
				s.set(false, "ssh_lost", 0)
				cancel()
				return
			}
			if !s.check(ctx) {
				s.set(false, "controller", 0)
				cancel()
				return
			}
		}
	})
	for {
		in, err := listener.Accept()
		if err != nil {
			break
		}
		if !s.accept(in.RemoteAddr()) {
			in.Close()
			continue
		}
		workers.Go(func() { s.forward(ctx, in) })
	}
	cancel()
	workers.Wait()
	if code := s.Status().Error; code != "" {
		return code
	}
	if client != nil {
		return "ssh_lost"
	}
	return "listen_lost"
}

func (s *Service) accept(remote net.Addr) bool {
	ip, _, err := net.SplitHostPort(remote.String())
	if err != nil {
		return false
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	source := s.route.Source
	if s.route.Mode == "reverse_ssh" {
		source = "127.0.0.1"
	}
	if addr.Unmap().String() != source {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Connections >= connectionLimit || time.Now().After(s.expiry) {
		return false
	}
	s.state.Connections++
	return true
}

func (s *Service) acceptsHeader(reader *bufio.Reader) bool {
	if s.route.TCP() {
		const prefix = nodechannel.ClientVersion + "\r\n"
		header, err := reader.Peek(len(prefix))
		return err == nil && string(header) == prefix
	}
	header, err := reader.Peek(5)
	return err == nil && header[0] == 22 && header[1] == 3 && header[2] <= 4 && header[3] <= 64
}

func (s *Service) forward(ctx context.Context, in net.Conn) {
	defer func() { s.mu.Lock(); s.state.Connections--; s.mu.Unlock() }()
	defer in.Close()
	stop := context.AfterFunc(ctx, func() { _ = in.Close() })
	defer stop()
	// Match only the explicitly selected protocol. This is an early filter,
	// not authentication. The controller still verifies the end-to-end peer.
	timeout := time.AfterFunc(6*time.Second, func() { _ = in.Close() })
	reader := bufio.NewReader(in)
	ok := s.acceptsHeader(reader)
	timeout.Stop()
	if !ok {
		return
	}
	out, err := (&net.Dialer{Timeout: 6 * time.Second, KeepAlive: 20 * time.Second}).DialContext(ctx, "tcp", s.target)
	if err != nil {
		return
	}
	defer out.Close()
	stopOut := context.AfterFunc(ctx, func() { _ = out.Close() })
	defer stopOut()
	s.mu.Lock()
	s.state.Accepted++
	s.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(countedWriter{out, &s.sent}, reader)
		_ = out.Close()
	}()
	_, _ = io.Copy(countedWriter{in, &s.received}, out)
	_ = in.Close()
	<-done
}

func (s *Service) reverse(ctx context.Context) (*ssh.Client, net.Listener, string) {
	conn, err := (&net.Dialer{Timeout: 6 * time.Second, KeepAlive: 20 * time.Second}).DialContext(ctx, "tcp", s.route.SSHAddress)
	if err != nil {
		return nil, nil, "ssh_connect"
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	changed := false
	cfg := &ssh.ClientConfig{User: s.route.SSHUser(), HostKeyAlgorithms: []string{ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}, Auth: []ssh.AuthMethod{ssh.PublicKeys(s.signer)},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if ssh.FingerprintSHA256(key) != s.route.HostFingerprint {
				changed = true
				return errors.New("host key changed")
			}
			return nil
		}}
	c, ch, req, err := ssh.NewClientConn(conn, s.route.SSHAddress, cfg)
	if err != nil {
		conn.Close()
		if changed {
			return nil, nil, "host_changed"
		}
		return nil, nil, "ssh_auth"
	}
	client := ssh.NewClient(c, ch, req)
	listener, err := client.Listen("tcp", s.route.Listen)
	if err != nil {
		client.Close()
		return nil, nil, "ssh_listen"
	}
	_ = conn.SetDeadline(time.Time{})
	return client, listener, ""
}

func alive(ctx context.Context, c *ssh.Client) bool {
	result := make(chan error, 1)
	go func() { _, _, err := c.SendRequest("keepalive@openssh.com", true, nil); result <- err }()
	select {
	case <-ctx.Done():
		return false
	case <-time.After(5 * time.Second):
		return false
	case err := <-result:
		return err == nil
	}
}
