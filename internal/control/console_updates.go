package control

import (
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/pem"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

const updateSourceID = "updates-source"
const mirrorSourceID = "package-mirrors"

type panelIndex struct {
	url    string
	manual bool
}
type managedMirrors struct {
	urls         []string
	certificates map[string]*x509.CertPool
}

func init() {
	registerSettings(settingsSpec{
		ID: updateSourceID, Group: "extensions", Name: "版本检查来源",
		Info: "默认检查 GitHub 正式版。可替换为自己的 HTTPS 版本索引，或暂停联网检查。版本信息不会授权下载或自动安装。",
		Fields: []settingField{
			field("url", "HTTPS 版本索引", "url", "填写索引文件地址，留空使用 GitHub。"),
			field("manual", "仅手动指定版本", "check", "关闭版本与历史查询，保留原自动检查偏好。"),
		}, Local: []string{"UPDATE_INDEX", "MIRROR_ONLY"},
		parse: func(rows []settingRow) (any, error) {
			state := panelIndex{url: rows[0]["url"], manual: rows[0]["manual"] == "1"}
			if state.url != "" {
				if state.manual {
					return nil, problem(422, "仅手动模式请留空版本索引")
				}
				if err := publicSettingsURL(state.url); err != nil {
					return nil, err
				}
			}
			return state, nil
		},
		lock: func(s *Server) *sync.Mutex { return &s.updates.checking },
		check: func(s *Server, tx *sql.Tx, _, rows []settingRow) error {
			if len(rows) > 0 {
				if s.options.UpdateDir != "" {
					return problem(409, "当前主机使用专用离线目录，在线索引不会生效")
				}
				if os.Getenv("HOPAXIS_MIRROR_ONLY") == "1" && rows[0]["manual"] != "1" {
					if _, e := distribution.MirrorURL(rows[0]["url"]); e != nil {
						return problem(409, "主机禁止官方回源，请提供独立的 HTTPS 镜像索引")
					}
				}
			}
			current, e := loadUpdateSettings(tx)
			if e != nil {
				return e
			}
			// Invalidate cached release notices, including the public mobile
			// projection. Keep the opt-in bit, never check as part of a save.
			return persist.Save(tx, updatePreferencesKey, updateSettings{Revision: current.Revision + 1, Auto: current.Auto})
		},
		activate: func(s *Server, _ settingValue) {
			s.updates.lastCheck = time.Time{}
			s.updateBadge(updateSettings{})
		},
	})
	registerSettings(settingsSpec{
		ID: mirrorSourceID, Group: "extensions", Name: "节点安装包镜像",
		Info:  "添加可用下载地址，随后在节点安装包中选择镜像与优先级。保存不会下载文件。只对已核对摘要的版本使用自建镜像。",
		Limit: 8, Local: []string{"NODE_PACKAGE_SOURCES", "NODE_PACKAGE_CA_FILE"},
		Fields: []settingField{
			field("url", "镜像根地址", "url!", "公网 HTTPS 根地址，不含版本号。"),
			field("ca", "镜像 CA 证书", "file", "选填 PEM 格式的 CA，仅此镜像使用。请勿上传私钥。"),
		},
		parse: parseManagedMirrors,
		lock:  func(s *Server) *sync.Mutex { return &s.nodePackages.mu },
		check: func(s *Server, tx *sql.Tx, _, rows []settingRow) error {
			p := &s.nodePackages
			if p.auto != nil || p.state.Job.busy() {
				return problem(409, "节点安装包正在使用，请稍后再改镜像")
			}
			roots, err := distribution.AllowedMirrors(s.options.NodePackageSources)
			if err != nil {
				return problem(409, "部署配置的镜像不可用")
			}
			for _, r := range rows {
				url, _ := distribution.MirrorURL(r["url"])
				if slices.Contains(roots, url) {
					return problem(409, "该地址已由部署配置授权")
				}
				roots = append(roots, url)
			}
			if len(roots) > 8 {
				return problem(422, "安装包镜像合计不能超过 8 个")
			}
			for _, root := range p.state.Settings.Mirrors {
				if !slices.Contains(roots, root) {
					return problem(409, "请先在分发设置中取消使用要移除的镜像")
				}
			}
			next := p.state
			next.Revision++
			next.Checks = nil
			return persist.Save(tx, nodePackagesKey, next)
		},
		activate: func(s *Server, value settingValue) {
			p := &s.nodePackages
			roots, _ := distribution.AllowedMirrors(s.options.NodePackageSources)
			m, _ := value.parsed.(managedMirrors)
			p.allowed = append(roots, m.urls...)
			p.state.Revision++
			p.state.Checks = nil
		},
	})
}

func (s *Server) releaseIndex() updatecenter.Index {
	index := updatecenter.LocalIndex(http.DefaultTransport)
	if s.options.UpdateDir == "" {
		if v, ok := s.setting(updateSourceID).parsed.(panelIndex); ok {
			index.URL = v.url
			if v.manual {
				index.MirrorOnly = "1"
			}
			if v.url != "" {
				index.Transport = publicDownload()
			}
		}
	}
	return index
}

func parseManagedMirrors(rows []settingRow) (any, error) {
	out := managedMirrors{certificates: map[string]*x509.CertPool{}}
	for _, row := range rows {
		url, err := distribution.MirrorURL(row["url"])
		if err != nil || slices.Contains(out.urls, url) {
			return nil, problem(422, "镜像地址无效、重复或属于官方源")
		}
		if err := publicSettingsURL(url); err != nil {
			return nil, err
		}
		row["url"] = url
		out.urls = append(out.urls, url)
		if row["ca"] == "" {
			continue
		}
		ca := x509.NewCertPool()
		text := row["ca"]
		for text != "" {
			if !strings.HasPrefix(text, "-----BEGIN CERTIFICATE-----") {
				return nil, problem(422, "只接受 PEM 格式的 CA 证书")
			}
			block, rest := pem.Decode([]byte(text))
			if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) > 0 {
				return nil, problem(422, "镜像 CA 证书无效")
			}
			cert, err := x509.ParseCertificate(block.Bytes)
			if err != nil || !cert.IsCA {
				return nil, problem(422, "镜像证书必须是有效的 CA")
			}
			ca.AddCert(cert)
			text = strings.TrimSpace(string(rest))
		}
		out.certificates[url] = ca
	}
	return out, nil
}

func (s *Server) packageFetcher(cfg packageSettings, version, pin string, report func(distribution.Progress)) (*distribution.Fetcher, error) {
	p := &s.nodePackages
	// Called by an admitted job or upgrade flight. Do not permit a different
	// mirror's root CA to authenticate the official release or other mirrors.
	p.mu.Lock()
	roots := slices.Clone(p.allowed)
	extra, _ := s.setting(mirrorSourceID).parsed.(managedMirrors)
	official := p.official && cfg.AllowOfficial && !cfg.MirrorOnly
	p.mu.Unlock()
	f, err := distribution.NewFetcher(roots, cfg.Mirrors, official, version, pin, report)
	if err != nil {
		return nil, err
	}
	for _, base := range extra.urls {
		tr := publicDownload()
		tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: extra.certificates[base]}
		tr.ResponseHeaderTimeout = 15 * time.Second
		tr.TLSHandshakeTimeout = 8 * time.Second
		f.UseMirrorTransport(base, tr)
	}
	return f, nil
}
