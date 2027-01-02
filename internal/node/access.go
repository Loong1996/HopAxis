package node

import (
	"database/sql"
	"errors"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const accessKey = "entry-access/dns-v1"

type entryAccess struct {
	runtime *access.Runtime
	digest  string
}

func prepareEntryAccess(a spec.Assignment, dns *spec.AccessDNS) (entryAccess, error) {
	var out entryAccess
	groups, err := access.Assigned(a.AccessGroups, a.Listeners)
	if err != nil {
		return out, err
	}
	if len(groups) != len(a.AccessGroups) || dns != nil && dns.Generation != a.Generation {
		return out, errors.New("访问规则与下发版本不一致")
	}
	if len(groups) == 0 && dns == nil {
		return out, nil
	}
	out.runtime, err = access.New(groups, dns)
	if err != nil {
		return entryAccess{}, err
	}
	out.digest = access.Digest(dns)
	return out, nil
}

func (n *Node) restoreAccess() error {
	var dns *spec.AccessDNS
	if len(access.Domains(n.applied.AccessGroups)) > 0 {
		if err := persist.Load(n.db, accessKey, &dns); err != nil {
			return err
		}
	}
	var err error
	n.access, err = prepareEntryAccess(n.applied, dns)
	return err
}

func (n *Node) saveWithAccess(a spec.Assignment, dns *spec.AccessDNS) error {
	if n.recovery.binding.Held {
		b := n.recovery.binding
		b.Held = false
		e := n.db.Update(func(tx *sql.Tx) error {
			if err := persist.Save(tx, bindingKey, b); err != nil {
				return err
			}
			if err := persist.Save(tx, accessKey, dns); err != nil {
				return err
			}
			return persist.Save(tx, "assignment", a)
		})
		if e == nil {
			n.recovery.binding = b
			n.recovery.check = time.Time{}
		}
		return e
	}
	if dns == nil && n.access.digest == "" {
		return persist.Save(n.db, "assignment", a)
	}
	return n.db.Update(func(tx *sql.Tx) error {
		if err := persist.Save(tx, accessKey, dns); err != nil {
			return err
		}
		return persist.Save(tx, "assignment", a)
	})
}

// Only a full snapshot for this exact accepted assignment can replace the
// cached DNS answers. The driver is untouched on a failed write or parse.
func (n *Node) accessReply(dns *spec.AccessDNS) error {
	if dns == nil {
		return nil
	}
	if !n.negotiated(spec.AccessFeature) || n.access.runtime == nil || dns.Generation != n.applied.Generation {
		return errors.New("访问域名快照版本不匹配")
	}
	digest := access.Digest(dns)
	if digest == n.access.digest {
		return nil
	}
	if err := n.access.runtime.Store(dns, func() error { return persist.Save(n.db, accessKey, dns) }); err != nil {
		return err
	}
	n.access.digest = digest
	return nil
}
