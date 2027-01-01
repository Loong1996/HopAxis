package node

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const secureLocalKey = "node/secure-link-v1"

func (n *Node) remoteChannelAllowed() bool {
	return !n.secureLocked && n.auth.Pair.Cert != "" && n.channel.Mode != nodechannel.Direct && n.channel.Mode != nodechannel.WSS && len(n.managementRelay.client.Paths) == 0 && (n.proxy == "" || n.proxy == "direct")
}
func (n *Node) loadSecure() error {
	n.secureLocked = n.o.ManagementAddress != ""
	if n.secureLocked || n.auth.Pair.Cert == "" {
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
		return
	}
	defer resp.Body.Close()
	var reply spec.SecureProbe
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&reply) != nil || reply != q {
		return
	}
	if e = persist.Save(n.db, secureLocalKey, *p); e != nil {
		return
	}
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
