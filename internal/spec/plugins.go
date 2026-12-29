package spec

import "time"

const (
	PluginFeature  = "plugins-v1"
	PluginInfo     = "node.info"
	PluginInspect  = "bbr.inspect"
	PluginPlan     = "bbr.plan"
	PluginApply    = "bbr.apply"
	PluginRestore  = "bbr.restore"
	PluginBBRWrite = "bbr-write-v1"
)

// The wire format has no extension payload, executable, path or URL.
type BBRParameters struct {
	Algorithm string `json:"algorithm"`
	Qdisc     string `json:"qdisc"`
}

// Only the controller sets this after consuming a session-bound confirmation.
type BBRApproval struct {
	Expected  BBRParameters `json:"expected"`
	Digest    string        `json:"digest"`
	Confirmed bool          `json:"confirmed"`
}

type PluginCommand struct {
	ID            string         `json:"id"`
	Node          string         `json:"node"`
	Action        string         `json:"action"`
	Target        *BBRParameters `json:"target,omitempty"`
	Expires       time.Time      `json:"expires"`
	Approval      *BBRApproval   `json:"approval,omitempty"`
	IncludeBackup bool           `json:"include_backup,omitempty"`
}

type PluginReceipt struct {
	ID        string         `json:"id"`
	OS        string         `json:"os,omitempty"`
	Arch      string         `json:"arch,omitempty"`
	Current   *BBRParameters `json:"current,omitempty"`
	Available []string       `json:"available,omitempty"`
	Original  *BBRParameters `json:"original,omitempty"`
	Recovery  bool           `json:"recovery,omitempty"`
	Error     string         `json:"error,omitempty"`
}

type PluginReply struct {
	Ack     string         `json:"ack,omitempty"`
	Command *PluginCommand `json:"command,omitempty"`
}
