// Package wgtunnel binds selected Node listeners to an isolated WireGuard
// netstack. Only exact, locally provisioned private addresses can be dialed.
package wgtunnel

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	wgtun "golang.zx2c4.com/wireguard/tun"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

// Parameters are immutable for the lifetime of a Node process.
type Profile struct {
	Transport      string     `json:"-"`
	Compatibility  [4]uint32  `json:"-"`
	Blocked        bool       `json:"-"`
	ManagedVersion uint64     `json:"-"`
	Name           string     `json:"name"`
	Local          netip.Addr `json:"local"`
	PrivateKey     string     `json:"private_key"`
	ListenPort     uint16     `json:"listen_port,omitempty"`
	MTU            int        `json:"mtu,omitempty"`
	Peers          []Peer     `json:"peers,omitempty"`

	// Original single-peer files use these fields instead of peers.
	Peer         netip.Addr       `json:"peer,omitzero"`
	PeerKey      string           `json:"peer_key,omitempty"`
	PresharedKey string           `json:"preshared_key,omitempty"`
	Endpoint     netip.AddrPort   `json:"endpoint,omitzero"`
	Keepalive    uint16           `json:"keepalive,omitempty"`
	Dial         []netip.AddrPort `json:"dial,omitempty"`
	Accept       []uint16         `json:"accept,omitempty"`
	GOSTTCP      []uint16         `json:"gost_tcp,omitempty"`
}

// Peer owns its private address and each host route in Dial exclusively.
// Accept grants only this peer access to the specified relay ports.
type Peer struct {
	Peer         netip.Addr       `json:"peer"`
	PeerKey      string           `json:"peer_key"`
	PresharedKey string           `json:"preshared_key,omitempty"`
	Endpoint     netip.AddrPort   `json:"endpoint,omitzero"`
	Keepalive    uint16           `json:"keepalive,omitempty"`
	Dial         []netip.AddrPort `json:"dial,omitempty"`
	Accept       []uint16         `json:"accept,omitempty"`
	GOSTTCP      []uint16         `json:"gost_tcp,omitempty"`
}

type Network struct {
	runtime    interface{ Alive() bool }
	Local      netip.Addr
	ListenPort uint16
	device     *device.Device
	stack      *netstack.Net
	dial       map[netip.AddrPort]netip.Addr
	accept     map[uint16]map[netip.Addr]bool
	gost       map[netip.AddrPort]bool
	grants     map[string]string

	mu        sync.Mutex
	ports     map[uint16]*relayPort
	closed    bool
	listeners sync.WaitGroup
}
type Networks map[string]*Network

func (ns Networks) Close() {
	for _, n := range ns {
		n.close()
	}
}
func Load(path string) (Networks, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("读取 WireGuard 配置失败: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || (info.Mode().Perm() != 0600 && info.Mode().Perm() != 0400) || info.Size() > 1<<20 {
		return nil, errors.New("WireGuard 配置须为私有普通文件，最大 1 MiB，权限 0600 或 0400")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil || len(raw) > 1<<20 {
		return nil, errors.New("读取 WireGuard 配置失败")
	}
	defer clear(raw)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var profiles []Profile
	if dec.Decode(&profiles) != nil || dec.Decode(&struct{}{}) != io.EOF || len(profiles) == 0 || len(profiles) > 16 {
		return nil, errors.New("WireGuard 配置无效，请提供 1 至 16 条配置")
	}
	ns := Networks{}
	used := map[string]bool{}
	for i, p := range profiles {
		if !spec.WireGuardName(p.Name) || ns[p.Name] != nil || used[p.PrivateKey] {
			ns.Close()
			return nil, fmt.Errorf("第 %d 个 WireGuard 名称无效、重复或私钥复用", i+1)
		}
		used[p.PrivateKey] = true
		n, e := start(p)
		if e != nil {
			ns.Close()
			return nil, fmt.Errorf("WireGuard 配置 %s: %w", p.Name, e)
		}
		ns[p.Name] = n
	}
	return ns, nil
}
func decodeKey(s string) ([]byte, error) {
	k, e := base64.StdEncoding.Strict().DecodeString(s)
	if e != nil || len(k) != 32 || len(s) != 44 || subtle.ConstantTimeCompare(k, make([]byte, 32)) == 1 {
		return nil, errors.New("WireGuard 密钥须为 32 字节的标准 Base64 编码")
	}
	return k, nil
}
func (p Profile) peers() ([]Peer, error) {
	if p.Peers == nil {
		return []Peer{{
			Peer: p.Peer, PeerKey: p.PeerKey, PresharedKey: p.PresharedKey,
			Endpoint: p.Endpoint, Keepalive: p.Keepalive, Dial: p.Dial, Accept: p.Accept, GOSTTCP: p.GOSTTCP,
		}}, nil
	}
	if len(p.Peers) == 0 || len(p.Peers) > 64 {
		return nil, errors.New("peers 需要 1–64 个对端")
	}
	if p.Peer.IsValid() || p.PeerKey != "" || p.PresharedKey != "" || p.Endpoint.IsValid() ||
		p.Keepalive != 0 || p.Dial != nil || p.Accept != nil || p.GOSTTCP != nil {
		return nil, errors.New("peers 不能与顶层单对端配置混用")
	}
	return p.Peers, nil
}

func start(p Profile) (*Network, error) {
	if !spec.WireGuardIP(p.Local) {
		return nil, errors.New("local 需要私有 IP")
	}
	if p.MTU == 0 {
		p.MTU = 1380
	}
	if p.MTU < 1280 || p.MTU > 1420 {
		return nil, errors.New("MTU 范围 1280–1420")
	}
	if p.ListenPort != 0 && p.ListenPort < 1024 {
		return nil, errors.New("物理承载端口须为高位 UDP 端口")
	}
	peers, err := p.peers()
	if err != nil {
		return nil, err
	}
	private, err := decodeKey(p.PrivateKey)
	if err != nil {
		return nil, err
	}
	defer clear(private)
	sk, err := ecdh.X25519().NewPrivateKey(private)
	if err != nil {
		return nil, errors.New("无效的 WireGuard 私钥")
	}

	n := &Network{Local: p.Local, ListenPort: p.ListenPort, dial: map[netip.AddrPort]netip.Addr{}, accept: map[uint16]map[netip.Addr]bool{}}
	var conf bytes.Buffer
	defer func() { clear(conf.Bytes()) }()
	fmt.Fprintf(&conf, "private_key=%x\nlisten_port=%d\n", private, p.ListenPort)
	keys := map[string]bool{}
	routes := map[netip.Addr]bool{}
	grants := 0
	for i, peer := range peers {
		grants += len(peer.Dial) + len(peer.Accept)
		if grants > 4096 {
			return nil, errors.New("每份配置最多授权 4096 个私网端点")
		}
		if keys[peer.PeerKey] {
			return nil, errors.New("对端公钥不能重复")
		}
		keys[peer.PeerKey] = true
		if err := n.addPeer(&conf, sk, routes, peer, p.ListenPort, p.Name); err != nil {
			return nil, fmt.Errorf("第 %d 个对端: %w", i+1, err)
		}
	}
	if p.Blocked {
		conf.Reset()
		n.grants = nil
	}
	bind := conn.NewDefaultBind()
	switch p.Transport {
	case "", "wireguard":
	case "mimic":
		bind, err = newMimicBind(p)
		if err != nil {
			return nil, err
		}
		n.runtime, _ = bind.(interface{ Alive() bool })
	case "forwardxwg":
		bind, err = newFXWGBind(p.Compatibility)
		if err != nil {
			return nil, err
		}
		n.runtime, _ = bind.(interface{ Alive() bool })
	default:
		return nil, errors.New("专网适配方式不支持")
	}
	tun, stack, e := netstack.CreateNetTUN([]netip.Addr{p.Local}, nil, p.MTU)
	if e != nil {
		return nil, errors.New("初始化 WireGuard 用户态网络失败")
	}
	// CreateNetTUN queues one initial EventUp. If the device consumes it
	// during IpcSetOperation, a failed bind resets its port to zero and the
	// explicit Up can silently retry on an ephemeral port. Apply the whole
	// configuration while down, then start exactly once on the chosen port.
	var event wgtun.Event
	select {
	case event = <-tun.Events():
	default:
	}
	if event != wgtun.EventUp {
		tun.Close()
		return nil, errors.New("WireGuard 私网启动状态异常")
	}
	n.stack = stack
	n.device = device.NewDevice(tun, bind, device.NewLogger(device.LogLevelSilent, ""))
	if !p.Blocked && (n.device.IpcSetOperation(bytes.NewReader(conf.Bytes())) != nil || n.device.Up() != nil) {
		n.device.Close()
		return nil, errors.New("启动 WireGuard 失败，请检查本地 UDP 端口和凭据")
	}
	return n, nil
}

func (n *Network) addPeer(conf *bytes.Buffer, sk *ecdh.PrivateKey, routes map[netip.Addr]bool, p Peer, listen uint16, name string) error {
	if !spec.WireGuardIP(p.Peer) || n.Local == p.Peer || n.Local.BitLen() != p.Peer.BitLen() {
		return errors.New("local 与 peer 需要同地址族、互不相同的私有 IP")
	}
	if len(p.Dial)+len(p.Accept) == 0 {
		return errors.New("请明确授权 dial 或 accept 端点")
	}
	if p.Keepalive > 300 {
		return errors.New("保活间隔最大 300 秒")
	}
	if (len(p.Dial) > 0 || p.Keepalive != 0) && !p.Endpoint.IsValid() {
		return errors.New("主动拨号或保活需要 endpoint")
	}
	if len(p.Accept) > 0 && listen == 0 {
		return errors.New("被动接入需要 listen_port")
	}
	pub, err := decodeKey(p.PeerKey)
	if err != nil {
		return err
	}
	peer, err := ecdh.X25519().NewPublicKey(pub)
	if err != nil || sk.PublicKey().Equal(peer) {
		return errors.New("无效或指向自身的对端公钥")
	}
	if key, err := sk.ECDH(peer); err != nil {
		return errors.New("无法使用该对端公钥")
	} else {
		clear(key)
	}
	fmt.Fprintf(conf, "public_key=%x\n", pub)
	if p.PresharedKey != "" {
		k, e := decodeKey(p.PresharedKey)
		if e != nil {
			return e
		}
		fmt.Fprintf(conf, "preshared_key=%x\n", k)
		clear(k)
	}
	if p.Endpoint.IsValid() {
		addr := p.Endpoint.Addr()
		if p.Endpoint.Port() == 0 || addr.IsMulticast() || addr.IsUnspecified() || addr.Is4In6() || addr.Zone() != "" || (!addr.IsGlobalUnicast() && !addr.IsLoopback()) {
			return errors.New("外层 endpoint 必须为单播 IP 和端口")
		}
		fmt.Fprintf(conf, "endpoint=%s\n", p.Endpoint)
	}
	if p.Keepalive > 0 {
		fmt.Fprintf(conf, "persistent_keepalive_interval=%d\n", p.Keepalive)
	}
	// WireGuard associates IPs, not ports, with peers. Refuse overlap even
	// when two grants name different ports so no peer can steal a host route.
	hosts := map[netip.Addr]bool{p.Peer: true}
	for _, endpoint := range p.Dial {
		ip := endpoint.Addr()
		if !spec.WireGuardIP(ip) || ip == n.Local || ip.BitLen() != n.Local.BitLen() || endpoint.Port() == 0 || n.dial[endpoint].IsValid() {
			return errors.New("dial 必须为不重复、同地址族的私网 IP 和端口，不能指向本机")
		}
		n.dial[endpoint] = p.Peer
		hosts[ip] = true
	}
	for _, port := range p.Accept {
		if port == 0 || n.accept[port][p.Peer] {
			return errors.New("accept 内的端口无效或重复")
		}
		if n.accept[port] == nil {
			n.accept[port] = map[netip.Addr]bool{}
		}
		n.accept[port][p.Peer] = true
	}
	// Opting in never creates a route, a dial grant or an accept grant.
	// Only this peer's own endpoint may terminate a managed TCP carrier.
	for _, port := range p.GOSTTCP {
		addr := netip.AddrPortFrom(p.Peer, port)
		dial, accept := n.dial[addr] == p.Peer, n.CanAccept(p.Peer, port)
		if n.gost[addr] || (!dial && !accept) {
			return errors.New("gost_tcp 端口必须已授权给同一对端的 dial 或 accept，且不能重复")
		}
		if n.gost == nil {
			n.gost = make(map[netip.AddrPort]bool)
			n.grants = make(map[string]string)
		}
		n.gost[addr] = true
		if dial {
			n.grants[spec.GOSTWGGrant(name, n.Local, addr, false)] = spec.GOSTWGPeers(sk.PublicKey().Bytes(), pub)
		}
		if accept {
			local := netip.AddrPortFrom(n.Local, port)
			n.grants[spec.GOSTWGGrant(name, p.Peer, local, true)] = spec.GOSTWGPeers(pub, sk.PublicKey().Bytes())
		}
	}
	for ip := range hosts {
		if routes[ip] {
			return errors.New("不同对端不能共用同一个 peer 或 dial 私网 IP")
		}
		routes[ip] = true
		fmt.Fprintf(conf, "allowed_ip=%s/%d\n", ip, ip.BitLen())
	}
	return nil
}

func (n *Network) CanDial(address string) bool {
	addr, e := netip.ParseAddrPort(address)
	return e == nil && n.dial[addr].IsValid()
}

// Managed relays must terminate on the authorized adjacent peer itself.
// Only a native direct target may live behind a peer.
func (n *Network) CanDialPeer(address string) bool {
	addr, e := netip.ParseAddrPort(address)
	return e == nil && n.dial[addr] == addr.Addr()
}

func (n *Network) CanDialGOST(address string) bool {
	addr, err := netip.ParseAddrPort(address)
	return err == nil && n.gost[addr] && n.dial[addr] == addr.Addr()
}

func (n *Network) CanAcceptGOST(peer netip.Addr, port uint16) bool {
	return n.gost[netip.AddrPortFrom(peer, port)] && n.CanAccept(peer, port)
}

func (ns Networks) GOSTWGGrants() map[string]string {
	var grants map[string]string
	for _, n := range ns {
		for scope, peers := range n.grants {
			if grants == nil {
				grants = make(map[string]string)
			}
			grants[scope] = peers
		}
	}
	return grants
}

func (n *Network) DialContext(ctx context.Context, network, target string) (net.Conn, error) {
	if (network != "tcp" && network != "udp") || !n.CanDial(target) {
		return nil, errors.New("私网目标未在本机授权")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	return n.stack.DialContext(ctx, network, target)
}
func (n *Network) CanListen(port uint16) bool                  { return len(n.accept[port]) != 0 }
func (n *Network) CanAccept(peer netip.Addr, port uint16) bool { return n.accept[port][peer] }
