package node

import (
	"crypto/ecdh"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"maps"
	"net/netip"
	"reflect"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/wgtunnel"
)

type wgLocal struct {
	Blocked        bool
	RevokedThrough uint64
	Version, Epoch uint64
	Key, Public    string
	Active         *spec.ManagedWGCommand
	ActiveKey      string
}
type wgRuntime struct {
	mimic    string
	fxwg     string
	failures map[string]bool
	states   map[string]wgLocal
	receipts []spec.ManagedWGReceipt
}

func (n *Node) initManagedWG() {
	n.managedWG.failures = map[string]bool{}
	if driver.ManagedWGAllowed() {
		n.managedWG.fxwg = wgtunnel.FXWGStatus()
		n.managedWG.mimic = wgtunnel.MimicStatus()
	}
}

func wgProfile(c *spec.ManagedWGCommand, key string) *wgtunnel.Profile {
	if c == nil {
		return nil
	}
	p := &wgtunnel.Profile{Transport: c.Transport, Compatibility: c.Compatibility, ManagedVersion: c.Version, Name: c.Name, PrivateKey: key, Local: c.Local, ListenPort: c.Listen, MTU: c.MTU}
	for _, m := range c.Peers {
		peer := wgtunnel.Peer{Peer: m.Address, PeerKey: m.Public, Endpoint: m.Endpoint, Accept: m.Accept, GOSTTCP: m.Carrier}
		for _, p := range m.Dial {
			peer.Dial = append(peer.Dial, netip.AddrPortFrom(m.Address, p))
		}
		if len(peer.Dial) > 0 {
			peer.Keepalive = 25
		}
		p.Peers = append(p.Peers, peer)
	}
	return p
}

func (n *Node) restoreManagedWG() error {
	n.managedWG.states = map[string]wgLocal{}
	e := persist.Load(n.db, spec.ManagedWGFeature, &n.managedWG.states)
	if errors.Is(e, sql.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	for _, name := range slices.Sorted(maps.Keys(n.managedWG.states)) {
		st := n.managedWG.states[name]
		if st.Key == "" {
			continue
		}
		r := spec.ManagedWGReceipt{Name: name, Version: st.Version, Public: st.Public, State: "prepared"}
		if st.Active != nil {
			p := wgProfile(st.Active, st.ActiveKey)
			p.Blocked = st.Blocked
			if e := n.driver.SetManagedWG(name, p); e != nil {
				r.State = "failed"
				r.Reason = e.Error()
			} else if st.Active.Version == st.Version {
				r.State = "active"
			}
		}
		if st.Blocked && r.State != "failed" {
			r.State = "blocked"
			r.Public = ""
		}
		n.managedWG.receipts = append(n.managedWG.receipts, r)
	}
	return nil
}

func (n *Node) managedWGReport(r *spec.Report) {
	if !driver.ManagedWGAllowed() {
		return
	}
	r.Status.Drivers = append(r.Status.Drivers, spec.ManagedWGFeature)
	if n.managedWG.mimic == "ready" {
		r.Status.Drivers = append(r.Status.Drivers, spec.MimicFeature)
	} else if n.managedWG.mimic != "" && n.managedWG.mimic != "disabled" {
		r.Status.Drivers = append(r.Status.Drivers, "mimic-needs-"+n.managedWG.mimic)
	}
	if n.managedWG.fxwg == "ready" {
		r.Status.Drivers = append(r.Status.Drivers, spec.ForwardxWGFeature)
	} else if n.managedWG.fxwg != "" && n.managedWG.fxwg != "disabled" {
		r.Status.Drivers = append(r.Status.Drivers, "forwardxwg-needs-"+n.managedWG.fxwg)
	}
	for k, state := range n.managedWG.states {
		if state.Active == nil || state.Blocked || state.Active.Version != state.Version || n.managedWG.failures[k] || (state.Active.Transport != "forwardxwg" && state.Active.Transport != "mimic") {
			continue
		}
		if !n.driver.AdapterReady(k) {
			n.managedWG.failures[k] = true
			n.managedWG.receipts = append(n.managedWG.receipts, spec.ManagedWGReceipt{Name: k, Version: state.Version, State: "failed", Reason: "component"})
		}
	}
	if n.negotiated(spec.ManagedWGFeature) && len(n.managedWG.receipts) > 0 {
		out := n.managedWG.receipts[0]
		r.ManagedWG = &out
	}
}
func (n *Node) managedWGReply(reply spec.Reply) error {
	if !n.negotiated(spec.ManagedWGFeature) {
		return nil
	}
	if ack := reply.ManagedWGAck; ack != nil && len(n.managedWG.receipts) > 0 && n.managedWG.receipts[0] == *ack {
		n.managedWG.receipts = n.managedWG.receipts[1:]
		if len(n.managedWG.receipts) > 0 {
			n.communication.quick = true
		}
	}
	if reply.ManagedWG == nil || len(n.managedWG.receipts) > 0 {
		return nil
	}
	r, err := n.applyManagedWG(*reply.ManagedWG)
	if err != nil {
		return err
	}
	n.managedWG.receipts = append(n.managedWG.receipts, r)
	n.communication.quick = true
	return nil
}
func (n *Node) applyManagedWG(c spec.ManagedWGCommand) (spec.ManagedWGReceipt, error) {
	r := spec.ManagedWGReceipt{Name: c.Name, Version: c.Version}
	fail := func(code string) (spec.ManagedWGReceipt, error) { r.Reason = code; r.State = "failed"; return r, nil }
	old := n.managedWG.states[c.Name]
	if !spec.WireGuardName(c.Name) || c.Version == 0 || c.Version < old.Version || c.Epoch == 0 || c.Epoch > c.Version || !driver.ManagedWGAllowed() {
		return fail("version")
	}
	if n.managedWG.states == nil {
		n.managedWG.states = map[string]wgLocal{}
	}
	// A delayed prepare/apply may arrive after the peer set was revoked.
	// Only a newly authorised epoch can re-enable it. Preserve this floor
	// while waiting for all members of the replacement network to prepare.
	if old.Blocked && old.RevokedThrough == 0 {
		old.RevokedThrough = old.Version
	}
	if (c.Action == "prepare" || c.Action == "apply") && c.Epoch <= old.RevokedThrough {
		return fail("version")
	}
	state := old
	switch c.Action {
	case "prepare":
		if n.driver.WGReserved(c.Name) {
			return fail("static")
		}
		if c.Version == old.Version && old.Key == "" || c.Epoch < old.Epoch {
			return fail("version")
		}
		if old.Key == "" || state.Epoch != c.Epoch {
			if len(n.managedWG.states) >= 1024 && old.Version == 0 {
				return fail("limit")
			}
			key, e := ecdh.X25519().GenerateKey(rand.Reader)
			if e != nil {
				return fail("key")
			}
			raw := key.Bytes()
			state.Key = base64.StdEncoding.EncodeToString(raw)
			clear(raw)
			state.Public = base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
		}
		state.Epoch = c.Epoch
		r.State = "prepared"
		if state.Active != nil && state.Active.Version == c.Version {
			r.State = "active"
		}
	case "apply":
		if c.Version != old.Version || c.Epoch != old.Epoch || old.Key == "" || old.Public != c.Public {
			return fail("key")
		}
		if old.Active != nil && old.Active.Version == c.Version && !reflect.DeepEqual(*old.Active, c) {
			return fail("version")
		}
		if len(c.Peers) == 0 || len(c.Peers) > 64 || !spec.WireGuardIP(c.Local) {
			return fail("conflict")
		}
		if err := n.driver.SetManagedWG(c.Name, wgProfile(&c, state.Key)); err != nil {
			return fail(err.Error())
		}
		delete(n.managedWG.failures, c.Name)
		state.Blocked = false
		state.Active = &c
		state.ActiveKey = state.Key
		r.State = "active"
	case "block":
		if err := n.driver.BlockManagedWG(c.Name); err != nil {
			return fail("recovery")
		}
		state.Blocked = true
		state.RevokedThrough = c.Version
		r.State = "blocked"
	case "remove":
		if err := n.driver.SetManagedWG(c.Name, nil); err != nil {
			return fail(err.Error())
		}
		state = wgLocal{Epoch: c.Epoch}
		r.State = "removed"
	default:
		return fail("version")
	}
	state.Version = c.Version
	if !state.Blocked || r.State == "prepared" {
		r.Public = state.Public
	}
	next := maps.Clone(n.managedWG.states)
	next[c.Name] = state
	if err := persist.Save(n.db, spec.ManagedWGFeature, next); err != nil {
		if c.Action != "prepare" && c.Action != "block" && !old.Blocked {
			if e := n.driver.SetManagedWG(c.Name, wgProfile(old.Active, old.ActiveKey)); e != nil {
				return r, errors.New("托管专网写入失败，需检查原网络")
			}
		}
		return r, errors.New("托管专网状态未持久化")
	}
	n.managedWG.states = next
	return r, nil
}
