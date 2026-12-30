// Package managementrelay provides an opaque TLS byte stream to one pinned
// local controller origin. No incoming request can select the destination.
package managementrelay

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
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
	if err := r.Validate(); err != nil {
		return nil, err
	}
	if !spec.ValidManagementEndpoint(origin) || r.Endpoint == origin {
		return nil, errors.New("控制器地址异常或形成回环")
	}
	u, _ := url.Parse(origin)
	port := u.Port()
	if port == "" {
		port = "443"
	}
	target := net.JoinHostPort(u.Hostname(), port)
	if target == r.Listen {
		return nil, errors.New("不能监听控制器自身端口")
	}
	config, err := identity.Pin(pin)
	if err != nil {
		return nil, err
	}
	s := &Service{route: r, origin: origin, target: target, expiry: time.Now().Add(leaseDuration),
		state: spec.ManagementRelayStatus{ID: r.ID}, probe: make(chan struct{}, 1), done: make(chan struct{}),
		health: &http.Client{Transport: &http.Transport{TLSClientConfig: config, DisableKeepAlives: true}, Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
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
	res.Body.Close()
	if res.StatusCode != 200 {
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

func (s *Service) forward(ctx context.Context, in net.Conn) {
	defer func() { s.mu.Lock(); s.state.Connections--; s.mu.Unlock() }()
	defer in.Close()
	stop := context.AfterFunc(ctx, func() { _ = in.Close() })
	defer stop()
	// Only a TLS client hello is forwarded. There is no HTTP CONNECT,
	// SOCKS, SSH session, generic dialing or application-layer termination.
	timeout := time.AfterFunc(6*time.Second, func() { _ = in.Close() })
	reader := bufio.NewReader(in)
	header, err := reader.Peek(5)
	timeout.Stop()
	if err != nil || header[0] != 22 || header[1] != 3 || header[2] > 4 || header[3] > 64 {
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
