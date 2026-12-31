package plugins

import (
	"crypto"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

var bbrInstance = regexp.MustCompile("^" + spec.PluginBBRHost + "(native|docker)-[a-f0-9]{32}$")
var errHostProof = errors.New("宿主机 BBR 指令的签名、身份或有效期不匹配")

// An ambiguous or malformed advertisement must not fall back to a local
// write. Empty is reserved for an ordinary, direct Node.
func BBRHost(drivers []string) string {
	var found string
	for _, v := range drivers {
		if v == spec.PluginBBRUnavailable {
			return v
		}
		if strings.HasPrefix(v, spec.PluginBBRHost) {
			if found != "" || !bbrInstance.MatchString(v) {
				return spec.PluginBBRUnavailable
			}
			found = v
		}
	}
	return found
}

func hostMessage(c spec.PluginCommand, instance string) ([]byte, error) {
	if !bbrInstance.MatchString(instance) || c.ID == "" || len(c.ID) > 80 || c.Node == "" || !c.BBRProbe || !c.IncludeBackup ||
		(c.Action != spec.PluginInspect && c.Action != spec.PluginPlan && !IsWrite(c.Action)) ||
		ValidateAction(c.Action, c.Target) != nil || IsWrite(c.Action) != (c.Approval != nil) ||
		(IsWrite(c.Action) && !ValidApproval(c)) || (!c.BBRAdvanced && AdvancedBBR(c.Target)) {
		return nil, errHostProof
	}
	c.Host = nil
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	return append([]byte("HopAxis BBR host command v1\x00"+instance+"\x00"), raw...), nil
}

// The helper checks the same public key pin as Node enrollment. An IPC
// client cannot turn its own claim of administrator approval into a write.
func SignBBRHost(c *spec.PluginCommand, instance string, key crypto.Signer) error {
	msg, err := hostMessage(*c, instance)
	if err != nil || key == nil {
		return errHostProof
	}
	pub, sig, err := identity.SignProof(key, msg)
	if err != nil {
		return errHostProof
	}
	c.Host = &spec.BBRHostProof{Instance: instance, PublicKey: pub, Signature: sig}
	return nil
}

func VerifyBBRHost(c spec.PluginCommand, node, pin, instance string, now time.Time) error {
	p := c.Host
	lifetime := 5 * time.Minute
	if IsWrite(c.Action) {
		lifetime = time.Minute
	}
	if p == nil || c.Node != node || p.Instance != instance || !now.Before(c.Expires) ||
		c.Expires.After(now.Add(lifetime+10*time.Second)) {
		return errHostProof
	}
	msg, err := hostMessage(c, instance)
	if err != nil {
		return errHostProof
	}
	if !identity.VerifyProof(pin, p.PublicKey, p.Signature, msg) {
		return errHostProof
	}
	return nil
}
