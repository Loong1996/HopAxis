package node

import (
	"os"
	"runtime"
	"slices"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/hostguard"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type sourcePermit struct {
	hostConsent
	Entries []struct {
		Service  string `json:"service"`
		Bind     string `json:"bind"`
		Port     int    `json:"port"`
		Protocol string `json:"protocol"`
		Target   string `json:"target"`
	} `json:"entries"`
}

func (n *Node) permittedSources(now time.Time) ([]spec.Listener, string, time.Time) {
	var v sourcePermit
	path := os.Getenv("HOPAXIS_CONNTRACK_FILE")
	if path == "" {
		return nil, "", time.Time{}
	}
	digest := privateGuard(path, &v)
	if digest == "" || !v.valid(n, now) || len(v.Entries) == 0 || len(v.Entries) > 128 {
		return nil, "", time.Time{}
	}
	var entries []spec.Listener
	for _, l := range n.applied.Listeners {
		if l.NodeID != n.o.ID || l.Role != "entry" || l.Driver != "iptables" && l.Driver != "nftables" {
			continue
		}
		for _, a := range v.Entries {
			if a.Service != "" && l.ServiceID == a.Service && l.Bind == a.Bind && l.Port == a.Port && l.Protocol == a.Protocol && l.Target == a.Target {
				entries = append(entries, l)
				break
			}
		}
	}
	if len(entries) == 0 {
		return nil, "", time.Time{}
	}
	return entries, digest + "/" + strconv.FormatInt(n.applied.Generation, 10), v.Expires
}

func (n *Node) sourceReport(r *spec.Report) {
	if len(r.Status.Drivers) >= spec.MaxNodeCapabilities {
		return
	}
	r.Status.Drivers = append(r.Status.Drivers, spec.SourceFeature)
	var entries []spec.Listener
	var grant string
	var expires time.Time
	if !n.settings.Active.NoSources && !n.settings.Active.NoKernelSources && runtime.GOOS == "linux" && n.negotiated(spec.ExtendedCapabilities) && len(r.Status.Drivers) < spec.MaxNodeCapabilities && r.Status.Error == "" {
		entries, grant, expires = n.permittedSources(time.Now())
		if grant != "" {
			r.Status.Drivers = append(r.Status.Drivers, hostguard.Conntrack)
		}
	}
	if !n.negotiated(hostguard.Conntrack) {
		grant = ""
	}
	n.driver.KernelSources(entries, grant, expires)
	r.Sources = n.driver.SourceReport()
}

func (n *Node) sourceReply(reply spec.Reply) {
	if n.settings.Active.NoSources {
		reply.Sources = nil
	}
	n.driver.SetSourcePolicy(reply.Sources)
	if n.settings.Active.NoSources || n.settings.Active.NoKernelSources || !slices.Contains(reply.Features, hostguard.Conntrack) {
		n.driver.KernelSources(nil, "", time.Time{})
	}
}
