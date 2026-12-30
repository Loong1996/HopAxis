package plugins

import (
	"errors"
	"regexp"
	"slices"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

var token = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)

// CheckReceipt also checks a successful plan against the node's advertised
// algorithms. An error receipt never replaces a previously verified plan.
func CheckReceipt(c spec.PluginCommand, r spec.PluginReceipt) error {
	bad := errors.New("节点插件回执与任务不符")
	if c.ID != r.ID || ValidateAction(c.Action, c.Target) != nil || IsWrite(c.Action) && !ValidApproval(c) {
		return bad
	}
	if !validBBRReceipt(c, r) {
		return bad
	}
	if r.Original != nil && (!ValidBBRBaseline(*r.Original) || r.Error != "" || c.Action == spec.PluginInfo) || r.Recovery && r.Original == nil {
		return bad
	}
	if r.Error != "" {
		if !utf8.ValidString(r.Error) || !plain(r.Error, 256) || r.Current != nil || len(r.Available) != 0 || r.OS != "" || r.Arch != "" {
			return bad
		}
		return nil
	}
	if !token.MatchString(r.OS) || !token.MatchString(r.Arch) {
		return bad
	}
	if c.Action == spec.PluginInfo {
		if r.Current != nil || len(r.Available) != 0 {
			return bad
		}
		return nil
	}
	if r.Current == nil || !token.MatchString(r.Current.Algorithm) || !token.MatchString(r.Current.Qdisc) || len(r.Available) < 1 || len(r.Available) > 64 {
		return bad
	}
	for _, a := range r.Available {
		if !token.MatchString(a) {
			return bad
		}
	}
	if c.Target != nil && !slices.Contains(r.Available, c.Target.Algorithm) {
		return bad
	}
	if IsWrite(c.Action) && (*r.Current != BBRRuntime(c.Approval.Expected, *c.Target) || r.Recovery || (r.Original != nil) != (c.Action == spec.PluginApply)) {
		return bad
	}
	return nil
}
