package managementrelay

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/crypto/ssh"
)

func takePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func testRoute(t *testing.T) spec.ManagementRelayRoute {
	addr := takePort(t)
	return spec.ManagementRelayRoute{ID: identity.Random(), Node: "ix", Front: "front", Mode: "listen", Source: "127.0.0.1", Listen: addr, Endpoint: "https://" + addr}
}

func awaitState(t *testing.T, s *Service, check func(spec.ManagementRelayStatus) bool) {
	t.Helper()
	for until := time.Now().Add(4 * time.Second); time.Now().Before(until); {
		if check(s.Status()) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("relay status", s.Status())
}

func TestManagementRelayOpaqueMTLS(t *testing.T) {
	ca, err := identity.Authority("relay-test")
	if err != nil {
		t.Fatal(err)
	}
	roots, err := ca.Root()
	if err != nil {
		t.Fatal(err)
	}
	csr, key, err := identity.CSR("ix", "")
	if err != nil {
		t.Fatal(err)
	}
	cert, err := ca.Client("ix", csr)
	if err != nil {
		t.Fatal(err)
	}
	clientKey, err := (identity.Pair{Cert: cert, Key: key}).TLS()
	if err != nil {
		t.Fatal(err)
	}
	var count atomic.Int64
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if r.URL.Path == "/healthz" {
			w.WriteHeader(200)
			return
		}
		if len(r.TLS.VerifiedChains) != 1 || identity.Fingerprint(r.TLS.PeerCertificates[0]) != identity.Fingerprint(clientKey.Leaf) {
			w.WriteHeader(403)
			return
		}
		_, _ = io.WriteString(w, r.TLS.PeerCertificates[0].Subject.CommonName)
	}))
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientCAs: roots, ClientAuth: tls.VerifyClientCertIfGiven}
	server.StartTLS()
	defer server.Close()
	pin := identity.Fingerprint(server.Certificate())
	route := testRoute(t)
	s, err := Start(t.Context(), route, server.URL, pin, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	awaitState(t, s, func(st spec.ManagementRelayStatus) bool { return st.Ready })
	if s.accept(&net.TCPAddr{IP: net.ParseIP("192.0.2.33"), Port: 5001}) {
		t.Fatal("accepted another source")
	}
	invalid, err := net.DialTimeout("tcp", route.Listen, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = invalid.SetDeadline(time.Now().Add(time.Second))
	_, _ = io.WriteString(invalid, "CONNECT invalid.example:80 HTTP/1.1\r\n\r\n")
	buf := make([]byte, 10)
	if n, _ := invalid.Read(buf); n != 0 {
		t.Fatal("generic proxy response")
	}
	invalid.Close()
	if count.Load() != 1 {
		t.Fatal("non-TLS request forwarded")
	}
	for _, auth := range []bool{false, true} {
		cfg, err := identity.Pin(pin)
		if err != nil {
			t.Fatal(err)
		}
		if auth {
			cfg.Certificates = []tls.Certificate{clientKey}
		}
		client := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}, Timeout: 3 * time.Second}
		resp, err := client.Get(route.Endpoint + "/private")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		client.CloseIdleConnections()
		if err != nil || auth && (string(body) != "ix" || resp.StatusCode != 200) || !auth && resp.StatusCode != 403 {
			t.Fatal(auth, err, resp.StatusCode)
		}
	}
	if s.Status().Accepted != 2 {
		t.Fatal(s.Status())
	}
	s.Close()
	if _, err := net.DialTimeout("tcp", route.Listen, 100*time.Millisecond); err == nil {
		t.Fatal("listener survived close")
	}
}

func TestManagementRelayRejectsChangedSSHHost(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	newKey := func() (ssh.Signer, ed25519.PrivateKey) {
		_, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		key, err := ssh.NewSignerFromKey(private)
		if err != nil {
			t.Fatal(err)
		}
		return key, private
	}
	expected, private := newKey()
	other, _ := newKey()
	var auth atomic.Int64
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) { auth.Add(1); return nil, nil }}
	cfg.AddHostKey(other)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := listener.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(4 * time.Second))
		_, _, _, _ = ssh.NewServerConn(c, cfg)
	}()
	r := testRoute(t)
	r.Source = ""
	r.Mode = "reverse_ssh"
	r.SSHAddress = listener.Addr().String()
	r.HostFingerprint = ssh.FingerprintSHA256(expected.PublicKey())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s, err := Start(ctx, r, "https://127.0.0.1:19443", strings.Repeat("c", 64), private)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	awaitState(t, s, func(st spec.ManagementRelayStatus) bool { return st.Error == "host_changed" })
	<-done
	s.Renew(true)
	before := s.Status()
	if auth.Load() != 0 || before.Ready || before.Attempts != 1 || !ValidPublicKey(before.PublicKey) {
		t.Fatal("host key not checked before auth", before)
	}
	a, err := Authorize(r, before.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, script := range []string{a.Prepare, a.Remove} {
		if strings.Contains(script, "PRIVATE KEY") || strings.Contains(script, r.SSHAddress) || len(script) > 32<<10 {
			t.Fatal("leaked data to authorization script")
		}
		command := exec.Command("sh", "-n")
		command.Stdin = strings.NewReader(script)
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
	}
	for _, required := range []string{"AllowTcpForwarding remote", "PermitOpen none", "PermitListen " + r.Listen, "MaxSessions 0", "AllowStreamLocalForwarding no", "PermitTTY no", "ForceCommand /bin/false", "GatewayPorts no", "AuthenticationMethods publickey"} {
		if !strings.Contains(a.Prepare, required) {
			t.Fatal("missing", required)
		}
	}
	for _, bad := range []string{before.PublicKey + "\nanything", before.PublicKey + " x", "no-pty " + before.PublicKey, fmt.Sprintf("ssh-ed25519 %s", r.ID)} {
		if _, err := Authorize(r, bad); err == nil {
			t.Fatal("malformed key accepted")
		}
	}
}

func TestManagementRelayScope(t *testing.T) {
	base := testRoute(t)
	for _, mutate := range []func(*spec.ManagementRelayRoute){
		func(r *spec.ManagementRelayRoute) { r.Node = r.Front },
		func(r *spec.ManagementRelayRoute) { r.Listen = "0.0.0.0:19181" },
		func(r *spec.ManagementRelayRoute) { r.Listen = "[::]:19181" },
		func(r *spec.ManagementRelayRoute) { r.Listen = "127.0.0.1:80" },
		func(r *spec.ManagementRelayRoute) { r.Source = "0.0.0.0/0" },
		func(r *spec.ManagementRelayRoute) { r.Source = "::" },
		func(r *spec.ManagementRelayRoute) { r.Endpoint = "http://bad.example:8111" },
		func(r *spec.ManagementRelayRoute) { r.Endpoint = "https://u:p@bad.example:8111" },
		func(r *spec.ManagementRelayRoute) { r.Endpoint = "https://bad.example:8111/other" },
		func(r *spec.ManagementRelayRoute) { r.SSHAddress = "internal:22" },
		func(r *spec.ManagementRelayRoute) { r.Mode = "reverse_ssh"; r.Listen = "10.1.1.1:8000" },
	} {
		r := base
		mutate(&r)
		if err := r.Validate(); err == nil {
			t.Fatal("unsafe route", r)
		}
	}
	if service, err := Start(t.Context(), base, base.Endpoint, strings.Repeat("0", 64), nil); err == nil {
		service.Close()
		t.Fatal("allowed relay loop")
	}
}

func TestManagementRelayProtocolFilter(t *testing.T) {
	tls := Service{route: testRoute(t)}
	tcp := Service{route: tls.route}
	tcp.route.Endpoint = "tcp://" + tcp.route.Listen
	if err := tcp.route.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		b                  string
		allowTLS, allowTCP bool
	}{
		{"\x16\x03\x01\x00\x10", true, false},
		{nodechannel.ClientVersion + "\r\n", false, true},
		{"SSH-2.0-Other\r\n", false, false},
		{"CONNECT host.test HTTP/1.1\r\n\r\n", false, false},
		{"", false, false},
	} {
		if tls.acceptsHeader(bufio.NewReader(strings.NewReader(tt.b))) != tt.allowTLS ||
			tcp.acceptsHeader(bufio.NewReader(strings.NewReader(tt.b))) != tt.allowTCP {
			t.Errorf("unexpected protocol handling for %q", tt.b)
		}
	}
	for _, v := range []string{"tcp://user@host:9801", "tcp://bad:65536", "tcp://host", "tcp://host:0", "tcp://host:1/r", "tcp://*:8080", "tcp://0.0.0.0:9801", "tcp://[::]:9801", "tcp://test:1#x"} {
		if spec.ValidManagementTCP(v) {
			t.Errorf("invalid TCP endpoint %q", v)
		}
	}
	if spec.ValidManagementEndpoint("tcp://panel.example:9801") || !spec.ValidManagementTCP("tcp://[2001:db8::a]:9801") {
		t.Fatal("scheme confused with ordinary HTTPS")
	}
}
