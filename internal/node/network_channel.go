package node

import (
	"bytes"
	"context"
	"crypto"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/hostnet"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Abstract sockets are intentionally scoped to the host network namespace.
// A bridge network can use the BBR socket, but its interfaces and port
// numbers must never be interpreted as the host's own business listeners.
func networkAddress(id, pin string) string {
	return "@hopaxis.net.v1." + identity.Hash(id+"\x00"+pin)
}

var errNetworkHost = driver.ErrFirewallDisconnected

const maxNetworkMessage = 16 << 20

type networkHello struct {
	Nonce, Instance string
	Backends        []spec.KernelStatus
	Ingress         []string
}
type networkRequest struct {
	Operation         string
	Permit            *spec.HostPermit       `json:",omitempty"`
	Rules             []spec.FirewallRule    `json:",omitempty"`
	Gates             map[string]driver.Gate `json:",omitempty"`
	Ingress           *spec.IngressCommand   `json:",omitempty"`
	Public, Signature []byte
}
type networkResult struct {
	Error    string           `json:",omitempty"`
	Counts   []driver.Reading `json:",omitempty"`
	Active   string           `json:",omitempty"`
	Detached bool             `json:",omitempty"`
	Pending  bool             `json:",omitempty"`
}

func sendNetwork(conn io.Writer, v any) error {
	data, e := json.Marshal(v)
	if e != nil || len(data) > maxNetworkMessage {
		return errNetworkHost
	}
	if e = binary.Write(conn, binary.BigEndian, uint32(len(data))); e != nil {
		return e
	}
	_, e = io.Copy(conn, bytes.NewReader(data))
	return e
}
func readNetwork(conn io.Reader, v any, limit uint32) error {
	var n uint32
	if binary.Read(conn, binary.BigEndian, &n) != nil || n == 0 || n > limit {
		return errNetworkHost
	}
	in := &io.LimitedReader{R: conn, N: int64(n)}
	d := json.NewDecoder(in)
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF || in.N != 0 {
		return errNetworkHost
	}
	return nil
}

// The credential is the enrolled Node key, never the controller private key.
// The first authorized request proves possession against a fresh challenge.
type networkClient struct {
	mu                     sync.Mutex
	conn                   net.Conn
	addr                   string
	info                   networkHello
	key                    crypto.Signer
	signed                 bool
	pending                *spec.HostPermit
	enabledNFT, enabledIPT bool
}

func dialNetwork(address string) (net.Conn, networkHello, error) {
	var info networkHello
	c, err := net.DialTimeout("unix", address, 300*time.Millisecond)
	if err != nil {
		return nil, info, errNetworkHost
	}
	if !bbrTrustedHost(c.(*net.UnixConn)) || c.SetDeadline(time.Now().Add(2*time.Second)) != nil ||
		readNetwork(c, &info, 16384) != nil || len(info.Nonce) < 24 || spec.FirewallInstance([]string{info.Instance}) == "" {
		c.Close()
		return nil, info, errNetworkHost
	}
	return c, info, nil
}

// A system service can have started but still be recovering its previous
// tables. Only nodes restoring signed NAT rules need to wait for it. Never
// fall back to applying an approved host grant in a different namespace.
func (n *Node) awaitFirewall(ctx context.Context, a spec.Assignment) error {
	if a.Host == nil || len(spec.FirewallRules(a.Listeners)) == 0 {
		return nil
	}
	if runtime.GOOS != "linux" || a.Generation != a.Host.Generation {
		return errNetworkHost
	}
	deadline, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	for n.network == nil {
		select {
		case <-deadline.Done():
			return errNetworkHost
		case <-time.After(150 * time.Millisecond):
			n.discoverNetwork(true)
		}
	}
	if n.network.info.Instance != a.Host.Instance {
		return errNetworkHost
	}
	return nil
}

func (n *Node) discoverNetwork(force bool) {
	if runtime.GOOS != "linux" || n.o.ID == "" || n.o.Fingerprint == "" || n.driver == nil {
		return
	}
	if !force && time.Since(n.networkChecked) < 30*time.Second {
		return
	}
	n.networkChecked = time.Now()
	addr := networkAddress(n.o.ID, n.o.Fingerprint)
	c, info, e := dialNetwork(addr)
	if e != nil {
		return
	}
	c.Close()
	if n.network != nil {
		f := n.network
		f.mu.Lock()
		if f.info.Instance == info.Instance {
			f.info.Backends = info.Backends
			f.info.Ingress = info.Ingress
		}
		f.mu.Unlock()
		n.configureHostIngress()
		return
	}
	f := &networkClient{info: info, addr: addr, enabledNFT: n.o.Driver.EnableNFT, enabledIPT: n.o.Driver.EnableIPTables}
	if n.auth.Pair.Cert != "" {
		if f.setIdentity(n.auth.Pair) != nil {
			return
		}
	}
	if n.driver.AttachFirewall(f) {
		n.network = f
		n.configureHostIngress()
	}
}
func (f *networkClient) setIdentity(pair identity.Pair) error {
	cert, e := pair.TLS()
	if e != nil {
		return e
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.key, _ = cert.PrivateKey.(crypto.Signer)
	if f.key == nil {
		return errNetworkHost
	}
	return nil
}
func (f *networkClient) Status(backend string) (spec.KernelStatus, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, v := range f.info.Backends {
		if v.Driver == backend {
			if backend == "nftables" && !f.enabledNFT || backend == "iptables" && !f.enabledIPT {
				v.State, v.Reason = "permission", "local_flag"
			}
			return v, true
		}
	}
	return spec.KernelStatus{}, false
}

func (f *networkClient) close() {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.disconnect()
}
func (f *networkClient) disconnect() {
	if f.conn != nil {
		f.conn.Close()
	}
	f.conn = nil
	f.signed = false
	f.pending = nil
}
func (f *networkClient) call(ctx context.Context, q networkRequest) (networkResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var result networkResult
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if q.Operation == "confirm" || q.Operation == "discard" {
		if !f.signed || f.pending == nil || approvalID(f.pending) != approvalID(q.Permit) {
			return result, errNetworkHost
		}
	}
	if f.conn == nil {
		if q.Permit == nil || f.key == nil {
			return result, errNetworkHost
		}
		c, h, e := dialNetwork(f.addr)
		if e != nil {
			return result, e
		}
		if h.Instance != f.info.Instance {
			c.Close()
			return result, errNetworkHost
		}
		f.conn = c
		f.info.Nonce = h.Nonce
	}
	if !f.signed {
		if q.Permit == nil {
			return result, errNetworkHost
		}
		var e error
		q.Public, q.Signature, e = identity.SignProof(f.key, hostnet.Challenge(f.info.Instance, f.info.Nonce))
		if e != nil {
			f.disconnect()
			return result, errNetworkHost
		}
	}
	until := time.Now().Add(28 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(until) {
		until = d
	}
	if f.conn.SetDeadline(until) != nil || sendNetwork(f.conn, q) != nil || readNetwork(f.conn, &result, maxNetworkMessage) != nil {
		f.disconnect()
		return result, errNetworkHost
	}
	if result.Detached {
		// A new authenticated channel may already be serving an ingress
		// lease while NAT has not yet been restored on this connection.
		return result, errNetworkHost
	}
	if result.Error != "" {
		return result, errors.New(result.Error)
	}
	f.signed = true
	switch q.Operation {
	case "apply":
		f.pending = nil
		if result.Pending {
			f.pending = q.Permit
		}
	case "confirm", "discard":
		f.pending = nil
	}
	return result, nil
}
func (f *networkClient) Apply(ctx context.Context, p *spec.HostPermit, rules []spec.FirewallRule, gates map[string]driver.Gate) ([]driver.Reading, error) {
	r, e := f.call(ctx, networkRequest{Operation: "apply", Permit: p, Rules: rules, Gates: gates})
	return r.Counts, e
}
func (f *networkClient) Discard(ctx context.Context, p *spec.HostPermit) ([]driver.Reading, error) {
	r, e := f.call(ctx, networkRequest{Operation: "discard", Permit: p})
	return r.Counts, e
}
func (f *networkClient) Health() error {
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	_, e := f.call(ctx, networkRequest{Operation: "health"})
	return e
}
func (f *networkClient) Sample() ([]driver.Reading, error) {
	ctx, stop := context.WithTimeout(context.Background(), 8*time.Second)
	defer stop()
	r, e := f.call(ctx, networkRequest{Operation: "sample"})
	return r.Counts, e
}
func (f *networkClient) finish(p *spec.HostPermit) {
	if f == nil || p == nil {
		return
	}
	f.mu.Lock()
	connected := f.signed && f.pending != nil && approvalID(f.pending) == approvalID(p)
	f.mu.Unlock()
	if !connected {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = f.call(ctx, networkRequest{Operation: "confirm", Permit: p})
}

func (n *Node) firewallContext(ctx context.Context, a spec.Assignment) context.Context {
	if n.network == nil {
		return ctx
	}
	if a.Host != nil && a.Host.Generation == a.Generation {
		return driver.WithFirewallPermit(ctx, a.Host)
	}
	return driver.WithFirewallPermit(ctx, nil)
}

func (n *Node) networkDrivers(list []string) []string {
	if n.network != nil && len(list) < spec.MaxNodeCapabilities && !slices.Contains(list, n.network.info.Instance) {
		return append(list, n.network.info.Instance)
	}
	return list
}
