package spec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
)

const EntryGateFeature = "entry-admission-v1"

// Stop closes current flows too. Quota affects new sessions only.
// The two causes are independent, even for the same listener.
type EntryGate struct {
	Stop  []string `json:"stop,omitempty"`
	Quota []string `json:"quota,omitempty"`
}

func (g EntryGate) Digest() string {
	if len(g.Stop)+len(g.Quota) == 0 {
		return ""
	}
	raw, _ := json.Marshal(g)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:16])
}
func (g EntryGate) Validate() error {
	for _, ids := range [][]string{g.Stop, g.Quota} {
		if len(ids) > 65536 || !slices.IsSorted(ids) {
			return errors.New("入口限制范围异常")
		}
		for i, id := range ids {
			if len(id) != 24 || i > 0 && ids[i-1] == id {
				return errors.New("入口限制记录异常")
			}
			if _, e := hex.DecodeString(id); e != nil {
				return errors.New("入口标识错误")
			}
		}
	}
	return nil
}

// EntryVisibility is private console state. Applied keeps the last
// acknowledged blocks visible during a pending resume.
type EntryVisibility struct {
	Groups  []string `json:"groups,omitempty"`
	Entries []string `json:"entries,omitempty"`
	Exits   []string `json:"exits,omitempty"`
	Applied []string `json:"applied,omitempty"`
}
