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
	"syscall"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const secureLocalKey = "node/secure-link-v1"

// The persisted one-paste preference is the restore path. Only a
// startup override is an explicit operator pin.
func (n *Node) modePinned() bool {
	return n.o.ManagementMode == nodechannel.Direct || n.o.ManagementMode == nodechannel.WSS
}
func (n *Node) channelRestriction() string {
	switch {
	case n.secureLocked:
		return "address"
	case n.modePinned():
		return "mode"
	case len(n.managementRelay.client.Paths) != 0:
		return "relay"
	case managementUsesProxy(n.managementOrigin(), n.managementProxy()):
		return "proxy"
	}
	return ""
}
func (n *Node) remoteChannelAllowed() bool {
	return n.auth.Pair.Cert != "" && n.channelRestriction() == ""
}

func probeError(err error) string {
	var dns *net.DNSError
	var ne net.Error
	switch {
	case errors.As(err, &dns):
		return "dns"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused"
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout():
		return "timeout"
	case errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH):
		return "route"
	default:
		return "handshake"
	}
}
func (n *Node) loadSecure() error {
	n.secureLocked = n.o.ManagementAddress != ""
	if n.secureLocked || n.modePinned() || n.auth.Pair.Cert == "" {
		return nil
	}
	if e := persist.Load(n.db, secureLocalKey, &n.secureLink); e != nil && !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	n.o.ManagementAddress = n.secureLink.Address
	return nil
}

// Test a separate, pinned client before persisting or replacing the live
// one. Failure leaves all prior addresses and credentials untouched.
func (n *Node) selectSecure(ctx context.Context, p *spec.SecureSelection) {
	if p == nil || !n.remoteChannelAllowed() || p.Version <= n.secureLink.Version || p.Version == n.secureTried && time.Now().Before(n.secureAfter) {
		return
	}
	n.secureTried = p.Version
	n.secureFailure = "config"
	n.communication.quick = true
	n.secureAfter = time.Now().Add(45 * time.Second)
	if p.Address != "" {
		u, e := nodechannel.Endpoint(p.Address)
		if e != nil || !spec.ValidManagementEndpoint("https://"+u.Host) {
			return
		}
	}
	old := n.o.ManagementAddress
	n.o.ManagementAddress = p.Address
	client, e := n.managementClient(n.auth.Pair, n.channel)
	n.o.ManagementAddress = old
	if e != nil {
		return
	}
	done := false
	defer func() {
		if !done {
			client.CloseIdleConnections()
		}
	}()
	test, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	q := spec.SecureProbe{Version: p.Version, Nonce: identity.Random()}
	raw, _ := json.Marshal(q)
	request, e := http.NewRequestWithContext(test, "POST", n.managementOrigin()+spec.SecureCheckPath, bytes.NewReader(raw))
	if e != nil {
		return
	}
	request.Header.Set("Content-Type", "application/json")
	resp, e := client.Do(request)
	if e != nil {
		n.secureFailure = probeError(e)
		return
	}
	defer resp.Body.Close()
	n.secureFailure = "proof"
	var reply spec.SecureProbe
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&reply) != nil || reply != q {
		return
	}
	if e = persist.Save(n.db, secureLocalKey, *p); e != nil {
		n.secureFailure = "storage"
		return
	}
	n.secureFailure = ""
	n.secureLink = *p
	n.o.ManagementAddress = p.Address
	if p.Address != "" {
		u, _ := nodechannel.Endpoint(p.Address)
		n.driver.RememberManagementPeer(u.Hostname())
	}
	n.client.CloseIdleConnections()
	n.client = client
	n.communication.force = true
	n.communication.quick = true
	done = true
}
