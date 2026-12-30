package control

import (
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The accepted connection is the only source of address information.
// No forwarded headers, third-party echo service or customer-supplied host.
func customerPeer(account, remote string) map[string]any {
	data := map[string]any{"account": account, "at": time.Now().Unix()}
	if ep, e := netip.ParseAddrPort(remote); e == nil && ep.Addr().Zone() == "" {
		ip := ep.Addr().Unmap()
		if ip.IsGlobalUnicast() || ip.IsLoopback() {
			data["address"] = ip.String()
			if ip.Is4() {
				data["family"] = "IPv4"
			} else {
				data["family"] = "IPv6"
			}
		}
	}
	return data
}

type networkCheck struct {
	Title  string `json:"title"`
	State  string `json:"state"`
	Detail string `json:"detail"`
}
type networkInspection struct {
	Account string         `json:"account"`
	Name    string         `json:"name"`
	Scope   string         `json:"scope"`
	At      int64          `json:"at"`
	Checks  []networkCheck `json:"checks"`
}

func (v *networkInspection) add(title, state, detail string) {
	v.Checks = append(v.Checks, networkCheck{title, state, detail})
}

// Only categorical conclusions leave the controller. Never expose raw
// worker errors, resource values, addresses, topology or backend identities.
func (v *networkInspection) runtime(tx *sql.Tx, nodes map[string]bool, now time.Time) error {
	missing, offline, unhealthy, unsupported := len(nodes) == 0, false, false, false
	pressure := map[string]bool{}
	for node := range nodes {
		st, e := status(tx, node)
		if e != nil {
			return e
		}
		offline = offline || !st.Enrolled || !st.Online
		unhealthy = unhealthy || st.Diverged || st.Error != ""
		unsupported = unsupported || !slices.Contains(st.Drivers, spec.HealthFeature)
		res := st.Resources
		if res == nil || !st.Online || res.SampledAt.Before(now.Add(-5*time.Minute)) || res.SampledAt.After(now.Add(time.Minute)) {
			missing = true
			continue
		}
		for title, value := range map[string]*float64{"CPU": res.CPU, "内存": res.Memory, "磁盘": res.Disk} {
			if value == nil || *value < 0 || *value > 100 {
				missing = true
				continue
			}
			if *value >= 90 {
				pressure[title] = true
			}
		}
	}
	switch {
	case len(nodes) == 0:
		v.add("运行状态", "unknown", "没有可核对的生效路径，请联系管理员。")
	case offline:
		v.add("运行状态", "warn", "主机未连接，请稍后重试。")
	case unhealthy:
		v.add("运行状态", "warn", "配置尚未同步或运行异常，请联系管理员。")
	case unsupported:
		v.add("运行状态", "warn", "节点版本不支持独立检测，请联系管理员。")
	default:
		v.add("运行状态", "ok", "管理连接正常，未上报运行错误。")
	}
	for _, name := range []string{"CPU", "内存", "磁盘"} {
		if pressure[name] {
			v.add(name, "warn", "近期负载达到 90% 或以上，建议避开繁忙时段复测。")
		}
	}
	if missing {
		v.add("资源样本", "unknown", "近 5 分钟的 CPU、内存或磁盘样本不完整。")
	} else if len(pressure) == 0 {
		v.add("资源样本", "ok", "近 5 分钟最新的 CPU、内存和磁盘占用均低于 90%。")
	}
	return nil
}

func (s *Server) customerInspection(tx *sql.Tx, cmd customerTestRequest) (networkInspection, error) {
	now := time.Now()
	out := networkInspection{Account: cmd.Account, At: now.Unix()}
	denied := problem(403, "请选择本人获权的主机或规则")
	cur, e := current(tx)
	if e != nil {
		return out, e
	}
	nodes := map[string]bool{}
	if cmd.Station != "" {
		stations, e := s.customerStations(tx, cur, cmd.Account)
		if e != nil {
			return out, e
		}
		at := slices.IndexFunc(stations, func(h customerStation) bool { return h.ID == cmd.Station })
		if at < 0 {
			return out, denied
		}
		h := stations[at]
		out.Name, out.Scope = h.Alias, "station"
		out.add("检测权限", "ok", "账户权益、主机授权与本机许可有效。")
		out.add("授权范围", "ok", fmt.Sprintf("独立目标 %d 个，指定来源的测速许可 %d 个。", len(h.Targets), len(h.Clients)))
		if slices.ContainsFunc(h.Targets, func(t spec.HealthStation) bool {
			return !h.Trace && slices.Contains(t.Methods, "traceroute") || !h.MTR && slices.Contains(t.Methods, "mtr")
		}) {
			out.add("路由工具", "warn", "部分逐跳检测工具不可用，请联系管理员核对。")
		}
		for _, item := range h.Clients {
			if !validIperfPort(tx, cur, h.node, item.Permit) {
				out.add("测速端口", "warn", "存在端口冲突或配置变更，请暂缓申请。")
				break
			}
		}
		nodes[h.node] = true
	} else {
		rec, e := selfLoad(tx, cmd.Account)
		if e != nil {
			return out, e
		}
		at := slices.IndexFunc(cur.Catalog.Services, func(v spec.Service) bool {
			return v.ID == cmd.Service && customerRulePermission(cur.Catalog, rec, cmd.Account, v)
		})
		if at < 0 {
			return out, denied
		}
		v := cur.Catalog.Services[at]
		out.Name, out.Scope = v.Name, "rule"
		out.add("规则权限", "ok", "本人规则，当前拥有自测权限。")
		if v.Disabled || targetExpired(v) {
			out.add("运行状态", "warn", "规则已停用或到期，恢复后可自测。")
			return out, nil
		}
		if _, _, _, err := diagnosisRule(tx, cmd.Account, v.ID); err != nil {
			var fault *fail
			if !errors.As(err, &fault) {
				return out, err
			}
			out.add("额度与入口", "warn", "当前禁止自测，请核对账户额度、有效期、入口及目标许可。")
			return out, nil
		}
		out.add("额度与入口", "ok", "转发授权、可用入口和额度检查通过。")
		targets := []string{v.Target}
		if v.Targets != nil {
			targets = v.Targets.Addresses
		}
		if slices.ContainsFunc(targets, func(target string) bool { return !diagnosisDestination(rec, v, target) }) {
			out.add("目标自测", "warn", "部分落地缺少精确 IP、域名或单个端口授权，自测时将跳过这些目标。")
		} else {
			out.add("目标自测", "ok", "落地地址与端口已获明确授权，执行时由节点再次核对。")
		}
		routes, e := publishedRoutes(tx, cur)
		if e != nil {
			return out, e
		}
		byID := map[string]spec.Listener{}
		for _, l := range cur.Plan.Listeners {
			byID[l.ID] = l
		}
		for _, r := range routes {
			if r.ServiceID != v.ID {
				continue
			}
			for _, path := range diagnosisPaths(r, byID) {
				for _, id := range path.ListenerIDs {
					if l, ok := byID[id]; ok {
						nodes[l.NodeID] = true
					}
				}
			}
		}
	}
	if d, e := active(tx); e != nil {
		return out, e
	} else if d.Job.ID != "" {
		out.add("配置变更", "warn", "存在进行中的配置变更，待确认后再测。")
	}
	err := out.runtime(tx, nodes, now)
	return out, err
}
