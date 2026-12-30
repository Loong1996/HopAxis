// Package nativepack supports the Linux controller-only edition. The host
// build pins every executable by digest. Catalogs and uploaded plugins have
// no way to register a binary, choose a command or change that trust root.
package nativepack

import (
	"context"
	"errors"
	"slices"
)

const (
	DNS           = "dns"
	Notifications = "notifications"
	Models        = "assistant"
	WireVersion   = "hopaxis-module.v1"
)

var IDs = []string{DNS, Notifications, Models}
var Missing = errors.New("请在应用中心安装或修复同版本的原生组件")

type Record struct {
	ID     string `json:"id"`
	File   string `json:"file"`
	Digest string `json:"sha256"`
	State  string `json:"state"`
	Source string `json:"source"`
	Size   int64  `json:"bytes,omitempty"`
}

func Known(id string) bool { return slices.Contains(IDs, id) }

type Candidate interface {
	Commit() error
	Close()
}
type PackageRequest struct {
	Revision int64  `json:"revision"`
	ID       string `json:"id"`
	Digest   string `json:"sha256"`
	Action   string `json:"action"`
}

func Prepare(ctx context.Context, r PackageRequest) (Candidate, error) {
	if !Known(r.ID) || r.Digest == "" || (r.Action != "install" && r.Action != "remove" && r.Action != "repair") {
		return nil, errors.New("原生组件操作无效")
	}
	return prepare(ctx, r)
}
