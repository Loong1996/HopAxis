package driver

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"github.com/Loong1996/HopAxis/v2/internal/nodetools"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/nodegrant"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func streamAllowed() bool { return nodegrant.Enabled(nodegrant.Stream) }

func (m *Manager) prepareStream(c *config) (*config, error) {
	bad := errors.New("Nginx Stream 端点、授权或协议与本机配置不符")
	s := c.Stream
	if !streamAllowed() || c.Driver != "nginx" || m.binaries["nginx"] == "" || !spec.WireGuardName(s.Ref) || s.Material == nil || c.FXP != nil || c.WireGuard != "" || c.Tunnel != nil || c.Targets != nil || c.RelayHop || len(c.RelayChain)+len(c.RelayPaths)+len(c.Alternatives)+len(c.FXPAlternates) > 0 {
		return nil, bad
	}
	if c.Transport != nil && (c.Role != "entry" || !c.Transport.StreamCompatible(c.Protocol)) {
		return nil, bad
	}
	material := s.Material
	if material.ServerName != "" && c.Protocol == "udp" {
		return nil, bad
	}
	if _, err := spec.ValidateStreamPair(*material, c.Role == "transit", time.Now()); err != nil {
		return nil, err
	}
	c.binary = m.binaries["nginx"]
	if c.Role == "transit" {
		if len(s.Branches) != 0 || len(material.Checks[c.ID]) != 64 || len(material.Checks) != 1 || c.Strategy != "" || len(c.hosts) == 0 || len(c.hosts) != len(c.Allow) {
			return nil, bad
		}
		target, e := c.target(c.Target)
		if e != nil {
			return nil, e
		}
		c.Target = target
		return c, nil
	}
	n := len(s.Branches)
	if c.Role != "entry" || n < 1 || n > 8 || n != len(material.Checks) || n == 1 && c.Strategy != "" || n > 1 && !slices.Contains([]string{"random", "ip_hash", "round_robin", "failover", "latency"}, c.Strategy) {
		return nil, bad
	}
	seen := map[string]bool{}
	for i, edge := range s.Branches {
		if edge.ListenerID == "" || seen[edge.ListenerID] || seen[edge.Endpoint] || edge.NodeID == c.NodeID || len(material.Checks[edge.ListenerID]) != 64 || len(edge.ListenerIDs)+len(edge.Via) > 0 {
			return nil, bad
		}
		if _, e := netip.ParseAddrPort(edge.Endpoint); e != nil {
			return nil, errors.New("Stream 出口需使用登记的 IP 地址和端口")
		}
		if _, e := c.target(edge.Endpoint); e != nil {
			return nil, bad
		}
		seen[edge.ListenerID], seen[edge.Endpoint] = true, true
		if i == 0 {
			c.streamEdge = edge
			continue
		}
		choice := *c
		choice.additional = nil
		choice.streamEdge = edge
		c.additional = append(c.additional, &choice)
	}
	return c, nil
}

func (c *config) streamTarget() string {
	if c.Stream != nil && c.Role == "entry" {
		return c.streamEdge.Endpoint
	}
	return c.Target
}

func (c *config) streamTLS() (listen, options string) {
	if c.Stream == nil || c.Stream.Material == nil || c.Stream.Material.ServerName == "" {
		return "", ""
	}
	if c.Role == "transit" {
		return " ssl", "ssl_protocols TLSv1.2 TLSv1.3; ssl_certificate chain.pem; ssl_certificate_key endpoint.key; ssl_session_tickets off; ssl_handshake_timeout 5s;"
	}
	// This is a validated DNS name, never an arbitrary configuration fragment.
	return "", fmt.Sprintf("proxy_ssl on; proxy_ssl_verify on; proxy_ssl_verify_depth 9; proxy_ssl_server_name on; proxy_ssl_name %s; proxy_ssl_protocols TLSv1.2 TLSv1.3; proxy_ssl_trusted_certificate chain.pem;", c.Stream.Material.ServerName)
}

// -t and launch use the same private prefix. No instance is reloaded or
// signaled. The only private key file is removed once startup has succeeded.
func streamFiles(ctx context.Context, c *config, addr, dir string) ([]string, error) {
	args := []string{"-p", dir + "/", "-c", "nginx.conf", "-e", "stderr"}
	if c.Stream != nil {
		if !streamAllowed() {
			return nil, errors.New("Nginx Stream 本机授权已关闭")
		}
		m := c.Stream.Material
		if _, e := spec.ValidateStreamPair(*m, c.Role == "transit", time.Now()); e != nil {
			return nil, e
		}
		if m.ServerName != "" {
			if e := os.WriteFile(filepath.Join(dir, "chain.pem"), []byte(m.Certificate), 0600); e != nil {
				return nil, errors.New("无法写入专用证书目录")
			}
			if c.Role == "transit" {
				if e := os.WriteFile(filepath.Join(dir, "endpoint.key"), []byte(m.PrivateKey), 0600); e != nil {
					return nil, errors.New("无法准备出口凭据")
				}
			}
		}
	}
	if e := os.WriteFile(filepath.Join(dir, "nginx.conf"), []byte(nginxRules(c, addr)), 0600); e != nil {
		return nil, errors.New("无法准备独立 Nginx 配置")
	}
	call, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	program, arguments := nodetools.Command(c.binary, append(slices.Clone(args), "-t"))
	cmd := exec.CommandContext(call, program, arguments...)
	sandbox(cmd)
	if cmd.Run() != nil {
		return nil, errors.New("独立 Nginx 配置预检失败，请检查 Stream、TLS 模块、证书及目录权限")
	}
	return args, nil
}

func (p *routeProcess) streamReady(ctx context.Context, d *net.Dialer, network string) (time.Duration, error) {
	edge := p.cfg.streamEdge
	m := p.cfg.Stream.Material
	if network == "udp" {
		return p.test.check(ctx, d, edge.Endpoint, m.Checks[edge.ListenerID])
	}
	p.tcpTest.mu.Lock()
	defer p.tcpTest.mu.Unlock()
	if time.Since(p.tcpTest.last) < 250*time.Millisecond {
		return p.tcpTest.duration, p.tcpTest.err
	}
	start := time.Now()
	conn, e := d.DialContext(ctx, "tcp", edge.Endpoint)
	if e == nil {
		defer conn.Close()
		if m.ServerName != "" {
			roots := x509.NewCertPool()
			if !roots.AppendCertsFromPEM([]byte(m.Certificate)) {
				return 0, errors.New("无可用证书")
			}
			client := tls.Client(conn, &tls.Config{MinVersion: tls.VersionTLS12, ServerName: m.ServerName, RootCAs: roots})
			e = client.HandshakeContext(ctx)
			if e == nil {
				presented := client.ConnectionState().PeerCertificates
				if len(presented) == 0 || !strings.HasPrefix(strings.TrimSpace(m.Certificate), "-----BEGIN CERTIFICATE-----") {
					e = errors.New("未能验证 Stream 出口")
				}
				if e == nil {
					leaf, check := spec.ValidateStreamPair(*m, false, time.Now())
					if check != nil || !leaf.Equal(presented[0]) {
						e = errors.New("Stream 出口证书版本不一致")
					}
				}
			}
		}
	}
	p.tcpTest.last = time.Now()
	p.tcpTest.err = e
	p.tcpTest.duration = p.tcpTest.last.Sub(start)
	return p.tcpTest.duration, e
}

// Run before replacement closes the prior listener, and again before exec.
func streamPreflight(ctx context.Context, c *config) error {
	addr, _, e := privateAddr(c)
	if e != nil {
		return e
	}
	dir, e := os.MkdirTemp("", "hopaxis-stream-check-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	_, e = streamFiles(ctx, c, addr, dir)
	return e
}
