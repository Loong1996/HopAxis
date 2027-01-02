package node

import (
	"bytes"
	"context"
	"crypto"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const escrowKey = "recovery/node/v1"
const bindingKey = "recovery/binding/v1"
const localEscrowScope = "node-private/escrow/v1"

type recoveredBinding struct {
	InstalledID, InstalledPin string
	ID, Pin, Controller       string
	Local                     bool
	Held                      bool
}
type recoveryState struct {
	binding        recoveredBinding
	material       spec.Escrow
	check, probe   time.Time
	offer          spec.Rejoin
	challenge, pin string
	deadline       int64
}

func (n *Node) loadRecovery() error {
	b := &n.recovery.binding
	if e := persist.Load(n.db, bindingKey, b); e != nil && !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	if b.Pin != "" && n.o.ID == b.InstalledID && n.o.Fingerprint == b.InstalledPin && n.auth.Pin == b.Pin && n.auth.ID == b.ID {
		n.o.ID = b.ID
		n.o.Fingerprint = b.Pin
		if b.Local {
			n.o.Controller = b.Controller
			n.o.ManagementAddress = ""
			n.o.ManagementMode = ""
			n.o.ManagementCA = ""
			n.o.ProxyFile = ""
		}
	}
	var sealed string
	if persist.Load(n.db, escrowKey, &sealed) == nil && sealed != "" {
		data, e := identity.OpenMaterial(n.auth.Pair.Key, localEscrowScope, sealed)
		if e == nil {
			_ = json.Unmarshal([]byte(data), &n.recovery.material)
		}
	}
	return nil
}
func storeEscrow(db persist.DB, pair identity.Pair, m spec.Escrow) error {
	if m.Version == "" || len(m.Key) < 48 || len(m.Salt) != 26 || len(m.Ticket) < 60 {
		return errors.New("无效的节点恢复材料")
	}
	raw, e := json.Marshal(m)
	if e != nil {
		return e
	}
	sealed, e := identity.SealMaterial(pair.Key, localEscrowScope, string(raw))
	if e != nil {
		return e
	}
	return persist.Save(db, escrowKey, sealed)
}
func (n *Node) recoveredPorts() []spec.RecoveredPort {
	out := []spec.RecoveredPort{}
	for _, l := range n.applied.Listeners {
		if len(out) == 512 {
			break
		}
		out = append(out, spec.RecoveredPort{Role: l.Role, Port: l.Port, Protocol: l.Protocol})
	}
	return out
}
func recoveryPost(ctx context.Context, c *http.Client, url string, body, resp any) error {
	b, e := json.Marshal(body)
	if e != nil {
		return e
	}
	r, e := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if e != nil {
		return e
	}
	r.Header.Set("Content-Type", "application/json")
	v, e := c.Do(r)
	if e != nil {
		return e
	}
	defer v.Body.Close()
	if v.StatusCode != http.StatusOK {
		return errors.New("未接收恢复请求")
	}
	return json.NewDecoder(io.LimitReader(v.Body, 64<<10)).Decode(resp)
}

// Do not add fields to legacy heartbeat messages. A separate, infrequent
// authenticated sync works with strict old controllers and compact pulses.
func (n *Node) refreshEscrow(ctx context.Context) {
	a := &n.recovery
	if n.db == nil || n.client == nil || n.auth.Pair.Cert == "" || time.Now().Before(a.check) {
		return
	}
	a.check = time.Now().Add(2 * time.Minute)
	ctx, done := context.WithTimeout(ctx, 4*time.Second)
	defer done()
	q := spec.EscrowSync{Version: a.material.Version, Held: a.binding.Held}
	if q.Held {
		q.Ports = n.recoveredPorts()
	}
	var m spec.Escrow
	if recoveryPost(ctx, n.client, n.managementOrigin()+"/api/v2/node/escrow", q, &m) != nil || q.Version == m.Version {
		return
	}
	if storeEscrow(n.db, n.auth.Pair, m) != nil {
		return
	}
	a.material = m
	a.check = time.Time{}
}

// This isolated client has no cookies, credentials, or redirects. Its only
// unpinned message is {}. A challenge is a hint, never an authority change.
func (n *Node) recoveryCall(ctx context.Context, pin string, q spec.Rejoin) (spec.RejoinReply, error) {
	var v spec.RejoinReply
	t := &http.Transport{MaxResponseHeaderBytes: 8192, DisableCompression: true, ForceAttemptHTTP2: true}
	defer t.CloseIdleConnections()
	var e error
	if pin == "" {
		t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 || q.Window != "" {
				return identity.ErrControllerPin
			}
			return nil
		}}
	} else {
		t.TLSClientConfig, e = identity.Pin(pin)
		if e != nil {
			return v, e
		}
	}
	origin := n.managementOrigin()
	if addr := n.managementSecureAddress(); addr != "" {
		roots, err := n.channel.roots()
		if err != nil {
			return v, err
		}
		e = nodechannel.ConfigureRecovery(t, origin, addr, pin, roots)
	} else {
		e = n.routeTransport(t, origin, n.managementProxy(), n.channel)
	}
	if e != nil {
		return v, e
	}
	client := &http.Client{Transport: t, CheckRedirect: nodechannel.RefuseRedirect, Timeout: 4 * time.Second}
	e = recoveryPost(ctx, client, origin+spec.RejoinPath, q, &v)
	if e == nil && (len(v.Pin) != 64 || len(v.Window) != 26 || v.Expires < time.Now().Unix() || v.Expires > time.Now().Add(31*time.Minute).Unix() || pin != "" && (v.Window != q.Window || v.Pin != pin)) {
		e = identity.ErrControllerPin
	}
	return v, e
}
func (n *Node) beginRecovery(ctx context.Context) error {
	a := &n.recovery
	v, e := n.recoveryCall(ctx, "", spec.Rejoin{})
	if e != nil {
		return e
	}
	if _, e = identity.Pin(v.Pin); e != nil {
		return e
	}
	cert, e := n.auth.Pair.TLS()
	if e != nil {
		return e
	}
	key, ok := cert.PrivateKey.(crypto.Signer)
	if !ok {
		return identity.ErrControllerPin
	}
	p := spec.RejoinProof{Challenge: identity.Random(), Ports: n.recoveredPorts()}
	p.CSR, _, e = identity.CSR(n.o.ID, n.auth.Pair.Key)
	if e != nil {
		return e
	}
	scope := spec.RejoinScope(v.Window, v.Pin)
	_, p.Signature, e = identity.SignProof(key, []byte(scope+"/"+p.Challenge))
	if e != nil {
		return e
	}
	raw, e := json.Marshal(p)
	if e != nil {
		return e
	}
	box, e := identity.SealMaterial(a.material.Key, scope+"/offer", string(raw))
	if e != nil {
		return e
	}
	a.pin = v.Pin
	a.challenge = p.Challenge
	a.deadline = v.Expires
	a.offer = spec.Rejoin{Window: v.Window, Salt: a.material.Salt, Ticket: a.material.Ticket, Proof: box}
	return nil
}
func (n *Node) tryRecovery(ctx context.Context) bool {
	a := &n.recovery
	now := time.Now()
	if a.material.Key == "" || now.Before(a.probe) || n.auth.Pair.Cert == "" {
		return false
	}
	a.probe = now.Add(25 * time.Second)
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	if a.offer.Window == "" || now.Unix() >= a.deadline {
		if n.beginRecovery(ctx) != nil {
			return false
		}
	}
	v, e := n.recoveryCall(ctx, a.pin, a.offer)
	if e != nil {
		a.offer = spec.Rejoin{}
		return false
	}
	if v.Grant == "" {
		a.probe = now.Add(4 * time.Second)
		return false
	}
	data, e := identity.OpenMaterial(a.material.Key, spec.RejoinScope(v.Window, a.pin)+"/grant", v.Grant)
	var g spec.RejoinGrant
	if e != nil || json.Unmarshal([]byte(data), &g) != nil || !identity.Matches(a.challenge, g.Challenge) || time.Now().Unix() >= a.deadline {
		return false
	}
	next := n.auth
	next.Pair.Cert = g.Cert
	next.Pin = a.pin
	return n.adopt(ctx, next, "") == nil
}

// Reuse the node's private key to keep locally sealed Stream material
// readable. The new panel issues its own certificate. A pinned round trip
// precedes the single local commit. Never replace the running driver.
func (n *Node) adopt(ctx context.Context, next enrollment, localEndpoint string) error {
	cert, e := next.Pair.TLS()
	if e != nil || cert.Leaf.Subject.CommonName != next.ID {
		return errors.New("新身份检查失败")
	}
	b := n.recovery.binding
	if b.InstalledID == "" {
		b.InstalledID = n.o.ID
		b.InstalledPin = n.o.Fingerprint
	}
	b.ID = next.ID
	b.Pin = next.Pin
	b.Held = n.applied.Generation != 0 || len(n.applied.Listeners) > 0
	o := n.o
	o.ID = next.ID
	o.Fingerprint = next.Pin
	if localEndpoint != "" {
		b.Local = true
		b.Controller = localEndpoint
		o.Controller = localEndpoint
		o.ManagementAddress = ""
		o.ManagementMode = ""
		o.ManagementCA = ""
		o.ProxyFile = ""
	}
	candidate := &Node{o: o, auth: next, channel: n.channel, proxy: n.proxy, secureLocked: n.secureLocked}
	candidate.managementRelay.client = n.managementRelay.client
	if localEndpoint != "" {
		candidate.managementRelay.client = managementRouteState{}
		candidate.channel = channelSettings{Mode: nodechannel.Auto}
		candidate.proxy = "direct"
		candidate.secureLocked = false
		if strings.HasPrefix(localEndpoint, "tcp://") {
			candidate.channel.Mode = ""
		}
	}
	c, e := candidate.managementClient(next.Pair, candidate.channel)
	if e != nil {
		return e
	}
	defer c.CloseIdleConnections()
	var m spec.Escrow
	if e = recoveryPost(ctx, c, candidate.managementOrigin()+"/api/v2/node/escrow", spec.EscrowSync{Held: b.Held}, &m); e != nil {
		return e
	}
	e = n.db.Update(func(tx *sql.Tx) error {
		backup := struct {
			Auth    enrollment
			Binding recoveredBinding
			Channel channelSettings
			Link    spec.SecureSelection
			Route   managementRouteState
		}{n.auth, n.recovery.binding, n.channel, n.secureLink, n.managementRelay.client}
		raw, err := json.Marshal(backup)
		if err != nil {
			return err
		}
		box, err := identity.SealMaterial(n.auth.Pair.Key, "recovery/previous", string(raw))
		if err != nil {
			return err
		}
		if err = persist.Save(tx, "recovery/previous", box); err != nil {
			return err
		}
		if localEndpoint != "" {
			if err = persist.Save(tx, channelKey, candidate.channel); err != nil {
				return err
			}
			if err = persist.Save(tx, secureLocalKey, spec.SecureSelection{}); err != nil {
				return err
			}
			if err = persist.Save(tx, managementRelayClientKey, managementRouteState{}); err != nil {
				return err
			}
		}
		if err = persist.Save(tx, "identity", next); err != nil {
			return err
		}
		if err = persist.Save(tx, bindingKey, b); err != nil {
			return err
		}
		return storeEscrow(tx, next.Pair, m)
	})
	if e != nil {
		return e
	}
	n.communication.stopStream()
	n.communication.hint = nil
	n.communication.base = nil
	n.communication.receipt = nil
	n.communication.force = true
	n.features = nil
	n.o = o
	n.auth = next
	n.channel = candidate.channel
	n.proxy = candidate.proxy
	n.secureLocked = candidate.secureLocked
	n.managementRelay.client = candidate.managementRelay.client
	if localEndpoint != "" {
		n.secureLink = spec.SecureSelection{}
	}
	n.recovery = recoveryState{binding: b, material: m}
	n.rejected = 0
	n.lastError = ""
	if n.local != nil {
		n.local.mu.Lock()
		n.local.id = next.ID
		n.local.pin = next.Pin
		n.local.last = time.Time{}
		n.local.mu.Unlock()
	}
	return n.transport()
}
