package control

import (
	"context"
	"database/sql"
	"net/http"
	"slices"
	"sync"
	"time"
)

type portalAuthRuntime struct {
	mu       sync.Mutex
	proofs   map[string]portalProof
	attempts map[string]attempt
	sending  int
	send     func(context.Context, string, string, string) error
	verify   func(context.Context, string, string) error
}

type portalProof struct {
	Purpose, Browser, Digest, Account, Security, Binding, Channel, Email string
	Expires, Issued                                                      int64
	Version                                                              int64
	Attempts                                                             int
	Image                                                                []byte
	Ready                                                                bool
	Actions                                                              []string
}

type supportContextKey struct{}

func supportMode(r *http.Request) *portalProof {
	claim, _ := r.Context().Value(supportContextKey{}).(*portalProof)
	return claim
}

// A second check in the transaction protects against attempts to submit a
// different self-service operation from a limited support session.
func supportSelfAction(tx *sql.Tx, r *http.Request, action, service string) error {
	claim := supportMode(r)
	if claim == nil {
		return nil
	}
	// Never accept payment, credential or bulk operations even if a stale
	// claim or restored configuration were to contain an extra action.
	switch action {
	case "create", "update", "start", "stop", "restart", "copy", "delete":
	default:
		return problem(403, "支持会话只可代办已授权的单条规则操作")
	}
	if claim.Expires <= time.Now().Unix() || !slices.Contains(claim.Actions, action) {
		return problem(403, "当前支持会话未获此项代操作授权")
	}
	if _, err := supportPrincipal(tx, *claim); err != nil {
		return err
	}
	return audit(tx, "admin", "support_self_"+action, claim.Account+"/"+service)
}
