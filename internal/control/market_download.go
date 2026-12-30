package control

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/market/archive"
	"github.com/Loong1996/HopAxis/v2/internal/market/release"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

type marketDownload struct {
	Format  string   `json:"format"`
	Sources []string `json:"sources"`
	Release bool     `json:"release"`
}
type marketFile struct {
	Data   []byte `json:"data"`
	Digest string `json:"sha256"`
}

func downloadCatalogs(s *Server, r *http.Request, kind string, load func(string) (string, error)) (any, error) {
	var q marketDownload
	if e := runtimeRequest(r, &q); e != nil {
		return nil, e
	}
	if q.Format != "zip" && q.Format != "tgz" || q.Release && (len(q.Sources) != 0 || kind != "market") || !q.Release && (len(q.Sources) == 0 || len(q.Sources) > 16) {
		return nil, problem(422, "请选择随版包或签名来源和归档格式")
	}
	var raw []byte
	var err error
	if q.Release {
		raw, err = release.Bundle(q.Format)
	} else {
		files := map[string][]byte{}
		total := 0
		for i, id := range q.Sources {
			if slices.Contains(q.Sources[:i], id) {
				return nil, problem(422, "来源重复")
			}
			bundle, e := load(id)
			if e != nil {
				return nil, e
			}
			total += len(bundle)
			if total > 8<<20 {
				return nil, problem(422, "本批超出 8 MiB，请分批下载")
			}
			name := kind + ".json"
			if len(q.Sources) > 1 {
				name = id + "-" + name
			}
			files[name] = []byte(bundle)
		}
		raw, err = archive.Pack(q.Format, files)
	}
	if err != nil {
		return nil, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	obj := strings.Join(q.Sources, ",")
	if q.Release {
		obj = "release"
	}
	if err = audit(s.db, "admin", kind+"_download", obj+" "+digest); err != nil {
		return nil, err
	}
	return marketFile{raw, digest}, nil
}
func (svc *marketService) download(r *http.Request) (any, error) {
	v, e := loadMarket(svc.server.db)
	if e != nil {
		return nil, e
	}
	return downloadCatalogs(svc.server, r, "market", func(id string) (string, error) {
		source, ok := svc.source(v, id)
		if !ok {
			return "", problem(409, "来源未登记")
		}
		c, e := svc.catalog(v, source)
		if e != nil {
			return "", e
		}
		if c.Raw == "" {
			return "", problem(409, "来源尚未同步 "+id)
		}
		return c.Raw, nil
	})
}
func remoteBundleKey(id string) string { return "plugin.signed/v1/" + id }

func (s *Server) downloadPlugins(cs pluginCatalogs, r *http.Request) (any, error) {
	state, e := loadRemotePlugins(s.db)
	if e != nil {
		return nil, e
	}
	return downloadCatalogs(s, r, "plugins", func(id string) (string, error) {
		remote := cs.lookup(state, id)
		if remote == nil {
			return "", problem(409, "来源未登记")
		}
		var bundle string
		if e := persist.Load(s.db, remoteBundleKey(id), &bundle); e != nil {
			return "", problem(409, "请先同步或导入该签名包 "+id)
		}
		c, e := remote.Verify([]byte(bundle))
		h := state.Heads[id]
		if e != nil || h.Revision != c.Revision || h.Digest != c.Digest || h.Fingerprint != remote.Fingerprint() {
			return "", problem(409, "验签失败或目录已更新，请重新同步 "+id)
		}
		return bundle, nil
	})
}
