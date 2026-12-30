package spec

import "time"

const (
	PluginFeature        = "plugins-v1"
	PluginInfo           = "node.info"
	PluginInspect        = "bbr.inspect"
	PluginPlan           = "bbr.plan"
	PluginApply          = "bbr.apply"
	PluginRestore        = "bbr.restore"
	PluginBBRWrite       = "bbr-write-v1"
	PluginBBRFeature     = "bbr-tuning-v1"
	PluginBBRAdvanced    = "bbr-tuning-v2"
	PluginBBRHost        = "bbr-host-v1-"
	PluginBBRUnavailable = "bbr-no-host-v1"
	PluginBBRAuto        = "bbr-kernel-request-v1"
)

// The wire format has no extension payload, executable, path or URL.
type BBRParameters struct {
	Algorithm string `json:"algorithm"`
	Qdisc     string `json:"qdisc"`
	// Empty strings leave optional parameters untouched. "0" is explicit.
	TCPRmem            string `json:"tcp_rmem,omitempty"`
	TCPWmem            string `json:"tcp_wmem,omitempty"`
	TCPMTUProbing      string `json:"tcp_mtu_probing,omitempty"`
	TCPFastOpen        string `json:"tcp_fastopen,omitempty"`
	TCPKeepaliveTime   string `json:"tcp_keepalive_time,omitempty"`
	TCPKeepaliveIntvl  string `json:"tcp_keepalive_intvl,omitempty"`
	TCPKeepaliveProbes string `json:"tcp_keepalive_probes,omitempty"`
	TCPSlowStart       string `json:"tcp_slow_start_after_idle,omitempty"`
	// On a restore target, Persist means undo the owned startup file.
	Persist bool `json:"persist,omitempty"`
}

// BBRStatus contains only the validated settings of a file owned by this
// node. Other sysctl files, paths and their contents stay local.
type BBRStatus struct {
	State      string         `json:"state"`
	ConfigHash string         `json:"config_hash,omitempty"`
	Stored     *BBRParameters `json:"stored,omitempty"`
	Conflicts  []string       `json:"conflicts,omitempty"`
}

// Only the controller sets this after consuming a session-bound confirmation.
type BBRApproval struct {
	KernelRequest bool          `json:"kernel_request,omitempty"`
	Expected      BBRParameters `json:"expected"`
	Digest        string        `json:"digest"`
	Confirmed     bool          `json:"confirmed"`
	ConfigHash    string        `json:"config_hash,omitempty"`
}

// BBRHostProof is present only on an authenticated command addressed to the
// exact local helper advertised by the Node. It never carries a private key.
type BBRHostProof struct {
	Instance  string `json:"instance"`
	PublicKey []byte `json:"public_key"`
	Signature []byte `json:"signature"`
}

type PluginCommand struct {
	Host          *BBRHostProof  `json:"bbr_host,omitempty"`
	ID            string         `json:"id"`
	Node          string         `json:"node"`
	Action        string         `json:"action"`
	Target        *BBRParameters `json:"target,omitempty"`
	Expires       time.Time      `json:"expires"`
	Approval      *BBRApproval   `json:"approval,omitempty"`
	IncludeBackup bool           `json:"include_backup,omitempty"`
	BBRAdvanced   bool           `json:"bbr_advanced,omitempty"`
	BBRProbe      bool           `json:"bbr_probe,omitempty"`
}

type PluginReceipt struct {
	ID        string         `json:"id"`
	OS        string         `json:"os,omitempty"`
	Arch      string         `json:"arch,omitempty"`
	Current   *BBRParameters `json:"current,omitempty"`
	Available []string       `json:"available,omitempty"`
	Original  *BBRParameters `json:"original,omitempty"`
	Recovery  bool           `json:"recovery,omitempty"`
	BBR       *BBRStatus     `json:"bbr,omitempty"`
	Error     string         `json:"error,omitempty"`
}

type PluginReply struct {
	Ack     string         `json:"ack,omitempty"`
	Command *PluginCommand `json:"command,omitempty"`
}
