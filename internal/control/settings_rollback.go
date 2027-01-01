package control

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

const nodeSettingsMinimum = "v2.12.0"

// Check local, approval-bound state as well as the database. Earlier
// releases cannot read a web-provisioned listener or primary credentials.
func (s *Server) guardControllerTarget(db persist.DB, target string) error {
	if updatecenter.Newer(nodeSettingsMinimum, target) {
		if cfg := s.console.values.Load(); cfg != nil {
			for _, group := range cfg.groups {
				if len(group.Rows) > 0 {
					return problem(409, "旧版无法使用面板保存的功能配置，请先核对各项依赖、迁回本机并清除面板配置")
				}
			}
		}
		if dir := s.options.DataDir; dir != "" {
			profile, _, e := persist.ActiveConsolePrimary(dir)
			if e != nil || profile != "" {
				return problem(409, "请先将主库切换到旧版可识别的本机配置，再降级控制器")
			}
			file := filepath.Join(dir, "panel-https.json")
			if _, e = os.Lstat(file); !errors.Is(e, os.ErrNotExist) {
				if e != nil || !panelPrivate(file, false) {
					return problem(409, "无法核对本机管理入口记录")
				}
				b, e := os.ReadFile(file)
				var live panelBinding
				if e != nil || json.Unmarshal(b, &live) != nil || live.Grant != "" {
					return problem(409, "请先将管理入口切换至本机授权的地址与端口并确认，再降级控制器")
				}
			}
		}
	}
	return guardControllerTarget(db, target)
}

// Removed or replaced node identities must not leave an irreversible block.
// Closing the cursor before checking certificates also permits one-connection
// stores to use the same code both inside and outside a transaction.
func guardAllNodeSettings(db persist.DB) error {
	rows, e := db.Query("SELECT v FROM kv WHERE k >= ? AND k < ?", nodeSettingsKey(""), "node-settings/v10")
	if e != nil {
		return e
	}
	defer rows.Close()
	var pending []settingsRecord
	for rows.Next() {
		var raw []byte
		var v settingsRecord
		if e = rows.Scan(&raw); e != nil {
			return e
		}
		if e = json.Unmarshal(raw, &v); e != nil {
			return e
		}
		if v.restrictsRollback() {
			pending = append(pending, v)
		}
	}
	if e = rows.Err(); e != nil {
		return e
	}
	if e = rows.Close(); e != nil {
		return e
	}
	for _, v := range pending {
		if e = guardNodeSettings(db, v.Command.Node, v); e != nil {
			return e
		}
	}
	return nil
}

func (v settingsRecord) restrictsRollback() bool {
	return !v.Applied.Empty() || v.Floor > v.Confirmed || v.Code == "stale" || v.Code == "pending"
}

func guardNodeSettings(db persist.DB, id string, v settingsRecord) error {
	if !v.restrictsRollback() {
		return nil
	}
	if id == "" || v.Peer == "" {
		return problem(409, "请先核对节点设置和回执")
	}
	st, e := status(db, id)
	if e != nil || !st.Enrolled {
		return e
	}
	peer, e := streamPeerID(db, id)
	if e != nil {
		return e
	}
	if v.Peer == peer {
		return problem(409, "节点 "+id+" 使用面板下发的参数，旧版无法保留。请先重置节点配置并确认回执")
	}
	return nil
}
