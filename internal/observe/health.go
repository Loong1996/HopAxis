package observe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/sys/unix"
)

type healthRun struct {
	authority  HealthAuthority
	task       spec.HealthTask
	local      spec.HealthManifest
	node       string
	assignment spec.Assignment
	blocked    []string
	progress   func(spec.HealthResult)
}
type healthMethod func(context.Context, healthRun) spec.HealthResult

// Each separate scope must register its own authorizer. No fallback to
// an arbitrary endpoint or to the older administrator tool interface.
var healthMethods = map[string]healthMethod{"service": runServiceHealth}

func RunHealth(ctx context.Context, task spec.HealthTask, local spec.HealthManifest, node string, applied spec.Assignment, blocked []string, progress func(spec.HealthResult), guards ...HealthAuthority) spec.HealthResult {
	denied := spec.HealthResult{ID: task.ID, State: "unavailable", Code: "authorization"}
	method := healthMethods[task.Scope]
	if method == nil || task.Managed != "" && task.Scope != "service" || task.CompareDNS && task.Scope != "public" || task.ID == "" || len(task.ID) > 128 || task.TimeoutMS < 100 || task.TimeoutMS > 90000 || task.Expires < time.Now().Unix() || task.Expires > time.Now().Unix()+180 || len(task.Protected) > 16384 {
		return denied
	}
	if task.Scope != "rule" && (local.State != "ready" || local.Policy.Validate() != nil || task.Policy != local.Fingerprint()) {
		return denied
	}
	ttl := min(time.Until(time.Unix(task.Expires, 0)), time.Duration(task.TimeoutMS)*time.Millisecond)
	if ttl <= 0 || ctx.Err() != nil {
		return denied
	}
	child, cancel := context.WithTimeout(ctx, ttl)
	defer cancel()
	var authority HealthAuthority
	if len(guards) == 1 {
		authority = guards[0]
	}
	result := method(child, healthRun{authority, task, local, node, applied, slices.Clone(blocked), progress})
	result.ID = task.ID
	return result
}
func healthUnavailable(code string) spec.HealthResult {
	return spec.HealthResult{State: "unavailable", Code: code}
}
func healthFailure(code string) spec.HealthResult {
	return spec.HealthResult{State: "failed", Code: code}
}
func healthLocal(ip string) bool {
	value, err := netip.ParseAddr(ip)
	if err != nil {
		return true
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return true
	}
	for _, a := range addrs {
		if p, e := netip.ParsePrefix(a.String()); e == nil && p.Addr().Unmap() == value.Unmap() {
			return true
		}
	}
	return false
}
func healthDenied(task spec.HealthTask, host string) bool {
	return !spec.HealthIP(host) || slices.Contains(task.Protected, host) || healthLocal(host)
}
func healthNetworkError(ctx context.Context, err error) spec.HealthResult {
	var verify *tls.CertificateVerificationError
	var host x509.HostnameError
	var unknown x509.UnknownAuthorityError
	var network net.Error
	switch {
	case errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled):
		return healthUnavailable("cancelled")
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.As(err, &network) && network.Timeout():
		return healthFailure("timeout")
	case errors.As(err, &verify) || errors.As(err, &host) || errors.As(err, &unknown):
		return healthFailure("certificate")
	case errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES):
		return healthUnavailable("permission")
	case errors.Is(err, unix.EAFNOSUPPORT) || errors.Is(err, unix.EPROTONOSUPPORT) || errors.Is(err, unix.EADDRNOTAVAIL):
		return healthUnavailable("family")
	case errors.Is(err, unix.ECONNREFUSED):
		return healthFailure("refused")
	default:
		return healthFailure("network")
	}
}
func runServiceHealth(ctx context.Context, run healthRun) spec.HealthResult {
	return serviceHealthRequest(ctx, run, (&net.Dialer{}).DialContext, nil)
}
func serviceHealthRequest(ctx context.Context, run healthRun, dial healthDial, roots *x509.CertPool) spec.HealthResult {
	task, e := run.task, run.task.Endpoint
	if task.Iperf != nil || task.Binding != nil || task.Family != 0 || task.TimeoutMS > 10000 || e.Validate() != nil || !run.local.Policy.PermitsService(task.Managed, e) || healthDenied(task, e.Host()) {
		return healthUnavailable("authorization")
	}
	if task.Managed != "" {
		a := run.assignment
		if a.Generation <= 0 || a.Operation == "" || !slices.ContainsFunc(a.Listeners, func(l spec.Listener) bool {
			return !slices.Contains(run.blocked, l.ID) && l.ManagedSite(run.node, task.Managed, e)
		}) {
			return healthUnavailable("authorization")
		}
	}
	if e.Kind == "http" || e.Kind == "https" {
		u, _ := url.Parse(e.Target)
		if spec.SelfHostProtected(task.Protected, u.Hostname()) || task.Expected < 100 || task.Expected > 599 {
			return healthUnavailable("authorization")
		}
	} else if task.Expected != 0 {
		return healthUnavailable("authorization")
	}
	return healthMeasure(ctx, e, task.Expected, dial, roots)
}

type healthDial func(context.Context, string, string) (net.Conn, error)

// No cookies, proxy, credentials or redirects. The HTTP Host header and
// certificate identity come from the approved URL. Dial only the literal
// approved address, independent of DNS changes and the host proxy settings.
func healthMeasure(ctx context.Context, e spec.HealthEndpoint, expected int, dial healthDial, roots *x509.CertPool) (out spec.HealthResult) {
	start := time.Now()
	defer func() { out.LatencyMS = time.Since(start).Milliseconds() }()
	out.State, out.Code = "ok", "reachable"
	switch e.Kind {
	case "tcping":
		conn, err := dial(ctx, "tcp", e.Target)
		if err != nil {
			return healthNetworkError(ctx, err)
		}
		conn.Close()
	case "ping":
		if err := ping(ctx, e.Target); err != nil {
			return healthNetworkError(ctx, err)
		}
	case "http", "https":
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, e.Target, nil)
		if err != nil {
			return healthUnavailable("authorization")
		}
		req.Header.Set("User-Agent", "HopAxis-Health/1")
		host := req.URL.Hostname()
		transport := &http.Transport{
			DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10,
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host, RootCAs: roots},
			DialContext: func(ctx context.Context, network, authority string) (net.Conn, error) {
				h, port, err := net.SplitHostPort(authority)
				if err != nil || h != host {
					return nil, spec.ErrHealthPermit
				}
				return dial(ctx, "tcp", net.JoinHostPort(e.Address, port))
			},
		}
		defer transport.CloseIdleConnections()
		// RoundTrip is deliberately used without Client.Do, which could
		// follow a redirect or apply ambient cookie policies.
		resp, err := transport.RoundTrip(req)
		if err != nil {
			return healthNetworkError(ctx, err)
		}
		resp.Body.Close()
		out.HTTP = resp.StatusCode
		if resp.StatusCode != expected {
			out.State, out.Code = "failed", "status"
		}
	default:
		return healthUnavailable("unsupported")
	}
	return out
}

func HealthTools(m *spec.HealthManifest) {
	if len(m.Policy.Iperf) > 0 {
		m.Iperf = healthIperfBinary() != ""
	}
	if len(m.Policy.Stations) > 0 {
		m.Trace = traceBinary("traceroute") != ""
		m.MTR = traceBinary("mtr") != ""
	}
}
