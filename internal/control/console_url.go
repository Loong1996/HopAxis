package control

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Network settings use a public HTTPS name. Consumers also check every
// resolved address at connection time, even when a name later changes.
func publicSettingsURL(raw string) error {
	u, e := url.Parse(raw)
	err := problem(422, "请使用公开的 HTTPS 域名，不含账号、参数或片段")
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || strings.ContainsAny(raw, "#\\\t \r\n") {
		return err
	}
	if _, e = spec.SelfDomain(u.Hostname()); e != nil {
		return err
	}
	if port := u.Port(); port != "" {
		if n, e := strconv.ParseUint(port, 10, 16); e != nil || n == 0 {
			return err
		}
	}
	return nil
}
