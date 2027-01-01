package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"github.com/Loong1996/HopAxis/v2/internal/market"
	"github.com/Loong1996/HopAxis/v2/internal/market/archive"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func init() {
	register(module{Settings: "catalogs", Routes: func(s *Server, mux *http.ServeMux) {
		svc := newMarketService(s)
		s.adminRoute(mux, "GET /market", svc.list)
		s.adminRoute(mux, "GET /market/export/{source}", svc.export)
		for _, action := range []string{"check", "import", "refresh", "inspect"} {
			s.adminRoute(mux, "POST /market/"+action, func(r *http.Request) (any, error) { return svc.receive(r, action) })
		}
		s.adminRoute(mux, "POST /market/sources", svc.selectSources)
		s.adminRoute(mux, "POST /market/download", svc.download)
		s.adminRoute(mux, "POST /market/manage", svc.manage)
		s.adminRoute(mux, "GET /market/records/{id}", svc.records)
		s.adminRoute(mux, "POST /market/records/{id}", svc.records)
	}})
}

type marketSourceInfo struct {
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"`
	Mirrors     int    `json:"mirrors"`
	Revision    int64  `json:"revision,omitempty"`
	Digest      string `json:"digest,omitempty"`
	Error       string `json:"error,omitempty"`
}

type marketListing struct {
	Candidates []market.Candidate      `json:"candidates"`
	Host       string                  `json:"host"`
	Error      string                  `json:"error,omitempty"`
	Revision   int64                   `json:"revision"`
	Sources    []marketSourceInfo      `json:"sources"`
	Catalog    []market.Package        `json:"catalog"`
	Modules    map[string]marketModule `json:"modules"`
	Blocked    map[string]string       `json:"blocked"`
}

func (svc *marketService) list(_ *http.Request) (any, error) {
	svc.server.apps.gate.RLock()
	defer svc.server.apps.gate.RUnlock()
	v, err := loadMarket(svc.server.db)
	if err != nil {
		return nil, err
	}
	out := marketListing{Candidates: candidates(svc.registry, v.Selected), Host: svc.host, Revision: v.Revision, Error: svc.configError, Modules: v.Modules, Blocked: map[string]string{}}
	check := func(p market.Package) {
		if why := svc.blocked(v, p); why != "" {
			out.Blocked[p.SHA256] = why
		}
	}
	for _, source := range svc.active(v) {
		info := marketSourceInfo{ID: source.ID, Fingerprint: source.Fingerprint(), Mirrors: len(source.Mirrors)}
		c, e := svc.catalog(v, source)
		if e != nil {
			info.Error = e.Error()
		} else {
			info.Revision, info.Digest = c.Revision, c.Digest
			for _, p := range c.Packages {
				check(p)
			}
			out.Catalog = append(out.Catalog, c.Packages...)
		}
		out.Sources = append(out.Sources, info)
	}
	for _, m := range v.Modules {
		check(m.Package)
	}
	return out, nil
}

func (svc *marketService) export(r *http.Request) (any, error) {
	v, err := loadMarket(svc.server.db)
	if err != nil {
		return nil, err
	}
	source, ok := svc.source(v, r.PathValue("source"))
	if !ok {
		return nil, problem(404, "签名来源不存在")
	}
	c, err := svc.catalog(v, source)
	if err != nil {
		return nil, err
	}
	if c.Raw == "" {
		return nil, problem(404, "尚未导入该来源")
	}
	if err = audit(svc.server.db, "admin", "market_export", source.ID+" "+c.Digest); err != nil {
		return nil, err
	}
	return map[string]string{"bundle": c.Raw}, nil
}

// Hold the app read gate only during local changes. No network operations
// run under a transaction, and stale previews cannot overwrite a newer one.
func (svc *marketService) transaction(rev int64, fn func(*sql.Tx, *marketState) error) error {
	s := svc.server
	s.apps.gate.RLock()
	defer s.apps.gate.RUnlock()
	s.apps.market.Lock()
	defer s.apps.market.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		v, err := loadMarket(tx)
		if err != nil {
			return err
		}
		if rev != v.Revision {
			return problem(409, "市场内容已更新，请刷新后重新确认")
		}
		return fn(tx, &v)
	})
}

func (svc *marketService) receive(r *http.Request, action string) (any, error) {
	var req struct {
		Revision int64  `json:"revision"`
		Source   string `json:"source"`
		Bundle   string `json:"bundle"`
		Archive  string `json:"archive"`
	}
	if err := pluginRequest(r, &req, 2<<20); err != nil {
		return nil, err
	}
	v, err := loadMarket(svc.server.db)
	if err != nil {
		return nil, err
	}
	if v.Revision != req.Revision {
		return nil, problem(409, "市场内容已更新，请刷新")
	}
	source, ok := svc.source(v, req.Source)
	if !ok || r.URL.RawQuery != "" {
		return nil, problem(422, "请指定本机已配置的签名来源")
	}
	var c market.Catalog
	if action == "refresh" || action == "inspect" {
		if req.Bundle != "" || req.Archive != "" || len(source.Mirrors) == 0 {
			return nil, problem(422, "刷新只接受已配置镜像的来源标识")
		}
		if _, web := svc.webSources[source.ID]; web {
			c, err = source.FetchWithTransport(r.Context(), publicDownload())
		} else {
			c, err = source.Fetch(r.Context())
		}
		if err != nil {
			return nil, problem(502, err.Error())
		}
	} else {
		raw, e := archive.Upload(req.Bundle, req.Archive, "market.json", market.MaxSize)
		if e != nil {
			return nil, problem(422, e.Error())
		}
		c, err = source.Verify(raw)
		if err != nil {
			return nil, problem(422, err.Error())
		}
	}
	err = svc.transaction(req.Revision, func(tx *sql.Tx, v *marketState) error {
		if e := svc.merge(v, c); e != nil || action == "check" || action == "inspect" {
			return e
		}
		return v.save(tx, action, fmt.Sprintf("%s@%d %s", c.Source, c.Revision, c.Digest))
	})
	if action == "inspect" && err == nil {
		return map[string]any{"catalog": c, "bundle": c.Raw}, nil
	}
	return c, err
}

func (svc *marketService) manage(r *http.Request) (any, error) {
	var cmd marketCommand
	r.Body = http.MaxBytesReader(nil, r.Body, 8192)
	if err := decode(r, &cmd); err != nil {
		return nil, err
	}
	return nil, svc.transaction(cmd.Revision, func(tx *sql.Tx, v *marketState) error {
		return svc.change(tx, v, cmd)
	})
}

func marketRecordsKey(id string) string { return "market-records/v1/" + id }
func loadMarketRecords(db persist.DB, id string) (market.Records, error) {
	var data market.Records
	err := persist.Load(db, marketRecordsKey(id), &data)
	if errors.Is(err, sql.ErrNoRows) {
		return market.Records{}, nil
	}
	return data, err
}

type marketWorkspace struct {
	Revision     int64           `json:"revision"`
	DataRevision int64           `json:"data_revision"`
	Package      market.Package  `json:"package"`
	Rows         []market.Record `json:"rows"`
	Totals       []int64         `json:"totals"`
}

func (svc *marketService) records(r *http.Request) (any, error) {
	var cmd struct {
		Revision     int64 `json:"revision"`
		DataRevision int64 `json:"data_revision"`
		market.Edit
	}
	id := r.PathValue("id")
	write := r.Method == "POST"
	if write {
		r.Body = http.MaxBytesReader(nil, r.Body, 128<<10)
		if err := decode(r, &cmd); err != nil {
			return nil, err
		}
	}
	var out marketWorkspace
	serve := func(db persist.DB, v *marketState) error {
		item := v.Modules[id]
		p := item.Package
		if item.Status != "enabled" || !slices.Contains(p.Permissions, "records.read") {
			return problem(404, "该模块未启用")
		}
		if why := svc.blocked(*v, p); why != "" {
			return problem(409, why)
		}
		data, err := loadMarketRecords(db, id)
		if err != nil {
			return err
		}
		if write {
			if cmd.DataRevision != data.Revision {
				return problem(409, "业务记录已更新，请刷新后重新确认")
			}
			if !slices.Contains(p.Permissions, "records."+cmd.Action) {
				return problem(403, "未授予模块此项权限")
			}
			n, err := data.Apply(p.Manifest, cmd.Edit)
			if err != nil {
				return problem(422, err.Error())
			}
			data.Revision++
			raw, err := json.Marshal(data)
			if err != nil {
				return err
			}
			if len(raw) > 2<<20 {
				return problem(409, "本模块业务数据超过 2 MiB 上限")
			}
			if err = persist.Save(db, marketRecordsKey(id), data); err != nil {
				return err
			}
			object := id + "@" + p.Version + "/" + strconv.FormatInt(n, 10)
			if cmd.State != "" {
				object += " " + cmd.State
			}
			if err = audit(db, "admin", "market_record_"+cmd.Action, object); err != nil {
				return err
			}
		}
		out = marketWorkspace{v.Revision, data.Revision, p, data.Rows, data.Totals(p.Manifest)}
		return nil
	}
	if write {
		return &out, svc.transaction(cmd.Revision, func(tx *sql.Tx, v *marketState) error { return serve(tx, v) })
	}
	s := svc.server
	s.apps.gate.RLock()
	defer s.apps.gate.RUnlock()
	s.apps.market.Lock()
	defer s.apps.market.Unlock()
	v, err := loadMarket(s.db)
	if err != nil {
		return nil, err
	}
	return &out, serve(s.db, &v)
}
