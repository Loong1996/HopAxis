package node

import (
	"context"
	"regexp"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Explicit local authorization is independent of remote recovery. It goes
// through the same 0600 Unix socket as enrollment, never through a web API.
type rebindJob struct {
	request  LocalCheck
	deadline time.Time
	result   chan string
}

func (s *localStatus) rebindWork() <-chan rebindJob {
	if s == nil {
		return nil
	}
	return s.rebind
}

var localID = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$")

func (s *localStatus) submitRebind(r LocalCheck) string {
	if !localID.MatchString(r.ID) || !localToken.MatchString(r.Retry) || r.Claim || r.Drivers || r.Diagnose || r.Since != 0 || r.Version != "" || (!spec.ValidManagementEndpoint(r.Rebind) && !spec.ValidManagementTCP(r.Rebind)) {
		return "incompatible"
	}
	if _, e := identity.Pin(r.Fingerprint); e != nil {
		return "incompatible"
	}
	job := rebindJob{r, time.Now().Add(25 * time.Second), make(chan string, 1)}
	select {
	case s.rebind <- job:
	default:
		return "pending"
	}
	select {
	case result := <-job.result:
		return result
	case <-time.After(26 * time.Second):
		return "offline"
	}
}
func (n *Node) rebind(ctx context.Context, job rebindJob) string {
	r := job.request
	if n.auth.Pair.Cert == "" || !time.Now().Before(job.deadline) {
		return "incompatible"
	}
	if r.Fingerprint == n.auth.Pin && r.ID == n.o.ID {
		return "incompatible"
	}
	ctx, cancel := context.WithDeadline(ctx, job.deadline)
	defer cancel()
	csr, _, e := identity.CSR(r.ID, n.auth.Pair.Key)
	if e != nil {
		return "rejected"
	}
	next := enrollment{ID: r.ID, Pin: r.Fingerprint, Pair: identity.Pair{Key: n.auth.Pair.Key}}
	candidate := &Node{auth: next, o: Options{ID: r.ID, Controller: r.Rebind, Fingerprint: r.Fingerprint}, proxy: "direct"}
	policy := channelSettings{Mode: nodechannel.Auto, Token: r.Retry}
	if spec.ValidManagementTCP(r.Rebind) {
		policy.Mode = ""
	}
	client, e := candidate.managementClient(next.Pair, policy)
	if e != nil {
		return "rejected"
	}
	defer client.CloseIdleConnections()
	var v struct{ Cert string }
	e = recoveryPost(ctx, client, candidate.managementOrigin()+"/api/v2/node/enroll", spec.Enrollment{ID: r.ID, Token: r.Retry, CSR: csr}, &v)
	if e != nil || v.Cert == "" || ctx.Err() != nil {
		return "rejected"
	}
	next.Pair.Cert = v.Cert
	if n.adopt(ctx, next, r.Rebind) != nil {
		return "rejected"
	}
	return "online"
}
