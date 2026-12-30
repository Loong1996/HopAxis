package node

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/hostguard"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

type hostConsent struct {
	Version    int       `json:"version"`
	Controller string    `json:"controller_fingerprint"`
	Node       string    `json:"node"`
	Expires    time.Time `json:"expires"`
}

func (c hostConsent) valid(n *Node, now time.Time) bool {
	return c.Version == 1 && c.Node != "" && c.Node == n.o.ID && hostguard.Digest(c.Controller) && strings.EqualFold(c.Controller, strings.ReplaceAll(n.o.Fingerprint, ":", "")) && now.Before(c.Expires)
}

func privateGuard(path string, dst any) string {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return ""
	}
	dir, e := os.Lstat(filepath.Dir(path))
	if e != nil || !dir.IsDir() || dir.Mode().Perm()&0077 != 0 || !guardOwner(dir) {
		return ""
	}
	info, e := os.Lstat(path)
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || !guardOwner(info) || info.Size() > 65536 {
		return ""
	}
	f, e := os.Open(path)
	if e != nil {
		return ""
	}
	defer f.Close()
	actual, e := f.Stat()
	if e != nil || !os.SameFile(info, actual) || actual.Mode().Perm()&0077 != 0 || !guardOwner(actual) {
		return ""
	}
	b, e := io.ReadAll(io.LimitReader(f, 65537))
	if e != nil || len(b) > 65536 {
		return ""
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil || d.Decode(&struct{}{}) != io.EOF {
		return ""
	}
	return identity.Hash(string(b))
}
