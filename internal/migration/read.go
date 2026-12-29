package migration

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// v0.12.0 persisted these fields in legacy/realmctl/internal/model.State.
// Explicitly ignore secrets, history and display-only fields. New unknown
// capabilities must stop migration until their semantics are understood.
type legacyState struct {
	Version         int                     `json:"version"`
	Settings        legacySettings          `json:"settings"`
	LocalName       string                  `json:"local_name"`
	Rules           []legacyRule            `json:"rules"`
	Allows          []legacyAllow           `json:"allows"`
	Targets         map[string]legacyTarget `json:"targets"`
	Traffic         *legacyTraffic          `json:"traffic_policy"`
	Receipts        []json.RawMessage       `json:"api_receipts"`
	Operators       []json.RawMessage       `json:"operators"`
	Servers         []json.RawMessage       `json:"servers"`
	Controllers     []json.RawMessage       `json:"controllers"`
	Callbacks       []json.RawMessage       `json:"callbacks"`
	History, Events json.RawMessage
	LastResolve     json.RawMessage `json:"last_resolve"`
}

type legacySettings struct {
	EntryHost      string          `json:"entry_host"`
	DNSInterval    int             `json:"dns_interval_sec"`
	Nameservers    []string        `json:"nameservers"`
	NameserversSet bool            `json:"nameservers_set"`
	TCPTimeout     int             `json:"tcp_timeout"`
	UDPTimeout     int             `json:"udp_timeout"`
	Firewall       string          `json:"firewall"`
	Metering       bool            `json:"metering"`
	PanelCert      json.RawMessage `json:"panel_cert"`
	PanelKey       json.RawMessage `json:"panel_key"`
	PanelName      json.RawMessage `json:"panel_tls_name"`
	ReloadMode     json.RawMessage `json:"reload_mode"`
	PanelHTTPS     json.RawMessage `json:"panel_https"`
	PeerListen     string          `json:"peer_listen"`
	APIListen      string          `json:"api_listen"`
	RealmBin       json.RawMessage `json:"realm_bin"`
	LogLevel       json.RawMessage `json:"log_level"`
	Token, Monitor json.RawMessage
}

type legacyTarget struct {
	EntryHost string `json:"entry_host"`
	Name      string `json:"name"`
}

type legacyTraffic struct {
	Interfaces     []string          `json:"interfaces"`
	ExcludeVirtual bool              `json:"exclude_virtual"`
	Backend        string            `json:"backend"`
	Quotas         []json.RawMessage `json:"quotas"`
}

type legacyRule struct {
	ID, Name, Policy  string
	Enabled, TCP, UDP bool
	SourceIDs         []string `json:"source_ids"`
	ListenAddr        string   `json:"listen_addr"`
	ListenPort        int      `json:"listen_port"`
	RemoteHost        string   `json:"remote_host"`
	RemotePort        int      `json:"remote_port"`
	Remark, Created   json.RawMessage
}

type legacyAllow struct {
	ID, Kind, Value           string
	Scoped, Enabled           bool
	Remark, Resolved, Created json.RawMessage
	ResolvedAt                json.RawMessage `json:"resolved_at"`
	ResolveError              json.RawMessage `json:"resolve_error"`
}

const maxBytes = 64 << 20

// All inputs must be bounded, plain files inside the read-only source
// directory. Refuse symbolic links even when they resolve inside the backup.
func readInput(base *os.Root, name string, out any) error {
	info, err := base.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxBytes {
		return fmt.Errorf("%s 应为非空且不超过 64 MiB 的普通文件", name)
	}
	f, err := base.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return fmt.Errorf("读取 %s 时文件已改变，请使用一致性备份", name)
	}
	input, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(input)) != info.Size() {
		return fmt.Errorf("读取 %s 失败或文件已改变，请使用一致性备份", name)
	}
	// Do not print decoding errors verbatim. Their text may include secrets.
	d := json.NewDecoder(bytes.NewReader(input))
	d.DisallowUnknownFields()
	if !utf8.Valid(input) || !json.Valid(input) || d.Decode(out) != nil {
		return fmt.Errorf("%s 格式无效，或包含未知字段，请核对 v0.12.0 备份", name)
	}
	return nil
}

func readOptional(base *os.Root, name string, out any, version *int) error {
	if err := readInput(base, name, out); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if *version != 1 {
		return fmt.Errorf("%s 不是已知的版本 1 格式", name)
	}
	return nil
}

func checkOwnership(base *os.Root, st legacyState) error {
	var blockers []error
	if len(st.Controllers)+len(st.Callbacks)+len(st.Servers) > 0 {
		blockers = append(blockers, errors.New("存在跨机配对，请核对每台节点的原始规则、归属和管理授权"))
	}
	if len(st.Operators)+len(st.Receipts) > 0 {
		blockers = append(blockers, errors.New("存在操作员授权或应用回执，请先核对权限与待处理操作"))
	}
	var apps struct {
		Version                                            int
		Apps, Operations, Authorizations, Tokens, Observed map[string]json.RawMessage
		Deliveries                                         []json.RawMessage
	}
	if err := readOptional(base, "integrations.json", &apps, &apps.Version); err != nil {
		blockers = append(blockers, err)
	} else if len(apps.Apps)+len(apps.Operations)+len(apps.Authorizations)+len(apps.Tokens)+len(apps.Deliveries) > 0 {
		blockers = append(blockers, errors.New("应用授权或操作记录需单独核对，不能将应用线路转为无归属线路"))
	}
	if dir, err := base.Lstat("workflows"); err == nil {
		if !dir.IsDir() {
			return errors.New("workflows 不是普通目录")
		}
		var work struct {
			Version                                  int
			Integrity                                string
			Epoch                                    uint64
			Profiles, Owners, Paths, Points, Applied map[string]json.RawMessage
			PanelChecks                              json.RawMessage `json:"panel_checks"`
		}
		if err = readOptional(base, "workflows/catalog.json", &work, &work.Version); err != nil {
			blockers = append(blockers, err)
		} else if len(work.Profiles)+len(work.Owners)+len(work.Paths)+len(work.Applied) > 0 {
			blockers = append(blockers, errors.New("存在服务配置、应用归属、跨机线路或待核对的操作，请先人工迁移资源及授权"))
		}
		items, err := fs.ReadDir(base.FS(), "workflows")
		if err != nil {
			return err
		}
		for _, item := range items {
			switch item.Name() {
			case "catalog.json", "limits.json", "health.json":
				continue
			}
			if strings.HasSuffix(item.Name(), ".json") {
				blockers = append(blockers, errors.New("存在跨机变更日志，请核对旧作业的执行结果"))
				break
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return errors.Join(blockers...)
}

// Never truncate or replace an existing file, including a symlink. Walking
// the parent directory identities also handles case-insensitive filesystems.
func writeOutput(dataDir, path string, body []byte) error {
	src, err := os.Stat(dataDir)
	if err != nil {
		return err
	}
	dir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	for parent := dir; ; parent = filepath.Dir(parent) {
		info, err := os.Stat(parent)
		if err != nil {
			return err
		}
		if os.SameFile(src, info) {
			return errors.New("输出文件必须在原数据目录之外")
		}
		if parent == filepath.Dir(parent) {
			break
		}
	}
	f, err := os.OpenFile(filepath.Join(dir, filepath.Base(path)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(body); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}
