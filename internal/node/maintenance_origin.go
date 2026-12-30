package node

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

// Require the selected address to reach this node's live, pinned controller.
// A /healthz response on its own cannot attest to the enrolled identity or
// to the assignment that is being installed.
func (n *Node) verifyDirect(ctx context.Context, client *http.Client, origin string, revision int64) bool {
	probe, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(probe, http.MethodPost, origin+"/api/v2/node/origin", nil)
	if e != nil {
		return false
	}
	nonce := identity.Random()
	req.Header.Set("X-HopAxis-Origin", strconv.FormatInt(revision, 10))
	req.Header.Set("X-HopAxis-Nonce", nonce)
	res, e := client.Do(req)
	if e != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode == http.StatusNoContent && res.Header.Get("X-HopAxis-Nonce") == nonce
}
