package control

import (
	"database/sql"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type kernelNodeView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Online    bool      `json:"online"`
	Supported bool      `json:"supported"`
	Version   string    `json:"version"`
	Source    string    `json:"source"`
	Checked   time.Time `json:"checked,omitzero"`
	spec.KernelInventory
	binding string
}

type kernelDirectory struct {
	Nodes []kernelNodeView `json:"nodes"`
	Tasks []kernelJob      `json:"tasks"`
}

// Cache availability only for the lifetime of a single API read. A package
// removed or changed after review is verified again at the mTLS file handler.
type kernelSources map[string]string

func (s *Server) kernelSourceFor(r kernelSnapshot, memo kernelSources) string {
	v := r.Inventory
	if v.Manifest == "" {
		return "untrusted"
	}
	if v.Offline {
		return "offline"
	}
	realm, _ := v.Find("realm")
	gost, _ := v.Find("gost")
	key := r.Release + "/" + v.Manifest + "/" + v.Arch + "/" + realm.Latest + "/" + gost.Latest
	if result := memo[key]; result != "" {
		return result
	}
	memo[key] = "missing"
	f, err := s.openNodePackage(r.Release, v.Manifest, distribution.ManifestName)
	if err != nil {
		return "missing"
	}
	raw, err := io.ReadAll(io.LimitReader(f, distribution.MaxManifest+1))
	f.Close()
	if err != nil {
		return "missing"
	}
	d, err := distribution.ParseManifest(r.Release, v.Manifest, raw)
	if err != nil || d.Files["hopaxis-drivers-linux-"+v.Arch+".tar.gz"] == "" || d.Files[distribution.DriverVersionsName] == "" {
		return "missing"
	}
	f, err = s.openNodePackage(r.Release, v.Manifest, distribution.DriverVersionsName)
	if err != nil {
		return "missing"
	}
	info, readErr := io.ReadAll(io.LimitReader(f, distribution.NodeLimit(distribution.DriverVersionsName)+1))
	f.Close()
	versions, err := distribution.VerifySmall(distribution.DriverVersionsName, info, d.Files[distribution.DriverVersionsName])
	if readErr != nil || err != nil || versions["realm"] != realm.Latest || versions["gost"] != gost.Latest {
		return "missing"
	}
	memo[key] = "controller"
	return "controller"
}

func (s *Server) kernelNodeView(db persist.DB, n spec.NodeStatus, name string, memo kernelSources) (kernelNodeView, error) {
	out := kernelNodeView{ID: n.ID, Name: name, Version: n.Version, Online: n.Online, Source: "missing"}
	out.Allowed = []string{}
	out.Items = []spec.KernelStatus{}
	if n.Enrolled && slices.Contains(n.Drivers, spec.KernelFeature) {
		var snap kernelSnapshot
		if err := loadKernelData(db, kernelSnapshotKey(n.ID), &snap); err != nil {
			return out, err
		}
		if !snap.Seen.IsZero() && snap.Release == n.Version {
			bind, err := kernelIdentity(db, n.ID)
			if err != nil {
				return out, err
			}
			if bind == snap.Identity {
				out.KernelInventory = snap.Inventory
				out.binding, out.Checked = bind, snap.Checked
				out.Supported = n.Online && !n.Diverged && (n.Update == nil || !n.Update.Busy) && time.Since(snap.Seen) < kernelSnapshotTTL
				out.Source = s.kernelSourceFor(snap, memo)
				return out, nil
			}
		}
	}
	for _, driver := range spec.KernelNames() {
		item := spec.KernelStatus{Driver: driver, State: "unknown", Reason: "legacy"}
		if slices.Contains(n.Drivers, driver) {
			item.State = "ready"
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

func (s *Server) listKernels(r *http.Request) (any, error) {
	id := r.URL.Query().Get("node")
	out := kernelDirectory{Nodes: []kernelNodeView{}, Tasks: []kernelJob{}}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.db.Update(func(tx *sql.Tx) error {
		cur, err := current(tx)
		if err != nil {
			return err
		}
		memo := kernelSources{}
		for _, n := range cur.Catalog.Nodes {
			if id != "" && n.ID != id {
				continue
			}
			st, e := status(tx, n.ID)
			if e != nil {
				return e
			}
			view, e := s.kernelNodeView(tx, st, n.Name, memo)
			if e != nil {
				return e
			}
			out.Nodes = append(out.Nodes, view)
		}
		if id != "" && len(out.Nodes) == 0 {
			return problem(404, "未找到对应节点")
		}
		q, e := activeKernels(tx)
		if e != nil {
			return e
		}
		for node, item := range q {
			if id == "" || node == id {
				out.Tasks = append(out.Tasks, item.Job)
			}
		}
		var history []kernelJob
		if e = loadKernelData(tx, kernelHistoryKey, &history); e != nil {
			return e
		}
		for _, item := range history {
			if id == "" || item.Node == id {
				out.Tasks = append(out.Tasks, item)
			}
		}
		slices.SortFunc(out.Tasks, func(a, b kernelJob) int { return b.Updated.Compare(a.Updated) })
		return nil
	})
	return out, err
}

// Resolve actual listener ownership. In particular a merchant destination
// creates no local worker, and GOST tunnels use the built-in relay.
func (s *Server) kernelRequirements(db persist.DB, plan spec.Plan) ([]spec.KernelRequirement, error) {
	out := []spec.KernelRequirement{}
	seen := map[string]bool{}
	nodes := map[string]kernelNodeView{}
	memo := kernelSources{}
	for _, listener := range plan.Listeners {
		name, id := spec.ListenerKernel(listener), listener.NodeID
		key := id + "/" + name
		if seen[key] || id == "" || !slices.Contains(spec.KernelNames(), name) {
			continue
		}
		seen[key] = true
		node, ok := nodes[id]
		if !ok {
			st, e := status(db, id)
			if e != nil {
				return nil, e
			}
			node, e = s.kernelNodeView(db, st, "", memo)
			if e != nil {
				return nil, e
			}
			nodes[id] = node
		}
		item, _ := node.Find(name)
		if item.State == "ready" && node.Online {
			continue
		}
		req := spec.KernelRequirement{Node: id, Driver: name, State: item.State, Version: item.Latest, CanRefresh: node.Supported}
		switch {
		case !node.Online:
			req.State, req.Reason = "offline", "节点未上线"
		case !node.Supported:
			req.Reason = "需升级 Node 或等待最新驱动上报"
		case name != "realm" && name != "gost":
			req.Reason = "请在节点本机核对驱动依赖和授权"
		case !node.SupportsPackages():
			req.Reason = "远程安装仅支持 Linux amd64、arm64 和 armv7"
		case node.Source != "controller" && node.Source != "offline":
			req.Reason = "请先核对节点可信清单并准备驱动包"
		case item.State == "incompatible" && item.Latest != "" && item.Version != item.Latest:
			req.CanUpgrade = node.Allows("upgrade")
			if !req.CanUpgrade {
				req.Reason = "本机未授权升级内核"
			}
		case item.State != "missing" || item.Active > 0:
			req.Reason = "此内核需要单独检查或修复"
		case !node.Allows("install"):
			req.Reason = "本机未授权安装内核"
		default:
			req.CanInstall = true
		}
		out = append(out, req)
	}
	slices.SortFunc(out, func(a, b spec.KernelRequirement) int {
		return strings.Compare(a.Node+"/"+a.Driver, b.Node+"/"+b.Driver)
	})
	return out, nil
}
