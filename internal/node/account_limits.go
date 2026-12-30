package node

import (
	"database/sql"
	"errors"
	"reflect"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func validateAccountLimits(rules []spec.AccountLimit) error {
	pools, entries := map[string]bool{}, map[string]bool{}
	for _, r := range rules {
		if r.MaxIPs < 0 || r.MaxConnections < 0 || r.MaxIPs > 36864 || r.MaxConnections > 36864 || r.Pool == "" || len(r.Pool) > 128 || pools[r.Pool] || len(r.Entries) == 0 || r.BytesPerSecond > 125000*1000000 || r.Paused && r.BytesPerSecond > 0 {
			return errors.New("invalid account limit snapshot")
		}
		pools[r.Pool] = true
		for _, id := range r.Entries {
			if id == "" || len(id) > 256 || entries[id] {
				return errors.New("invalid account limit entry")
			}
			entries[id] = true
		}
	}
	return nil
}

func (n *Node) loadAccountLimits() error {
	if err := persist.Load(n.db, spec.AccountLimitFeature, &n.accountLimits); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := validateAccountLimits(n.accountLimits); err != nil {
		return err
	}
	if len(n.accountLimits) > 0 {
		n.driver.SetAccountLimits(n.accountLimits)
	}
	return nil
}

func (n *Node) accountLimitReport(r *spec.Report) {
	if len(n.accountLimits) > 0 && slices.Contains(n.features, spec.AccountLimitFeature) {
		r.AccountLimits = n.driver.AccountLimitReport()
		if !n.negotiated(spec.AccountSessionFeature) {
			r.AccountLimits = legacyAccountFeedback(r.AccountLimits)
		}
	}
}

func (n *Node) accountLimitReply(reply spec.Reply) error {
	if !slices.Contains(reply.Features, spec.AccountSessionFeature) {
		reply.AccountLimits = n.preserveAdmission(reply.AccountLimits)
	}
	if !slices.Contains(reply.Features, spec.AccountLimitFeature) || reflect.DeepEqual(n.accountLimits, reply.AccountLimits) {
		return nil
	}
	if err := validateAccountLimits(reply.AccountLimits); err != nil {
		return err
	}
	if err := persist.Save(n.db, spec.AccountLimitFeature, reply.AccountLimits); err != nil {
		return err
	}
	n.driver.SetAccountLimits(reply.AccountLimits)
	n.accountLimits = reply.AccountLimits
	return nil
}
