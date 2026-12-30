package control

import (
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sync"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

//go:embed widget_frame.js
var widgetFrameJS []byte

//go:embed widget_live2d.js
var liveFrameJS []byte

const (
	crispID = "crisp-support"
	liveID  = "live2d-companion"
)

var crispWebsite = regexp.MustCompile("^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$")

type widgetSettings struct {
	Enabled  bool   `json:"enabled"`
	Portal   bool   `json:"portal"`
	Public   bool   `json:"public"`
	Position string `json:"position"`
	Theme    string `json:"theme"`
	Website  string `json:"website,omitempty"`
	Mobile   string `json:"mobile"`
	Source   string `json:"source,omitempty"`
	Look     int    `json:"look,omitempty"`
}
type widgetCommand struct {
	pluginBinding
	Expected   string         `json:"expected"`
	Settings   widgetSettings `json:"settings"`
	Confirm    bool           `json:"confirm"`
	Disclosed  bool           `json:"disclosed"`
	BundlePin  string         `json:"bundle_sha256,omitempty"`
	RuntimePin string         `json:"runtime_sha256,omitempty"`
}
type widgetStatus struct {
	Revision    string         `json:"revision"`
	Settings    widgetSettings `json:"settings"`
	License     string         `json:"license,omitempty"`
	Digest      string         `json:"bundle_sha256,omitempty"`
	Unavailable bool           `json:"unavailable,omitempty"`
	Runtime     string         `json:"runtime_sha256,omitempty"`
	Looks       []widgetLook   `json:"looks,omitempty"`
	Changed     bool           `json:"changed,omitempty"`
}
type widgetRecord struct {
	Target   pluginTarget
	Revision string
	Bundle   string
	Settings widgetSettings
}
type widgetLaunch struct {
	Kind     string `json:"kind"`
	Revision string `json:"revision"`
	Position string `json:"position"`
	Theme    string `json:"theme"`
	Mobile   string `json:"mobile"`
	Demo     bool   `json:"demo,omitempty"`
	Look     int    `json:"look,omitempty"`
}
type frameOptions struct {
	Kind     string              `json:"kind"`
	Position string              `json:"position"`
	Theme    string              `json:"theme"`
	Website  string              `json:"website,omitempty"`
	Bundle   *plugins.LiveBundle `json:"bundle,omitempty"`
	Runtime  []byte              `json:"runtime,omitempty"`
	Demo     bool                `json:"demo,omitempty"`
}
type widgetLook struct {
	Character string `json:"character"`
	Costume   string `json:"costume"`
	Cubism    bool   `json:"cubism"`
}
type widgetAssets struct {
	looks       []widgetLook
	runtime     string
	runtimeHash string
	binding     string
	once        sync.Once
	license     string
	digest      string
	payload     []byte
	commitment  string
}

func (a *widgetAssets) licensed() (string, string) {
	a.once.Do(func() {
		pin := os.Getenv("HOPAXIS_LIVE2D_SHA256")
		data, e := plugins.ReadLiveBundle(os.Getenv("HOPAXIS_LIVE2D_BUNDLE"), pin)
		if e != nil {
			return
		}
		var runtime []byte
		var runtimePin string
		var looks []widgetLook
		for _, v := range data.Looks {
			looks = append(looks, widgetLook{v.Character, v.Costume, v.Cubism()})
			if v.Cubism() && runtime == nil {
				runtimePin = os.Getenv("HOPAXIS_LIVE2D_RUNTIME_SHA256")
				runtime, e = plugins.ReadLiveRuntime(os.Getenv("HOPAXIS_LIVE2D_RUNTIME"), runtimePin)
				if e != nil || len(runtime)+liveBytes(data) > 16<<20 {
					return
				}
			}
		}
		packed, err := json.Marshal(frameOptions{Kind: "live2d", Bundle: data, Runtime: runtime})
		if err == nil {
			a.license, a.digest, a.payload = data.License, pin, packed
			a.looks, a.runtime = looks, runtimePin
			a.binding = identity.Hash(pin + "/" + runtimePin)
			if runtime != nil {
				digest := sha256.Sum256(runtime)
				a.runtimeHash = base64.StdEncoding.EncodeToString(digest[:])
			}
			a.commitment = fmt.Sprintf("%x", sha256.Sum256(packed))
		}
	})
	return a.license, a.digest
}
func liveBytes(b *plugins.LiveBundle) int {
	n := 0
	for _, look := range b.Looks {
		for _, file := range look.Assets {
			n += len(file.Data)
		}
	}
	return n
}
func widgetAction(id string) string {
	switch id {
	case crispID:
		return plugins.CrispWidget
	case liveID:
		return plugins.LiveWidget
	}
	return ""
}
func widgetKind(id string) string {
	if id == crispID {
		return "crisp"
	}
	return "live2d"
}
func widgetKey(id string) string { return "plugin.widget/v1/" + id }
func resetWidget(tx *sql.Tx, id string) error {
	if widgetAction(id) == "" {
		return nil
	}
	return persist.Save(tx, widgetKey(id), widgetRecord{Revision: identity.Random()})
}
func widgetRead(db persist.DB, id string) (widgetRecord, error) {
	var record widgetRecord
	e := persist.Load(db, widgetKey(id), &record)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return record, e
}
func (v widgetSettings) valid(id string) bool {
	if v.Position != "left" && v.Position != "right" || !slices.Contains([]string{"blue", "purple", "teal", "grey"}, v.Theme) || v.Enabled && !v.Portal && !v.Public {
		return false
	}
	if v.Mobile != "manual" && v.Mobile != "hide" {
		return false
	}
	switch id {
	case crispID:
		validID := crispWebsite.MatchString(v.Website) && v.Website != "00000000-0000-0000-0000-000000000000"
		return v.Source == "" && v.Look == 0 && (validID || !v.Enabled && v.Website == "")
	case liveID:
		if v.Website != "" {
			return false
		}
		if v.Source == "local" {
			return v.Look >= 0 && v.Look < 16
		}
		return v.Look == 0 && (v.Source == "demo" || !v.Enabled && v.Source == "")
	}
	return false
}
func (s *Server) widgetSettings(binding pluginBinding, cmd *widgetCommand) (widgetStatus, error) {
	var result widgetStatus
	if !binding.panel() || widgetAction(binding.ID) != binding.Action {
		return result, problem(403, "无组件管理权限")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.db.Update(func(tx *sql.Tx) error {
		p, e := s.requirePluginBinding(tx, binding, snapshot{})
		if e != nil {
			return e
		}
		x, e := widgetRead(tx, p.ID)
		if e != nil {
			return e
		}
		if p.ID == liveID {
			if art, digest := s.widgetAssets.licensed(); art != "" {
				result.License, result.Digest = art, digest
				result.Looks, result.Runtime = s.widgetAssets.looks, s.widgetAssets.runtime
			} else {
				result.Unavailable = true
			}
		}
		if cmd != nil {
			if x.Revision != cmd.Expected || cmd.Expected == "" {
				return problem(409, "组件设置已变化，请重新打开")
			}
			if !cmd.Confirm || cmd.Settings.Enabled && !cmd.Disclosed || !cmd.Settings.valid(p.ID) {
				return problem(422, "请核对展示位置、工作区和授权声明")
			}
			var pin string
			if p.ID == liveID && cmd.Settings.Source == "local" {
				if result.Unavailable || cmd.Settings.Look >= len(result.Looks) || cmd.BundlePin != result.Digest || cmd.RuntimePin != result.Runtime {
					return problem(409, "请重新核对本地素材与运行时摘要")
				}
				pin = s.widgetAssets.binding
			} else if cmd.BundlePin != "" || cmd.RuntimePin != "" {
				return problem(422, "组件来源与摘要不一致")
			}
			x = widgetRecord{Target: p.target(), Revision: identity.Random(), Bundle: pin, Settings: cmd.Settings}
			if e = persist.Save(tx, widgetKey(p.ID), x); e != nil {
				return e
			}
			action := "widget_hidden"
			if cmd.Settings.Enabled {
				action = "widget_enabled"
			}
			if e = audit(tx, "admin", action, p.reference()); e != nil {
				return e
			}
		}
		result.Revision, result.Settings = x.Revision, x.Settings
		if !result.Settings.valid(p.ID) {
			result.Settings = widgetSettings{Position: "right", Theme: "blue", Mobile: "manual"}
			if p.ID == liveID {
				result.Settings.Position = "left"
				result.Settings.Mobile = "hide"
			}
		}
		if p.ID == liveID && x.Settings.Enabled && (x.Settings.Source == "" || x.Settings.Source == "local" && (result.Unavailable || x.Bundle != s.widgetAssets.binding || x.Settings.Look >= len(result.Looks))) {
			result.Changed = true
			result.Settings.Look = 0
			result.Settings.Enabled = false
		}
		return nil
	})
	return result, e
}

func (s *Server) visibleWidgets(tx *sql.Tx, surface string) ([]widgetLaunch, []frameOptions, error) {
	list := []widgetLaunch{}
	var frames []frameOptions
	if surface != "public" && surface != "portal" {
		return nil, nil, problem(400, "未知展示页面")
	}
	if site := s.site.active.Load(); surface == "public" && (site == nil || !site.Site.Enabled) {
		return list, nil, nil
	}
	if surface == "portal" && !s.appEnabled("commerce") {
		return list, nil, nil
	}
	for _, id := range []string{crispID, liveID} {
		x, e := widgetRead(tx, id)
		if e != nil {
			return nil, nil, e
		}
		v := x.Settings
		if !v.Enabled || !v.valid(id) || surface == "portal" && !v.Portal || surface == "public" && !v.Public || x.Target.ID != id {
			continue
		}
		p, e := s.operationItem(tx, x.Target)
		if e != nil {
			continue
		}
		trust, e := p.trust(tx)
		if e != nil || checkPluginTrust(tx, p, trust, pluginScope{Action: widgetAction(id)}, spec.Catalog{}) != nil {
			continue
		}
		item := frameOptions{Kind: widgetKind(id), Position: v.Position, Theme: v.Theme, Website: v.Website}
		if id == liveID {
			item.Demo = v.Source == "demo"
			if !item.Demo {
				art, _ := s.widgetAssets.licensed()
				if art == "" || s.widgetAssets.binding != x.Bundle || v.Look >= len(s.widgetAssets.looks) {
					continue
				}
			}
		}
		list = append(list, widgetLaunch{Kind: item.Kind, Revision: identity.Hash(x.Revision), Position: v.Position, Theme: v.Theme, Mobile: v.Mobile, Demo: item.Demo, Look: v.Look})
		frames = append(frames, item)
	}
	return list, frames, nil
}

// widgetRevision is only a rendering hint. The content handler rechecks
// the audience and current grant before releasing any runtime bytes.
func (s *Server) widgetRevision(tx *sql.Tx, surface string) string {
	if tx == nil {
		read, e := s.db.Begin()
		if e != nil {
			return ""
		}
		defer read.Rollback()
		tx = read
	}
	list, _, e := s.visibleWidgets(tx, surface)
	if e != nil || len(list) == 0 {
		return ""
	}
	data, e := json.Marshal(list)
	if e != nil {
		return ""
	}
	return identity.Hash(string(data))
}
func (s *Server) publicWidgets(r *http.Request, surface string) ([]widgetLaunch, []frameOptions, error) {
	tx, e := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return nil, nil, e
	}
	defer tx.Rollback()
	if surface == "portal" {
		if supportMode(r) != nil {
			return nil, nil, problem(403, "代看会话无法加载组件")
		}
		if _, e = commercePrincipal(tx, r); e != nil {
			return nil, nil, e
		}
	}
	return s.visibleWidgets(tx, surface)
}
func (s *Server) widgetFrame(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'self'; sandbox")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "SAMEORIGIN")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=(), fullscreen=()")
	resource := r.URL.Path == "/api/v2/public/widgets/content"
	q := r.URL.Query()
	if len(q) != 3 || len(q["surface"]) != 1 || len(q["kind"]) != 1 || len(q["v"]) != 1 || !resource && r.Header.Get("Sec-Fetch-Dest") != "" && r.Header.Get("Sec-Fetch-Dest") != "iframe" {
		http.NotFound(w, r)
		return
	}
	// Only the authenticated first-party fetch receives bytes. The
	// credentialless frame receives an integrity commitment and an inert
	// bootstrap, never a session credential, model, workspace ID or token.
	var list []widgetLaunch
	var frames []frameOptions
	var e error
	if resource {
		list, frames, e = s.publicWidgets(r, q.Get("surface"))
		if e != nil {
			write(w, nil, e)
			return
		}
	} else {
		tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			http.NotFound(w, r)
			return
		}
		list, frames, e = s.visibleWidgets(tx, q.Get("surface"))
		tx.Rollback()
		if e != nil {
			http.NotFound(w, r)
			return
		}
	}
	for i, item := range list {
		if item.Kind != q.Get("kind") || item.Revision != q.Get("v") {
			continue
		}
		var body []byte
		var commitment string
		if item.Kind == "live2d" && !item.Demo {
			body, commitment = s.widgetAssets.payload, s.widgetAssets.commitment
		} else {
			body, e = json.Marshal(frames[i])
			if e != nil {
				http.NotFound(w, r)
				return
			}
			commitment = fmt.Sprintf("%x", sha256.Sum256(body))
		}
		if resource {
			h.Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(body)
			return
		}
		script := widgetFrameJS
		if item.Kind == "live2d" {
			script = append(append([]byte{}, script...), liveFrameJS...)
		}
		digest := sha256.Sum256(script)
		csp := "sandbox allow-scripts; default-src 'none'; frame-ancestors 'self'; base-uri 'none'; form-action 'none'; object-src 'none'; script-src 'sha256-" + base64.StdEncoding.EncodeToString(digest[:]) + "'"
		if item.Kind == "crisp" {
			csp += " https://client.crisp.chat; connect-src https://client.crisp.chat https://storage.crisp.chat wss://client.relay.crisp.chat; img-src data: https://image.crisp.chat https://client.crisp.chat https://storage.crisp.chat; font-src https://client.crisp.chat; style-src 'unsafe-inline' https://client.crisp.chat; worker-src blob:; media-src https://client.crisp.chat"
		} else {
			// Blob data may hold images and model files, never scripts.
			if !item.Demo && s.widgetAssets.runtimeHash != "" {
				csp += " 'sha256-" + s.widgetAssets.runtimeHash + "' 'wasm-unsafe-eval'"
			}
			csp += "; style-src 'unsafe-inline'; img-src data: blob:; connect-src blob:"
		}
		h.Set("Content-Security-Policy", csp)
		h.Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, "<!doctype html><html><head><meta charset=utf-8><meta name=referrer content=no-referrer><meta name=viewport content='width=device-width, initial-scale=1'><title>HopAxis</title><style>html,body,canvas{margin:0;width:100%%;height:100%%;overflow:hidden}</style></head><body data-commitment=%s><script>%s</script></body></html>", commitment, script)
		return
	}
	http.NotFound(w, r)
}
func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "POST /plugins/widgets/status", func(r *http.Request) (any, error) {
			var binding pluginBinding
			if e := runtimeRequest(r, &binding); e != nil {
				return nil, e
			}
			return s.widgetSettings(binding, nil)
		})
		s.adminRoute(mux, "POST /plugins/widgets/save", func(r *http.Request) (any, error) {
			var cmd widgetCommand
			if e := runtimeRequest(r, &cmd); e != nil {
				return nil, e
			}
			return s.widgetSettings(cmd.pluginBinding, &cmd)
		})
		mux.HandleFunc("GET /api/v2/public/widgets", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if len(r.URL.Query()) != 1 || len(r.URL.Query()["surface"]) != 1 {
				write(w, nil, problem(400, "请指定展示页面"))
				return
			}
			list, _, e := s.publicWidgets(r, r.URL.Query().Get("surface"))
			write(w, list, e)
		})
		mux.HandleFunc("GET /api/v2/public/widgets/content", s.widgetFrame)
		mux.HandleFunc("GET /components/frame", s.widgetFrame)
	}})
}
