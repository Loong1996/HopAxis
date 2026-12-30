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
		if !r.AccountThresholds.Valid(r.MaxIPs) || r.MaxIPs < 0 || r.MaxConnections < 0 || r.MaxIPs > 36864 || r.MaxConnections > 36864 || r.Pool == "" || len(r.Pool) > 128 || pools[r.Pool] || len(r.Entries) == 0 || r.BytesPerSecond > 125000*1000000 || r.Paused && r.BytesPerSecond > 0 {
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
	r.Status.Drivers = append(r.Status.Drivers, spec.AccountPolicyFeature)
	if !n.negotiated(spec.AccountPolicyFeature) && r.Status.Limits != nil {
		for i := range r.Status.Limits.Entries {
			v := &r.Status.Limits.Entries[i]
			v.ProductLimited, v.ProductBPS = false, 0
		}
	}
	if len(n.accountLimits) > 0 && slices.Contains(n.features, spec.AccountLimitFeature) {
		r.AccountLimits = n.driver.AccountLimitReport()
		if !n.negotiated(spec.AccountPolicyFeature) && r.AccountLimits != nil {
			for i := range r.AccountLimits.Pools {
				r.AccountLimits.Pools[i].AccountThresholds = spec.AccountThresholds{}
			}
		}
		if !n.negotiated(spec.AccountSessionFeature) {
			r.AccountLimits = legacyAccountFeedback(r.AccountLimits)
		}
	}
}

func (n *Node) accountLimitReply(reply spec.Reply) error {
	// A legacy controller cannot revoke a persisted local deadline or
	// observation policy merely by omitting fields it does not understand.
	if !slices.Contains(reply.Features, spec.AccountPolicyFeature) {
		reply.AccountLimits = slices.Clone(reply.AccountLimits)
		for _, current := range n.accountLimits {
			if current.AccountThresholds == (spec.AccountThresholds{}) {
				continue
			}
			i := slices.IndexFunc(reply.AccountLimits, func(v spec.AccountLimit) bool { return current.Pool == v.Pool })
			if i < 0 {
				reply.AccountLimits = append(reply.AccountLimits, current)
				continue
			}
			incoming := reply.AccountLimits[i]
			current.Paused = current.Paused || incoming.Paused
			if current.Paused {
				current.BytesPerSecond = 0
			} else if incoming.BytesPerSecond > 0 && (current.BytesPerSecond == 0 || current.BytesPerSecond > incoming.BytesPerSecond) {
				current.BytesPerSecond = incoming.BytesPerSecond
			}
			reply.AccountLimits[i] = current
		}
	}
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
