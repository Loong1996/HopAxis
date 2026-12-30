package control

import (
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/ingress"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	ingressPlugin   = "regional-ingress"
	ingressIndexKey = "plugin.ingress/v1"
)

type ingressState struct {
	Target        pluginTarget
	Identity      string
	Revision      string
	Pending       *spec.IngressCommand
	Active        *spec.IngressCommand
	Previous      *spec.IngressPolicy
	PreviousKnown bool
	Revoking      bool
	Applied       int64
	Updated       time.Time
	Error         string
}

func ingressHosts(db persist.DB) ([]string, error) {
	var ids []string
	e := persist.Load(db, ingressIndexKey, &ids)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return ids, e
}
func ingressRead(db persist.DB, node string) (ingressState, error) {
	var x ingressState
	e := persist.Load(db, ingressIndexKey+"/"+node, &x)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return x, e
}
func ingressSave(tx *sql.Tx, node string, x ingressState) error {
	if x.Revision == "" {
		ids, e := ingressHosts(tx)
		if e != nil {
			return e
		}
		if !slices.Contains(ids, node) {
			if len(ids) >= 512 {
				return problem(409, "入站插件最多管理 512 台主机，请清理未使用的授权")
			}
			if e = persist.Save(tx, ingressIndexKey, append(ids, node)); e != nil {
				return e
			}
		}
	}
	x.Revision = identity.Random()
	x.Updated = time.Now().UTC()
	return persist.Save(tx, ingressIndexKey+"/"+node, x)
}
func revokeIngress(tx *sql.Tx, node string) error {
	ids, e := ingressHosts(tx)
	if e != nil {
		return e
	}
	for _, id := range ids {
		if node != "" && id != node {
			continue
		}
		x, e := ingressRead(tx, id)
		if e != nil {
			return e
		}
		if x.Revoking {
			continue
		}
		if x.Pending == nil && x.Active == nil {
			if e = ingressForget(tx, id); e != nil {
				return e
			}
			continue
		}
		x.Previous, x.PreviousKnown, x.Revoking = nil, false, true
		x.Pending = &spec.IngressCommand{ID: identity.Random()}
		if e = ingressSave(tx, id, x); e != nil {
			return e
		}
		persist.Notify(tx, "task", id)
	}
	return nil
}
func ingressForget(tx *sql.Tx, node string) error {
	ids, e := ingressHosts(tx)
	if e != nil {
		return e
	}
	ids = slices.DeleteFunc(ids, func(id string) bool { return id == node })
	if e = persist.Save(tx, ingressIndexKey, ids); e != nil {
		return e
	}
	return persist.Save(tx, ingressIndexKey+"/"+node, ingressState{})
}
func ingressRollbackWarnings(db persist.DB) ([]string, error) {
	ids, e := ingressHosts(db)
	if e != nil {
		return nil, e
	}
	for _, id := range ids {
		x, e := ingressRead(db, id)
		if e != nil {
			return nil, e
		}
		// Offline or revoked nodes cannot acknowledge cleanup. Their timed
		// kernel gate expires independently. Allow for a last in-flight install.
		if x.Revoking && time.Since(x.Updated) > 2*ingress.Lease {
			continue
		}
		if x.Active != nil || x.Pending != nil {
			return []string{"请先清除区域入站规则并等待节点回执或撤权后的内核租约失效"}, nil
		}
	}
	return nil, nil
}
func ingressSupports(drivers []string, backend string) bool {
	return slices.Contains(drivers, spec.IngressFeature) && (backend == "nft" && slices.Contains(drivers, spec.IngressNFT) || backend == "iptables" && slices.Contains(drivers, spec.IngressIPTables))
}
func (s *Server) ingressTrusted(tx *sql.Tx, x ingressState, node string) bool {
	item, e := s.operationItem(tx, x.Target)
	if e != nil || item.ID != ingressPlugin || !item.Declares(plugins.IngressPolicy) {
		return false
	}
	grants, e := item.trust(tx)
	if e != nil || grants.Digest != x.Target.SHA256 {
		return false
	}
	publisher, e := item.publisher(tx)
	if e != nil || publisher != grants.Publisher {
		return false
	}
	key, e := managementNodeKey(tx, node)
	if e != nil || key == "" || x.Identity != key {
		return false
	}
	return slices.Contains(grants.Grants, pluginGrant{pluginScope: pluginScope{Action: plugins.IngressPolicy, Node: node}, Identity: key})
}
func ingressCompatible(drivers []string, p *spec.IngressPolicy) bool {
	return slices.Contains(drivers, spec.IngressManaged) || !slices.ContainsFunc(p.Rules, func(rule spec.IngressRule) bool { return rule.Driver != "" })
}
func (s *Server) ingressExchange(tx *sql.Tx, r spec.Report, reply *spec.Reply) error {
	id, receipt := r.Status.ID, r.Ingress
	if !slices.Contains(r.Status.Drivers, spec.IngressFeature) {
		if receipt != nil {
			return problem(400, "节点未声明入站能力")
		}
		return nil
	}
	reply.Features = append(reply.Features, spec.IngressFeature)
	if receipt != nil && (len(receipt.ID) < 8 || len(receipt.ID) > 96 || len(receipt.Active) > 96 || len(receipt.Error) > 256) {
		return problem(400, "入站回执格式错误")
	}
	x, e := ingressRead(tx, id)
	if e != nil {
		return e
	}
	if x.Revision == "" {
		if receipt != nil && receipt.Active != "" {
			reply.Ingress = &spec.IngressCommand{ID: identity.Random()}
		}
		return nil
	}
	if !x.Revoking && (x.Active != nil || x.Pending != nil) && !s.ingressTrusted(tx, x, id) {
		if e = revokeIngress(tx, id); e != nil {
			return e
		}
		x, e = ingressRead(tx, id)
		if e != nil {
			return e
		}
	}
	modified := false
	event := ""
	if cmd := x.Pending; cmd != nil && receipt != nil && receipt.ID == cmd.ID {
		switch {
		case receipt.Error != "":
			x.Error = receipt.Error
			if x.Active != nil && receipt.Active != x.Active.ID {
				x.Active = nil
			}
			event = "ingress_failed"
		case cmd.Policy == nil && receipt.Active == "":
			if x.Revoking {
				if e = ingressForget(tx, id); e != nil {
					return e
				}
				return audit(tx, id, "ingress_released", cmd.ID)
			}
			if x.Active != nil {
				x.Previous = x.Active.Policy
				x.PreviousKnown = true
			}
			x.Active, x.Error = nil, ""
			event = "ingress_cleared"
		case cmd.Policy != nil && receipt.Active == cmd.ID:
			x.Previous, x.PreviousKnown = nil, true
			if x.Active != nil {
				x.Previous = x.Active.Policy
			}
			x.Active, x.Error, x.Applied = cmd, "", r.Applied
			event = "ingress_applied"
		default:
			return problem(409, "入站回执与指令不符")
		}
		x.Pending = nil
		modified = true
	} else if x.Pending == nil && x.Active != nil && receipt != nil && receipt.ID == x.Active.ID && (receipt.Active != x.Active.ID || receipt.Error != "") {
		x.Previous, x.PreviousKnown = x.Active.Policy, true
		x.Active = nil
		x.Error = "入站租约已释放，请重新预览"
		if receipt.Error != "" {
			x.Error = receipt.Error
		}
		event, modified = "ingress_expired", true
	}
	if modified {
		if e = ingressSave(tx, id, x); e != nil {
			return e
		}
		if e = audit(tx, id, event, receipt.ID); e != nil {
			return e
		}
	}
	cmd := x.Pending
	if cmd == nil {
		cmd = x.Active
	}
	if cmd == nil {
		return nil
	}
	if cmd.Policy == nil {
		reply.Ingress = cmd
		return nil
	}
	if x.Revoking || reply.Target != nil || r.Status.Error != "" {
		return nil
	}
	index, indexErr := geodata.Ingress()
	if !ingressCompatible(r.Status.Drivers, cmd.Policy) || indexErr != nil || index.Metadata().Digest != cmd.Policy.Digest || !ingressSupports(r.Status.Drivers, cmd.Policy.Backend) {
		return revokeIngress(tx, id)
	}
	if x.Applied != r.Applied || x.Pending != nil || receipt == nil || receipt.Active != cmd.ID {
		a, e := read[spec.Assignment](tx, "SELECT body FROM assignments WHERE id=?", id)
		if e != nil || a.Generation != r.Applied || ingress.Authorize(id, a.Listeners, *cmd.Policy) != nil {
			return revokeIngress(tx, id)
		}
		if x.Applied != r.Applied {
			x.Applied = r.Applied
			if e = ingressSave(tx, id, x); e != nil {
				return e
			}
		}
	}
	if x.Pending == nil && receipt != nil && receipt.Active == cmd.ID {
		reply.Ingress = &spec.IngressCommand{ID: cmd.ID, Lease: true}
	} else {
		reply.Ingress = cmd
	}
	return nil
}
