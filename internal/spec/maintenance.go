package spec

import (
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// LifecycleFeature permits scoped direct-origin proofs, cleanup, and target rollback.
const LifecycleFeature = "lifecycle-v1"

// UpdateStateFeature exposes local version metadata only. Locations, package
// URLs and verification material remain local.
const UpdateStateFeature = "update-state-v1"

type UpdateState struct {
	Previous string `json:"previous,omitempty"`
	Busy     bool   `json:"busy,omitempty"`
}

type Maintenance struct {
	NoOrigin   bool      `json:"no_origin,omitempty"`
	Accelerate bool      `json:"accelerate,omitempty"`
	Recipient  string    `json:"recipient,omitempty"`
	ID         string    `json:"id"`
	Node       string    `json:"node"`
	Action     string    `json:"action"`
	Version    string    `json:"version,omitempty"`
	Proxy      string    `json:"proxy,omitempty"`
	Created    time.Time `json:"created"`
	Expires    time.Time `json:"expires"`
}
type MaintenanceReceipt struct {
	Cleaned   bool   `json:"cleaned,omitempty"`
	ID        string `json:"id"`
	Error     string `json:"error,omitempty"`
	Version   string `json:"version,omitempty"`
	ProxyMode string `json:"proxy_mode,omitempty"`
}

var versionFormat = regexp.MustCompile(`^v2\.[0-9]{1,4}\.[0-9]{1,4}$`)

func ValidVersion(version string) bool { return versionFormat.MatchString(version) }
func ProxyAddress(raw string) (*url.URL, error) {
	if raw == "direct" || raw == "" || raw == "system" {
		return nil, nil
	}
	u, e := url.Parse(raw)
	if e != nil || len(raw) > 2048 || strings.ContainsAny(raw, "\r\n") || u.Hostname() == "" || u.Port() == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("请输入包含端口的管理代理地址")
	}
	if port, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || port == 0 {
		return nil, errors.New("管理代理端口必须为 1 至 65535")
	}
	switch u.Scheme {
	case "https", "http", "socks5", "socks5h":
		return u, nil
	}
	return nil, errors.New("管理代理支持 HTTP、HTTPS、SOCKS5 和 SOCKS5H")
}
