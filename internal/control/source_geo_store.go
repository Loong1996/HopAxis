package control

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const (
	geoKey       = "sources/geo-v1"
	geoChunk     = 256 << 10
	maxGeoChunks = 23
)

type geoSlot struct {
	Slot    int    `json:"slot"`
	Parts   int    `json:"parts"`
	Version string `json:"version"`
	Digest  string `json:"sha256"`
}
type geoManifest struct {
	Revision string   `json:"revision"`
	Active   geoSlot  `json:"active"`
	Previous *geoSlot `json:"previous,omitempty"`
}
type geoUpdate struct {
	Action   string `json:"action"`
	Revision string `json:"revision"`
	Digest   string `json:"sha256,omitempty"`
	Body     []byte `json:"body,omitempty"`
	Confirm  bool   `json:"confirm"`
	Licensed bool   `json:"licensed,omitempty"`
}
type geoCache struct {
	mu       sync.Mutex
	index    *geodata.Database
	manifest geoManifest
}

func geoDefault() geoSlot { return geoSlot{Digest: geodata.BuiltinDigest, Version: "2026-12-24"} }
func geoReadManifest(db persist.DB) (geoManifest, error) {
	var m geoManifest
	e := persist.Load(db, geoKey, &m)
	if errors.Is(e, sql.ErrNoRows) {
		return geoManifest{Revision: "builtin", Active: geoDefault()}, nil
	}
	return m, e
}
func (v geoSlot) key(i int) string { return fmt.Sprintf("%s/%d/%d", geoKey, v.Slot, i) }
func geoLoad(db persist.DB, v geoSlot) (*geodata.Database, error) {
	if v == geoDefault() {
		return geodata.Builtin()
	}
	bad := errors.New("观测地址库不可用，请核验备份或回退版本")
	if v.Slot < 1 || v.Slot > 2 || v.Parts < 1 || v.Parts > maxGeoChunks || len(v.Digest) != 64 {
		return nil, bad
	}
	raw := make([]byte, 0, geoChunk*v.Parts)
	for i := range v.Parts {
		var part []byte
		if e := persist.Load(db, v.key(i), &part); e != nil || len(part) > geoChunk || len(part) == 0 {
			return nil, bad
		}
		raw = append(raw, part...)
	}
	data, e := geodata.Load(raw, v.Digest)
	if e != nil || data.Metadata().Version != v.Version {
		return nil, bad
	}
	return data, nil
}
func (c *geoCache) current(db persist.DB) (geoManifest, *geodata.Database, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.manifest.Revision != "" {
		if c.index == nil {
			return c.manifest, nil, errors.New("本地地址库未通过校验")
		}
		return c.manifest, c.index, nil
	}
	m, e := geoReadManifest(db)
	if e != nil {
		return m, nil, e
	}
	data, e := geoLoad(db, m.Active)
	c.manifest, c.index = m, data
	return m, data, e
}
func (s *Server) geoUpdateIndex(r *http.Request) (any, error) {
	var cmd geoUpdate
	if e := decode(r, &cmd); e != nil {
		return nil, e
	}
	return s.activateGeo(cmd)
}
func (s *Server) activateGeo(cmd geoUpdate) (geoManifest, error) {
	c := &s.sources.geo
	c.mu.Lock()
	defer c.mu.Unlock()
	m, e := geoReadManifest(s.db)
	if e != nil {
		return m, e
	}
	if !cmd.Confirm || cmd.Revision == "" || m.Revision != cmd.Revision {
		return m, problem(409, "请刷新后确认当前地址库版本")
	}
	if cmd.Action != "upload" && (len(cmd.Body) > 0 || cmd.Digest != "" || cmd.Licensed) {
		return m, problem(422, "回退操作不能携带新文件")
	}
	var candidate geoSlot
	var data *geodata.Database
	switch cmd.Action {
	case "upload":
		if !cmd.Licensed || len(cmd.Body) > geoChunk*maxGeoChunks {
			return m, problem(422, "请核验来源和许可，文件上限 5.75 MiB")
		}
		data, e = geodata.Load(cmd.Body, cmd.Digest)
		if e != nil {
			return m, problem(422, e.Error())
		}
		info := data.Metadata()
		if info.Version <= m.Active.Version || info.Digest == m.Active.Digest {
			return m, problem(409, "请选择更新的版本，恢复历史版本请使用回退")
		}
		slot := 1
		if m.Active.Slot == 1 {
			slot = 2
		}
		candidate = geoSlot{Slot: slot, Parts: (len(cmd.Body) + geoChunk - 1) / geoChunk, Version: info.Version, Digest: info.Digest}
	case "rollback":
		if m.Previous == nil {
			return m, problem(409, "没有可回退的地址库")
		}
		candidate = *m.Previous
		data, e = geoLoad(s.db, candidate)
	case "builtin":
		candidate = geoDefault()
		data, e = geoLoad(s.db, candidate)
	default:
		return m, problem(422, "不支持的地址库操作")
	}
	if e != nil {
		return m, problem(409, "候选地址库无法读取，请核验备份")
	}
	if candidate == m.Active {
		return m, problem(409, "地址库版本未发生变化")
	}
	next := geoManifest{Revision: identity.Random(), Active: candidate, Previous: &m.Active}
	e = s.db.Update(func(tx *sql.Tx) error {
		current, e := geoReadManifest(tx)
		if e != nil {
			return e
		}
		if current.Revision != m.Revision {
			return problem(409, "地址库已更改")
		}
		if cmd.Action == "upload" {
			for i := range candidate.Parts {
				first := i * geoChunk
				if e = persist.Save(tx, candidate.key(i), cmd.Body[first:min(len(cmd.Body), first+geoChunk)]); e != nil {
					return e
				}
			}
		}
		// Free unused material in the old inactive slot. Use the existing KV
		// operation for all supported databases; no new tables or schema changes.
		if old := m.Previous; old != nil && old.Slot > 0 && old.Slot <= 2 && old.Slot != m.Active.Slot {
			first := 0
			if old.Slot == candidate.Slot {
				first = candidate.Parts
			}
			for i := first; i < min(maxGeoChunks, old.Parts); i++ {
				if e = persist.Save(tx, old.key(i), []byte{}); e != nil {
					return e
				}
			}
		}
		if e = persist.Save(tx, geoKey, next); e != nil {
			return e
		}
		return audit(tx, "admin", "source_geo_"+cmd.Action, candidate.Version+" "+candidate.Digest)
	})
	if e != nil {
		return m, e
	}
	c.manifest, c.index = next, data
	return next, nil
}
