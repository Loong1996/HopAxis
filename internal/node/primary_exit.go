package node

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

var errExit = errors.New("未获得同族公网地址")

func exitService(v4 bool) string {
	if v4 {
		return "api.ipify.org"
	}
	return "api6.ipify.org"
}

// Every DNS answer is checked. Dial the literal while TLS authenticates the
// original service. Never use a management proxy, client cert or redirect.
func exitTransport(v4 bool) *http.Transport {
	return &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 8192, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			host := exitService(v4)
			if addr != host+":443" {
				return nil, errExit
			}
			network := "ip6"
			if v4 {
				network = "ip4"
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, network, host+".")
			if err != nil || len(ips) == 0 {
				return nil, errExit
			}
			for _, ip := range ips {
				if ip.Unmap().Is4() != v4 || !spec.PublicSelfIP(ip) {
					return nil, errExit
				}
			}
			var d net.Dialer
			return d.DialContext(ctx, "tcp", net.JoinHostPort(ips[0].Unmap().String(), "443"))
		}}
}
func readExit(ctx context.Context, v4 bool, t http.RoundTripper) string {
	c := http.Client{Timeout: 4 * time.Second, Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return errExit }}
	req, err := http.NewRequestWithContext(ctx, "GET", "https://"+exitService(v4)+"/", nil)
	if err != nil {
		return ""
	}
	resp, err := c.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength > 64 {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 65))
	if err != nil || len(raw) > 64 {
		return ""
	}
	ip, e := netip.ParseAddr(strings.TrimSpace(string(raw)))
	if e != nil || ip.Is4In6() || ip.Is4() != v4 || !spec.PublicSelfIP(ip) {
		return ""
	}
	return ip.String()
}

type exitSampler struct {
	grant  string
	next   time.Time
	result chan spec.PublicExitSample
	cancel context.CancelFunc
	sample *spec.Resources
}

func (p *exitSampler) stop() {
	if p.cancel != nil {
		p.cancel()
	}
	*p = exitSampler{}
}
func (p *exitSampler) report(sample *spec.Resources) *spec.PublicExitSample {
	p.sample = sample
	select {
	case v := <-p.result:
		p.result = nil
		p.cancel()
		p.cancel = nil
		return &v
	default:
		return nil
	}
}
func (p *exitSampler) update(ctx context.Context, features []string, now time.Time, wg *sync.WaitGroup) {
	p.schedule(ctx, features, now, wg, func(c context.Context, v4 bool) string {
		return readExit(c, v4, exitTransport(v4))
	})
}

func (p *exitSampler) schedule(ctx context.Context, features []string, now time.Time, wg *sync.WaitGroup, lookup func(context.Context, bool) string) {
	grant := ""
	for _, v := range features {
		if strings.HasPrefix(v, spec.PublicExitFeature) {
			grant = strings.TrimPrefix(v, spec.PublicExitFeature)
			break
		}
	}
	if p.grant != grant {
		sample := p.sample
		p.stop()
		p.sample = sample
		p.grant = grant
	}
	families, key, ok := strings.Cut(grant, "/")
	if !ok || key == "" || !slices.Contains([]string{"4", "6", "46"}, families) || p.result != nil || now.Before(p.next) || p.sample == nil || !slices.Contains(features, "observe-v1") {
		return
	}
	want4, want6 := strings.Contains(families, "4"), strings.Contains(families, "6")
	for _, raw := range p.sample.Public {
		ip, e := netip.ParseAddr(raw)
		if e != nil || !spec.PublicSelfIP(ip) {
			continue
		}
		if ip.Is4() {
			want4 = false
		} else {
			want6 = false
		}
	}
	if !want4 && !want6 {
		return
	}
	p.next = now.Add(2 * time.Minute)
	result := make(chan spec.PublicExitSample, 1)
	child, cancel := context.WithTimeout(ctx, 9*time.Second)
	p.cancel, p.result = cancel, result
	wg.Go(func() {
		defer cancel()
		v := spec.PublicExitSample{Grant: grant, At: now.Unix()}
		if want4 {
			v.IPv4 = lookup(child, true)
		}
		if want6 {
			v.IPv6 = lookup(child, false)
		}
		result <- v
	})
}
