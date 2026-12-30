package plugins

import (
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"slices"
	"sync"
)

//go:embed catalog/*.json
var localStore embed.FS

// The catalog contains declarations only. The controller owns every
// operation and performs the same checks as a normal administrative action.
type Operation struct {
	Action string `json:"action"`
	Access string `json:"access"`
}

const (
	HostStatus      = "host.status"
	HostTraffic     = "host.traffic"
	CatalogCheck    = "catalog.check"
	NodeTCP         = "node.tcp"
	SyncStatus      = "host.snapshot"
	ServiceStatus   = "service.status"
	ServicePause    = "service.pause"
	ServiceResume   = "service.resume"
	ServiceRestart  = "service.restart"
	NodeInformation = "node.info"
	IngressPolicy   = "ingress.manage"
	CrispWidget     = "widget.crisp"
	LiveWidget      = "widget.live2d"
	LocalSource     = "hopaxis-store"
)

func (o Operation) valid() bool {
	switch o.Action {
	case HostStatus, ServiceStatus, HostTraffic, CatalogCheck:
		return o.Access == "read"
	case ServicePause, ServiceResume, CrispWidget, LiveWidget, SyncStatus:
		return o.Access == "write"
	case ServiceRestart, NodeInformation, IngressPolicy, NodeTCP:
		return o.Access == "execute"
	}
	return false
}
func (m Manifest) Declares(action string) bool {
	return slices.ContainsFunc(m.Operations, func(o Operation) bool { return o.Action == action && o.valid() })
}
func (m Manifest) verifyOperations(pkg Package) error {
	if len(m.Operations) == 0 {
		return nil
	}
	if len(m.Operations) > 12 || len(m.Actions) != 0 {
		return errors.New("业务权限不与旧节点动作混用，最多 12 项")
	}
	seen := map[string]bool{}
	for _, o := range m.Operations {
		if seen[o.Action] || !o.valid() {
			return errors.New("操作未开放、权限类别不符或声明重复")
		}
		switch o.Action {
		case SyncStatus:
			if !slices.ContainsFunc(m.Resources, func(r Resource) bool { return r.Key == "snapshots" }) {
				return errors.New("同步状态需声明 snapshots 资源")
			}
		case CrispWidget, LiveWidget, IngressPolicy:
			if !LocalPackage(pkg) {
				return errors.New("此操作仅限随控制器提供并核对摘要的应用")
			}
		}
		seen[o.Action] = true
	}
	return nil
}

// These packages can also be imported from a trusted offline copy. Bind
// privileged, host-rendered integrations to the exact bundled bytes.
var packaged = sync.OnceValue(func() []Package {
	entries, _ := localStore.ReadDir("catalog")
	var result []Package
	for _, entry := range entries {
		if entry.Name() == "bbr.json" || entry.IsDir() {
			continue
		}
		raw, err := localStore.ReadFile("catalog/" + entry.Name())
		if err != nil {
			continue
		}
		result = append(result, Package{Source: LocalSource, Manifest: string(raw), SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))})
	}
	return result
})

func Market() []Package           { return slices.Clone(packaged()) }
func LocalPackage(p Package) bool { return p.Source == LocalSource && slices.Contains(packaged(), p) }
