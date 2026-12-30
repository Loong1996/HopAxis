package node

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/hostguard"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The executor can be a different Node from the affected host. Both names,
// the old address and a single instance are pinned by its local administrator.
type localRecovery struct {
	hostConsent
	Settled        string `json:"settled_request,omitempty"`
	Target         string `json:"target"`
	Instance       string `json:"instance"`
	Previous       string `json:"previous"`
	Key            string `json:"key"`
	permit, socket string
}

func (n *Node) localRecovery(now time.Time) (v localRecovery, ok bool) {
	path := os.Getenv("HOPAXIS_LOCAL_RECOVERY")
	if path == "" {
		return v, false
	}
	v.permit = privateGuard(path, &v)
	v.socket = filepath.Join(filepath.Dir(path), "replace-public-ip.sock")
	if v.permit == "" || v.Settled != "" && len(v.Settled) != 26 || !v.valid(n, now) || !spec.WireGuardName(v.Target) || !spec.WireGuardName(v.Instance) || !hostguard.Digest(v.Key) || !spec.HealthIP(v.Previous) {
		return v, false
	}
	st, e := os.Lstat(v.socket)
	return v, e == nil && st.Mode()&os.ModeSocket != 0 && guardOwner(st)
}

// A fresh transport has no proxy, TCP fallback, redirects or idle connection
// replay. The fixed HTTP origin exists only inside this Unix socket.
func (v localRecovery) invoke(ctx context.Context, o hostguard.Order) hostguard.Answer {
	unknown := hostguard.Answer{RequestID: o.RequestID, State: "unknown"}
	body, _ := json.Marshal(o)
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/v1/replace-public-ip", bytes.NewReader(body))
	if e != nil {
		return unknown
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+v.Key)
	req.Header.Set("Idempotency-Key", o.RequestID)
	tr := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 4096,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", v.socket)
		}}
	client := http.Client{Transport: tr, Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return unknown
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return unknown
	}
	body, e = io.ReadAll(io.LimitReader(resp.Body, 4097))
	var a hostguard.Answer
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if e != nil || len(body) > 4096 || d.Decode(&a) != nil || d.Decode(&struct{}{}) != io.EOF || !a.Valid(o) {
		return unknown
	}
	return a
}

type recoveryLedger struct {
	Spent   map[string]int64
	Pending *hostguard.Poll
}

func (n *Node) recoveryLedger() (v recoveryLedger, err error) {
	err = persist.Load(n.db, hostguard.Recovery, &v)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if v.Spent == nil {
		v.Spent = map[string]int64{}
	}
	return
}
func (n *Node) useRecovery(ctx context.Context, c hostguard.Claim) error {
	now := time.Now()
	v, ok := n.localRecovery(now)
	o := c.Order
	if !ok || ctx.Err() != nil || c.Executor != v.Node || c.Node != v.Target || c.Permit != v.permit || o == nil || o.Operation != "replace_public_ip" || o.Instance != v.Instance || o.Previous != v.Previous || len(o.RequestID) != 26 || !spec.WireGuardName(o.RequestID) || c.Expires <= now.Unix() || c.Expires > now.Unix()+30 {
		return nil
	}
	l, e := n.recoveryLedger()
	if e != nil || l.Pending != nil || l.Spent[c.Permit] != 0 {
		return e
	}
	for k, expiry := range l.Spent {
		if expiry < now.Unix() {
			delete(l.Spent, k)
		}
	}
	if len(l.Spent) >= 512 {
		return errors.New("本机换址授权记录已满")
	}
	// Spend before invoking. A crash can only result in an unknown receipt.
	l.Spent[c.Permit] = v.Expires.Unix()
	l.Pending = &hostguard.Poll{Permit: c.Permit, Node: c.Node, Result: &hostguard.Answer{RequestID: o.RequestID, State: "unknown"}}
	if e = persist.Save(n.db, hostguard.Recovery, l); e != nil {
		return e
	}
	if current, ok := n.localRecovery(time.Now()); ok && current.permit == v.permit && current.socket == v.socket && time.Now().Unix() < c.Expires {
		call, cancel := context.WithDeadline(ctx, minTimeRecovery(v.Expires, time.Unix(c.Expires, 0)))
		defer cancel()
		a := v.invoke(call, *o)
		l.Pending.Result = &a
	}
	return persist.Save(n.db, hostguard.Recovery, l)
}
func minTimeRecovery(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (n *Node) pollRecovery(ctx context.Context, reply spec.Reply, now time.Time) {
	if n.db == nil || !n.negotiated(spec.ExtendedCapabilities) || !n.negotiated("observe-v1") || reply.Diverged || reply.Power != nil || reply.Target != nil || reply.Maintenance != nil || reply.Kernels != nil || reply.Plugin != nil && reply.Plugin.Command != nil || now.Before(n.power.nextRecovery) {
		return
	}
	if os.Getenv("HOPAXIS_LOCAL_RECOVERY") == "" && !n.power.recoveryPending {
		return
	}
	n.power.nextRecovery = now.Add(10 * time.Second)
	l, e := n.recoveryLedger()
	if e != nil {
		return
	}
	request := l.Pending
	// If the old controller approval was revoked before the receipt arrived,
	// only a new private grant naming the settled request can discard it.
	if request != nil && request.Result != nil {
		if v, ok := n.localRecovery(now); ok && v.permit != request.Permit && v.Settled != "" && v.Settled == request.Result.RequestID {
			l.Pending = nil
			if persist.Save(n.db, hostguard.Recovery, l) == nil {
				n.power.recoveryPending = false
				n.communication.quick = true
			}
			return
		}
	}
	if request == nil {
		v, ok := n.localRecovery(now)
		if !ok || l.Spent[v.permit] != 0 {
			return
		}
		request = &hostguard.Poll{Node: v.Target, Permit: v.permit}
	}
	var c hostguard.Claim
	call, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	if n.post(call, "address-recovery", request, &c) != nil {
		return
	}
	if request.Result != nil {
		if c.Received == request.Result.RequestID {
			l.Pending = nil
			if persist.Save(n.db, hostguard.Recovery, l) == nil {
				n.power.recoveryPending = false
			}
		}
		return
	}
	if c.Order != nil {
		n.power.recoveryPending = true
		if n.useRecovery(call, c) == nil {
			n.communication.quick = true
			n.power.nextRecovery = time.Time{}
		}
	}
}

func (n *Node) advertiseRecovery(r *spec.Report, now time.Time) {
	if len(r.Status.Drivers) >= spec.MaxNodeCapabilities || !n.negotiated(spec.ExtendedCapabilities) || slices.Contains(r.Status.Drivers, hostguard.Recovery) {
		return
	}
	if v, ok := n.localRecovery(now); ok && n.db != nil {
		l, e := n.recoveryLedger()
		if e == nil && l.Spent[v.permit] == 0 && l.Pending == nil {
			r.Status.Drivers = append(r.Status.Drivers, hostguard.Recovery)
		}
	}
}
