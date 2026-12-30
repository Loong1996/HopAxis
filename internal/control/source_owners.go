package control

import (
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Capture ownership at observation time. Do not attribute a historical sample
// to whoever later reuses its service ID. An opaque Owner string alone is not
// evidence of a customer or a paid subscription.
type sourceOwners struct {
	portal   map[string]string
	paid     map[string]*meteredGrant
	self     map[string]string
	verified map[string]map[string]bool
}

func sourceOwnerIndex(db persist.DB, cur snapshot) (sourceOwners, error) {
	var out sourceOwners
	out.self = map[string]string{}
	out.verified = map[string]map[string]bool{}
	out.paid = map[string]*meteredGrant{}
	out.portal = map[string]string{}
	if slices.ContainsFunc(cur.Catalog.Services, func(v spec.Service) bool { return strings.HasPrefix(v.Owner, "portal-") }) {
		rows, e := db.Query(accountSubscriptions)
		if e != nil {
			return out, e
		}
		for rows.Next() {
			var account, service string
			if e = rows.Scan(&account, &service); e != nil {
				rows.Close()
				return out, e
			}
			out.portal[service] = account
		}
		rows.Close()
		if e = rows.Err(); e != nil {
			return out, e
		}
	}
	if slices.ContainsFunc(cur.Catalog.Services, func(v spec.Service) bool { return strings.HasPrefix(v.Owner, "metered-") }) {
		grants, e := meteredLoad(db)
		if e != nil {
			return out, e
		}
		for _, v := range grants {
			if v != nil && v.End == "" && v.State != "failed" {
				out.paid[v.Service] = v
			}
		}
	}
	for _, v := range cur.Catalog.Services {
		if strings.HasPrefix(v.ID, "ss-") && strings.HasPrefix(v.Owner, "selfservice-") {
			out.self[v.ID] = strings.TrimPrefix(v.Owner, "selfservice-")
		}
		if v.Owner != "portal-"+out.portal[v.ID] {
			delete(out.portal, v.ID)
		}
		if g := out.paid[v.ID]; g != nil && v.Owner != "metered-"+g.ID {
			delete(out.paid, v.ID)
		}
	}
	return out, nil
}
func (a sourceOwners) account(db persist.DB, service, listener, node string) (string, error) {
	if id := a.self[service]; id != "" {
		grant, ok := a.verified[id]
		if !ok {
			rec, e := selfLoad(db, id)
			if e != nil {
				return "", e
			}
			grant = rec.Owned
			a.verified[id] = grant
		}
		if grant[service] {
			return id, nil
		}
	}
	if g := a.paid[service]; g != nil && g.Entries[node] == listener {
		return g.Account, nil
	}
	return a.portal[service], nil
}
