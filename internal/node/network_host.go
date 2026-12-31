package node

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/hostnet"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/ingress"
	"github.com/Loong1996/HopAxis/v2/internal/nodegrant"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const networkStateKey = "host.network.v1"

type approvedSet struct {
	Generation int64
	Key        string
}
type approvedNetwork struct {
	Instance         string
	Current, Pending approvedSet
}

type networkHost struct {
	binding   bbrHostBinding
	instance  string
	state     approvedNetwork
	applied   approvedSet // only successful writes on the current authenticated connection
	db        *persist.Store
	firewall  *driver.HostFirewall
	protected map[int]bool
	ports     map[string]bool
	entry     *ingressActivation
	owner     chan struct{}
	slots     chan struct{}
	mu        sync.Mutex
	info      networkHello
	checked   time.Time
}

func (h *networkHost) hello(ctx context.Context) networkHello {
	h.mu.Lock()
	defer h.mu.Unlock()
	if time.Since(h.checked) > 20*time.Second {
		h.info.Backends = h.firewall.Inspect(ctx)
		h.checked = time.Now()
	}
	info := h.info
	info.Instance = h.instance
	info.Nonce = rand.Text()
	return info
}

func hostProtected(controller string) map[int]bool {
	// Keep the previous default protected during staggered controller upgrades.
	v := map[int]bool{2222: true, 9800: true, 9810: true}
	if u, e := url.Parse(controller); e == nil {
		if port, e := strconv.Atoi(u.Port()); e == nil {
			v[port] = true
		}
	}
	return v
}

func newNetworkHost(o BBRHostOptions, b *bbrHostServer) (*networkHost, error) {
	h := &networkHost{binding: b.binding, db: b.worker.db, owner: make(chan struct{}, 1), slots: make(chan struct{}, 8),
		protected: hostProtected(o.Controller)}
	h.instance = spec.FirewallFeature + b.binding.Instance[len(b.binding.Instance)-32:]
	if err := persist.Load(h.db, networkStateKey, &h.state); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if h.state.Instance != h.instance {
		h.state = approvedNetwork{Instance: h.instance}
	}
	opts := driver.Options{DataDir: bbrHostData, EnableNFT: nodegrant.Enabled(nodegrant.NFT), EnableIPTables: nodegrant.Enabled(nodegrant.IPTables)}
	h.firewall = driver.NewHostFirewall(opts, h.protected)
	if e := h.firewall.Recover(); e != nil {
		return nil, e
	}
	if e := reclaimIngress(h.db); e != nil {
		return nil, e
	}
	if nodegrant.Enabled(nodegrant.Ingress) {
		var e error
		h.ports, e = localIngressScope()
		if e == nil {
			h.info.Ingress = ingress.Available()
		}
	}
	return h, nil
}

// Only known, signed assignments may be restored after an offline restart.
// A pending assignment can still be abandoned if the Node's DB commit fails.
func (h *networkHost) verified(q networkRequest, now time.Time) (approvedSet, bool) {
	p := q.Permit
	if p == nil {
		return approvedSet{}, false
	}
	var current approvedSet
	var known bool
	switch q.Operation {
	case "apply":
		if q.Ingress != nil {
			return current, false
		}
		current = approvalID(p)
		known = current == h.state.Current || current == h.state.Pending
		if !known && p.Generation <= h.state.Current.Generation {
			return current, false
		}
	case "ingress":
		if q.Ingress == nil || len(q.Rules) != 0 || len(q.Gates) != 0 {
			return current, false
		}
	default:
		return current, false
	}
	return current, hostnet.Verify(h.binding.Node, h.instance, h.binding.Pin, p, q.Rules, q.Ingress, now, known)
}

func approvalID(p *spec.HostPermit) approvedSet {
	if p == nil {
		return approvedSet{}
	}
	data, _ := json.Marshal(p)
	return approvedSet{p.Generation, identity.Hash(string(data))}
}

func (h *networkHost) save(state approvedNetwork) error {
	if state == h.state {
		return nil
	}
	if err := persist.Save(h.db, networkStateKey, state); err != nil {
		return errors.New("无法持久记录宿主机网络版本")
	}
	h.state = state
	return nil
}

func (h *networkHost) cleanup() error {
	h.applied = approvedSet{}
	h.entry = nil
	return errors.Join(reclaimIngress(h.db), h.firewall.Close())
}

func (h *networkHost) handle(ctx context.Context, q networkRequest, peer string, uid uint32) (out networkResult) {
	fail := func(reason string) networkResult { return networkResult{Error: reason} }
	var err error
	if (q.Operation == "health" || q.Operation == "sample") && h.applied.Key == "" {
		return networkResult{Detached: true}
	}
	switch q.Operation {
	case "health":
		if h.firewall.Health() != nil {
			return fail("宿主机转发规则状态异常")
		}
	case "sample":
		out.Counts, err = h.firewall.Sample()
		if err != nil {
			return fail("宿主机转发计量采样失败")
		}
	case "confirm", "discard":
		// A receipt must name the exact successfully applied assignment.
		// Neither a failed write nor an unrelated ingress RPC can commit it.
		if h.applied.Key == "" || h.applied != approvalID(q.Permit) || h.state.Pending != h.applied || q.Permit.Peer != peer {
			return fail("宿主机没有待确认的对应版本")
		}
		state := h.state
		if q.Operation == "confirm" {
			state.Current = state.Pending
		} else {
			// First NAT activation failed to persist on the node. No earlier
			// network permit exists, so only removal is authorized here.
			out.Counts, err = h.firewall.Apply(ctx, nil, nil)
			if err != nil {
				return fail("宿主机无法撤销待确认版本")
			}
			h.applied = approvedSet{}
		}
		state.Pending = approvedSet{}
		if h.save(state) != nil {
			return fail("宿主机网络版本确认失败")
		}
	case "release":
		h.entry = nil
		if reclaimIngress(h.db) != nil {
			return fail("宿主机入站清理未完成")
		}
	case "apply", "ingress":
		next, ok := h.verified(q, time.Now())
		if !ok || q.Permit.Peer != peer {
			return fail("宿主机网络签名、身份、版本或期限不匹配")
		}
		if q.Operation == "ingress" {
			return h.applyIngress(ctx, *q.Ingress)
		}
		if !ownsListeners(uid, q.Rules, q.Gates) {
			return fail("宿主机未找到本节点保留的业务或准入端口")
		}
		previous := h.state
		state := h.state
		if next == state.Current {
			state.Pending = approvedSet{}
		} else {
			state.Pending = next
		}
		if err = h.save(state); err != nil {
			return fail(err.Error())
		}
		out.Counts, err = h.firewall.Apply(ctx, q.Rules, q.Gates)
		if err != nil {
			if h.save(previous) != nil {
				return fail("宿主机版本记录回退失败")
			}
			return fail("宿主机无法应用网络规则，请核对内核、转发开关、工具和端口权限")
		}
		h.applied = next
		out.Pending = next == h.state.Pending
	default:
		return fail("不支持的宿主机网络动作")
	}
	return out
}

func (h *networkHost) applyIngress(ctx context.Context, c spec.IngressCommand) (out networkResult) {
	if c.Policy != nil {
		p := *c.Policy
		if !slices.Contains(h.info.Ingress, p.Backend) || withinIngress(h.ports, h.protected, p) != nil {
			return networkResult{Error: "宿主机入站后端或端口未授权"}
		}
		// Reconstruct only the approved public entry tuples. Authorization
		// against the live assignment already ran on both controller and Node.
		var list []spec.Listener
		for _, r := range p.Rules {
			name := r.Driver
			if name == "" {
				name = "native"
			}
			a, e := netip.ParseAddr(r.Bind)
			if e != nil || a.IsLoopback() || a.IsMulticast() || a.Is4In6() || a.Zone() != "" {
				return networkResult{Error: "入口地址不可用"}
			}
			list = append(list, spec.Listener{NodeID: h.binding.Node, ID: r.Listener, ServiceID: r.Service, Role: "entry", Driver: name, Bind: r.Bind, Port: r.Port, Protocol: r.Protocol})
		}
		if e := ingress.Authorize(h.binding.Node, list, p); e != nil {
			return networkResult{Error: "入站规则不符合宿主机约束"}
		}
	}
	if c.Lease && (h.entry == nil || h.entry.id != c.ID || c.Policy != nil) {
		return networkResult{Error: "原入站租约已撤销，请重新预览"}
	}
	next, e := runIngress(ctx, h.db, h.entry, c)
	h.entry = next
	if next != nil {
		out.Active = next.id
	}
	if e != nil {
		out.Error = e.Error()
	}
	return out
}

// The controller binds the enrolled key. Local untrusted processes can
// obtain a challenge but cannot replace or disconnect an active session.
func (h *networkHost) serveClient(ctx context.Context, c net.Conn) {
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	hello := h.hello(ctx)
	if c.SetDeadline(time.Now().Add(4*time.Second)) != nil || sendNetwork(c, hello) != nil {
		return
	}
	uid, ok := networkPeer(c)
	if !ok {
		return
	}
	peer := ""
	for ctx.Err() == nil {
		var q networkRequest
		if readNetwork(c, &q, maxNetworkMessage) != nil {
			return
		}
		if peer == "" {
			if q.Permit == nil || !identity.VerifyProof(q.Permit.Peer, q.Public, q.Signature, hostnet.Challenge(h.instance, hello.Nonce)) ||
				!hostnet.Verify(h.binding.Node, h.instance, h.binding.Pin, q.Permit, q.Rules, q.Ingress, time.Now(), true) {
				return
			}
			select {
			case h.owner <- struct{}{}:
				defer func() {
					if err := h.cleanup(); err != nil {
						log.Printf("宿主机网络规则回收失败，请检查本机受管表")
					}
					<-h.owner
				}()
			default:
				return
			}
			peer = q.Permit.Peer
			if _, valid := h.verified(q, time.Now()); !valid {
				return
			}
			if c.SetReadDeadline(time.Time{}) != nil {
				return
			}
		}
		work, cancel := context.WithTimeout(ctx, 25*time.Second)
		res := h.handle(work, q, peer, uid)
		cancel()
		if c.SetWriteDeadline(time.Now().Add(3*time.Second)) != nil || sendNetwork(c, res) != nil {
			return
		}
	}
}

func (h *networkHost) serve(ctx context.Context, l net.Listener) error {
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	defer l.Close()
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		c, e := l.Accept()
		if e != nil {
			if ctx.Err() != nil {
				return nil
			}
			return e
		}
		select {
		case h.slots <- struct{}{}:
			wg.Go(func() { defer func() { <-h.slots }(); h.serveClient(ctx, c) })
		default:
			c.Close()
		}
	}
}

func localIngressScope() (map[string]bool, error) {
	s, ok := os.LookupEnv("HOPAXIS_INGRESS_PORTS")
	if !ok {
		return nil, nil
	}
	return ingress.PortScope(strings.TrimSpace(s))
}
func withinIngress(scope map[string]bool, protected map[int]bool, p spec.IngressPolicy) error {
	if scope == nil {
		// Omitted means the exact tuples of the approved, active business
		// entries. No range, wildcard or management port is granted here.
		scope = make(map[string]bool, len(p.Rules))
		for _, r := range p.Rules {
			scope[r.Protocol+"/"+strconv.Itoa(r.Port)] = true
		}
	}
	return ingress.WithinScope(scope, protected, p)
}
