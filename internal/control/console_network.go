package control

import (
	"context"
	"database/sql"
	"net"
	"strconv"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/sshinstall"
)

func init() {
	registerSettings(settingsSpec{
		ID: "ssh", Group: "connections", Name: "SSH 授权主机", Info: "按主机登记地址与已独立核对的 SSH 公钥指纹。仅在执行接入或修复时输入登录凭据。", Limit: 256,
		source: func(s *Server) bool { return s.options.SSHTargets != "" },
		Fields: []settingField{
			field("id", "主机别名", "text!", "英文、数字、点、横线或下划线"),
			field("node", "绑定节点", "node", "新机器可留空，修复时须选已登记节点"),
			field("host", "SSH 地址", "text!", "主机名或 IP，不带端口"),
			field("port", "端口", "number", "默认 22"),
			field("user", "登录用户", "text!", "root 或可使用 sudo 的服务账号"),
			field("fingerprint", "SSH 主机公钥指纹", "text!", "在主机上运行 ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub 后核对 SHA256 指纹"),
			field("jump", "跳板机别名", "text", "可选，引用列表中的专用跳板机"),
			field("jump_only", "仅作跳板", "check", ""),
			field("relay_front", "允许接入管理中继前置", "check", ""),
			field("relay_setup", "允许部署管理中继", "check", ""),
			field("kernel_actions", "内核维护范围", "text", "例如 install,upgrade,remove。留空不授权"),
			field("host_key", "主机密钥类型", "select:ssh-ed25519|ecdsa-sha2-nistp256|ecdsa-sha2-nistp384|ecdsa-sha2-nistp521|rsa-sha2-512|rsa-sha2-256", "留空自动协商"),
		},
		parse: func(rows []settingRow) (any, error) {
			p := sshinstall.Policy{}
			for _, v := range rows {
				port := 22
				if v["port"] != "" {
					port, _ = strconv.Atoi(v["port"])
				}
				p.Hosts = append(p.Hosts, sshinstall.Grant{ID: v["id"], Host: v["host"], Port: port, User: v["user"], Node: v["node"], Fingerprint: v["fingerprint"], Jump: v["jump"], JumpOnly: v["jump_only"] == "1", HostKey: v["host_key"], KernelActions: v["kernel_actions"], RelayFront: v["relay_front"] == "1", RelaySetup: v["relay_setup"] == "1"})
			}
			if e := p.Validate(); e != nil {
				return nil, problem(422, "请核对主机别名、地址、端口、指纹、跳板及授权范围")
			}
			return p, nil
		},
		check: func(s *Server, tx *sql.Tx, _, rows []settingRow) error {
			if len(s.remote.slots) > 0 || len(s.remote.live) > 0 || len(s.remote.queue) > 0 {
				return problem(409, "请等待 SSH 任务结束后再更改主机授权")
			}
			if len(rows) == 0 {
				return nil
			}
			v, e := settingsRegistry["ssh"].parse(rows)
			if e != nil {
				return e
			}
			if _, e = s.combinedSSH(v.(sshinstall.Policy)); e != nil {
				return e
			}
			cur, e := current(tx)
			if e != nil {
				return e
			}
			for _, r := range rows {
				if r["node"] != "" {
					if _, ok := getNode(cur.Catalog, r["node"]); !ok {
						return problem(422, "请指定登记过的节点")
					}
				}
			}
			return nil
		},
	})
	registerSettings(settingsSpec{
		ID: "recovery", Group: "connections", Name: "主机换址服务商", Info: "只登记可用服务商。需要额外在主机保护中确认费用与触发条件，保存不会触发换址。", Limit: 256, Local: []string{"RECOVERY_PROVIDERS"},
		Fields: []settingField{
			field("node", "节点", "node!", ""), field("name", "服务商名称", "text!", ""), field("instance", "主机实例编号", "text!", ""),
			field("max_cost", "最高单次费用", "text!", "填写金额与币种，免费也请注明"),
			field("url", "换址服务 HTTPS 地址", "url", "通过本机适配器时留空"),
			field("address", "服务固定 IP", "text", "直接调用服务商时填写"),
			field("executor", "本机适配器编号", "text", "使用预置适配器时填写"),
			field("permit", "适配器许可摘要", "text", "使用预置适配器时填写"),
			field("reboot", "可能重启主机", "check", ""),
		},
		parse: func(rows []settingRow) (any, error) { return webAdapters(rows) },
		check: func(s *Server, tx *sql.Tx, prev, rows []settingRow) error {
			next, e := webAdapters(rows)
			if e != nil {
				return e
			}
			cur, e := current(tx)
			if e != nil {
				return e
			}
			existing, e := readAddressProviders()
			if e != nil {
				return problem(409, "请核对原有主机换址授权")
			}
			old, _ := webAdapters(prev)
			policies, e := recoveryPolicies(tx)
			if e != nil {
				return e
			}
			for id, adapter := range old {
				if w := policies[id]; w != nil && adapter != next[id] && (w.pending() || w.Rule.Mode != "off") {
					return problem(409, "请先停止对应主机的换址规则并核清已有任务")
				}
			}
			for id, a := range next {
				if _, ok := getNode(cur.Catalog, id); !ok || existing[id].Node != "" {
					return problem(422, "节点不存在或已有本机换址授权")
				}
				for _, v := range existing {
					if a.Permit != "" && a.Permit == v.Permit {
						return problem(422, "适配器授权已存在")
					}
				}
			}
			return persist.Save(tx, webAdapterKey, next)
		},
	})
}
func (s *Server) combinedSSH(extra sshinstall.Policy) (sshinstall.Policy, error) {
	p, e := sshinstall.ReadPolicy(s.options.SSHTargets)
	if e != nil || s.remote.policy != packageHash(p) {
		return sshinstall.Policy{}, problem(409, "原 SSH 授权已变化，请核对本机记录")
	}
	if len(extra.Hosts) == 0 {
		return p, nil
	}
	p.Hosts = append(p.Hosts, extra.Hosts...)
	if p.Validate() != nil {
		return sshinstall.Policy{}, problem(409, "SSH 主机与已有本机授权冲突")
	}
	p.Parallel = cap(s.remote.slots)
	return p, nil
}

const webAdapterKey = "console/host-adapters-v1"

func webAdapters(rows []settingRow) (map[string]addressAdapter, error) {
	out := map[string]addressAdapter{}
	seen := map[string]bool{}
	for _, r := range rows {
		a := addressAdapter{Executor: r["executor"], Permit: r["permit"], Name: r["name"], Node: r["node"], Instance: r["instance"], URL: r["url"], Address: r["address"], MayReboot: r["reboot"] == "1", MaxCost: r["max_cost"]}
		if !a.valid() || out[a.Node].Node != "" || a.Permit != "" && seen[a.Permit] {
			return nil, problem(422, "请核对换址服务商、HTTPS 地址与固定 IP，或指定独立的许可摘要")
		}
		out[a.Node] = a
		seen[a.Permit] = true
	}
	return out, nil
}
func addressProviders(dbs ...persist.DB) (map[string]addressAdapter, error) {
	items, err := readAddressProviders()
	if err != nil || len(dbs) == 0 {
		return items, err
	}
	var web map[string]addressAdapter
	if e := tgLoad(dbs[0], webAdapterKey, &web); e != nil {
		return nil, e
	}
	for id, a := range web {
		if items[id].Node != "" || id != a.Node || !a.valid() {
			return nil, problem(409, "换址授权有冲突，请先核对")
		}
		items[id] = a
	}
	return items, nil
}

// Resolve once per connection. Never pass an unverified hostname to a
// second resolver or a proxy after checking the returned addresses.
func publicSettingsDial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, e := net.SplitHostPort(address)
	if e != nil || host == "" {
		return nil, problem(422, "服务地址无效")
	}
	return publicEndpointDial(ctx, host, port)
}
