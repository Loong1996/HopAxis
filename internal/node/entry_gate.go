package node

import (
	"database/sql"
	"errors"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func (n *Node) restoreEntryGate() error {
	var g spec.EntryGate
	err := persist.Load(n.db, spec.EntryGateFeature, &g)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if e := g.Validate(); e != nil {
		return e
	}
	n.entryDigest = g.Digest()
	n.driver.SetEntryGate(g)
	return nil
}
func (n *Node) updateEntryGate(g *spec.EntryGate) error {
	if g == nil {
		return nil
	}
	if e := g.Validate(); e != nil {
		return e
	}
	digest := g.Digest()
	if digest == n.entryDigest {
		return nil
	}
	if err := persist.Save(n.db, spec.EntryGateFeature, g); err != nil {
		return err
	}
	n.driver.SetEntryGate(*g)
	n.entryDigest = digest
	n.communication.quick = true
	return nil
}
