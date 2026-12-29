package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
)

const MaxSources = 16

// ParseSources adds the locally pinned sources in configuration order. The
// legacy triple is one entry, never a fallback for a malformed new config.
// An omitted URL explicitly restricts a source to offline verification.
func ParseSources(config, endpoint, source, publicKey string) ([]*Remote, error) {
	var entries []json.RawMessage
	if config != "" && (len(config) > 64<<10 || json.Unmarshal([]byte(config), &entries) != nil || entries == nil) {
		return nil, errors.New("HOPAXIS_PLUGIN_CATALOGS 须为不超过 64 KiB 的 JSON 数组")
	}
	var sources []*Remote
	seen := make(map[string]bool)
	if endpoint != "" || source != "" || publicKey != "" {
		r, err := NewRemote(endpoint, source, publicKey)
		if err != nil {
			return nil, err
		}
		sources = append(sources, r)
		seen[source] = true
	}
	if len(entries)+len(sources) > MaxSources {
		return nil, fmt.Errorf("包含旧配置在内，最多设置 %d 个签名来源", MaxSources)
	}
	for i, entry := range entries {
		var id, key, url string
		var r *Remote
		var err error
		switch {
		case remoteObject(entry, map[string]any{"source": &id, "key": &key, "url": &url}):
			r, err = NewRemote(url, id, key)
		case remoteObject(entry, map[string]any{"source": &id, "key": &key}):
			r, err = newVerifier(id, key)
		default:
			return nil, fmt.Errorf("第 %d 个签名来源仅接受 source、key 和可选的 url，不得重复", i+1)
		}
		if err != nil {
			return nil, fmt.Errorf("第 %d 个签名来源无效：%w", i+1, err)
		}
		if seen[id] {
			return nil, fmt.Errorf("第 %d 个签名来源标识重复，请检查新旧配置", i+1)
		}
		seen[id] = true
		sources = append(sources, r)
	}
	return sources, nil
}
