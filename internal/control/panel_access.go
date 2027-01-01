package control

import (
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type panelAccess struct {
	origins []string
	ports   []int
}

func init() {
	registerSettings(settingsSpec{ID: "panel-access", Group: "connections", Name: "受信管理地址与端口",
		Info:  "这里只登记备选项，不改变当前监听或向节点下发。请在管理地址与 HTTPS 中预览并试用，在节点维护中逐项审批改派。本机已明确限定的项目仍按本机授权。",
		Local: []string{"MANAGEMENT_ORIGINS", "PANEL_PORTS"},
		Fields: []settingField{
			field("origins", "备选 HTTPS 管理地址", "textarea", "每行一个 HTTPS 根地址，可包含公网端口。不要填写 /admin、账号、路径或查询参数。"),
			field("ports", "备选监听端口", "text", "端口范围 1024–65535，使用逗号分隔。只沿用进程原先绑定的 IP。"),
		}, parse: func(rows []settingRow) (any, error) { return parsePanelAccess(rows[0]) }, check: checkPanelAccess,
	})
	registerSettings(settingsSpec{ID: "panel-ca", Group: "connections", Name: "管理证书信任链",
		Info:  "仅用来验证在管理地址与 HTTPS 中上传的服务端证书。不会修改操作系统或节点的受信根，也不会自动替换当前证书。若已指定本机信任文件，仍以该文件为准。",
		Local: []string{"PANEL_CA_FILE"}, Fields: []settingField{field("pem", "额外信任的 CA 证书（PEM）", "key!", "只接收 CA 证书，不得含私钥。最多 10 张，合计 64 KiB。")},
		parse: func(rows []settingRow) (any, error) { return panelTrust(rows[0]["pem"]) },
		check: func(s *Server, _ *sql.Tx, _, rows []settingRow) error {
			if len(rows) == 0 {
				return nil
			}
			if os.Getenv("HOPAXIS_PANEL_CA_FILE") != "" {
				return problem(409, "本机已限定管理证书信任文件，不能在网页替换")
			}
			roots, err := panelTrust(rows[0]["pem"])
			if err != nil {
				return err
			}
			now := time.Now()
			for _, ca := range roots {
				if now.Before(ca.NotBefore) || !now.Before(ca.NotAfter) {
					return problem(422, "CA 证书尚未生效或已过期")
				}
			}
			return nil
		},
	})
}

func parsePanelAccess(raw settingRow) (panelAccess, error) {
	var v panelAccess
	split := func(text string) []string {
		return strings.Fields(strings.NewReplacer(",", " ", "，", " ").Replace(text))
	}
	for _, x := range split(raw["origins"]) {
		x = strings.TrimSuffix(x, "/")
		if !spec.ValidManagementEndpoint(x) || len(v.origins) >= 32 || slices.Contains(v.origins, x) {
			return v, problem(422, "请填写最多 32 个不同的 HTTPS 管理根地址")
		}
		v.origins = append(v.origins, x)
	}
	for _, x := range split(raw["ports"]) {
		n, e := strconv.Atoi(x)
		if e != nil || strconv.Itoa(n) != x || n < 1024 || n > 65535 || len(v.ports) >= 32 || slices.Contains(v.ports, n) {
			return v, problem(422, "请填写最多 32 个不同的监听端口，范围 1024–65535")
		}
		v.ports = append(v.ports, n)
	}
	if len(v.origins)+len(v.ports) == 0 {
		return v, problem(422, "请填写 HTTPS 地址或监听端口")
	}
	return v, nil
}

func (s *Server) panelAccess() panelAccess {
	value, _ := s.setting("panel-access").parsed.(panelAccess)
	// Explicit local allowlists are upper bounds, even for restored settings.
	if os.Getenv("HOPAXIS_MANAGEMENT_ORIGINS") != "" {
		value.origins = nil
	}
	if os.Getenv("HOPAXIS_PANEL_PORTS") != "" {
		value.ports = nil
	}
	return value
}

func checkPanelAccess(s *Server, tx *sql.Tx, old, next []settingRow) error {
	var before, after panelAccess
	if len(old) > 0 {
		before, _ = parsePanelAccess(old[0])
	}
	if len(next) > 0 {
		after, _ = parsePanelAccess(next[0])
		if len(after.origins) > 0 && os.Getenv("HOPAXIS_MANAGEMENT_ORIGINS") != "" && !slices.Equal(before.origins, after.origins) {
			return problem(409, "本机已限定受信管理地址，请按本机授权选择")
		}
		if len(after.ports) > 0 && os.Getenv("HOPAXIS_PANEL_PORTS") != "" && !slices.Equal(before.ports, after.ports) {
			return problem(409, "本机已限定监听端口，请按本机授权选择")
		}
	}
	removed := func(origin string) bool {
		return slices.Contains(before.origins, origin) && !slices.Contains(after.origins, origin)
	}
	file := filepath.Join(s.options.DataDir, "panel-https.json")
	if panelPrivate(file, false) {
		b, e := os.ReadFile(file)
		var live panelBinding
		if e != nil || json.Unmarshal(b, &live) != nil {
			return problem(409, "无法核对本机管理入口记录")
		}
		if live.Grant != "" && (removed(live.Origin) || slices.Contains(before.ports, live.Port) && !slices.Contains(after.ports, live.Port)) {
			return problem(409, "请先切换并确认新的管理入口，再移除当前地址或端口")
		}
	}
	if len(before.origins) == 0 {
		return nil
	}
	state, e := current(tx)
	if e != nil {
		return e
	}
	for _, node := range state.Catalog.Nodes {
		var m managementAssignment
		if e = tgLoad(tx, managementConfigKey+node.ID, &m); e != nil {
			return e
		}
		if m.Config.Direct != "" && removed(m.Config.Direct) {
			return problem(409, "节点仍使用该管理地址，请先在节点维护中完成改派")
		}
	}
	return nil
}

func panelTrust(raw string) ([]*x509.Certificate, error) {
	invalid := problem(422, "请只提供有效的 PEM CA 证书，不能包含私钥或附加文本")
	if len(raw) == 0 || len(raw) > panelPEMLimit {
		return nil, invalid
	}
	var roots []*x509.Certificate
	for input := strings.TrimSpace(raw); input != ""; {
		if !strings.HasPrefix(input, "-----BEGIN CERTIFICATE-----") || len(roots) >= 10 {
			return nil, invalid
		}
		block, rest := pem.Decode([]byte(input))
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) > 0 {
			return nil, invalid
		}
		cert, e := x509.ParseCertificate(block.Bytes)
		if e != nil || !cert.BasicConstraintsValid || !cert.IsCA || cert.KeyUsage != 0 && cert.KeyUsage&x509.KeyUsageCertSign == 0 {
			return nil, invalid
		}
		roots = append(roots, cert)
		input = strings.TrimSpace(string(rest))
	}
	if len(roots) == 0 || len(roots) != strings.Count(raw, "-----BEGIN ") {
		return nil, invalid
	}
	return roots, nil
}

func (s *Server) panelPolicyRevision() int64 {
	return max(s.setting("panel-access").Revision, s.setting("panel-ca").Revision)
}

// A database import can populate the edit choices, never a listening socket.
// Only a binding confirmed on this machine is saved outside the primary DB.
// The seal ties all its fields to the controller's persistent identity.
func panelGrantContent(b panelBinding) string {
	b.Grant = ""
	raw, _ := json.Marshal(b)
	return string(raw)
}
func (h *PanelHost) bootstrapAllowed(b panelBinding) bool {
	if h.allowed(b) {
		return true
	}
	if !strings.HasPrefix(b.Grant, "enc1.") || !spec.ValidManagementEndpoint(b.Origin) || b.Port < 1 || b.Port > 65535 ||
		b.Upload != "" && (b.Builtin || !panelUploadID.MatchString(b.Upload)) {
		return false
	}
	if !slices.Contains(h.ports(), b.Port) && (os.Getenv("HOPAXIS_PANEL_PORTS") != "" || b.Port < 1024) {
		return false
	}
	return os.Getenv("HOPAXIS_MANAGEMENT_ORIGINS") == "" || slices.Contains(h.origins(), b.Origin)
}
func (s *Server) verifyPanelGrant(b panelBinding) bool {
	if b.Grant == "" {
		return true
	}
	proof, e := identity.OpenMaterial(s.auth.Root.Key, "panel/local-binding/v1", b.Grant)
	return e == nil && identity.Matches(proof, panelGrantContent(b))
}
