//go:build !hopaxis_lite

package assistant

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"time"
)

func (p Provider) request(req *http.Request, limit int64) ([]byte, error) {
	if p.key != "" {
		req.Header.Set("Authorization", "Bearer "+p.key)
	}
	// No environment proxy, redirect, cookie jar or automatic retry.
	transport := &http.Transport{
		DisableKeepAlives: true, MaxResponseHeaderBytes: 16384, DisableCompression: true,
	}
	if p.managed {
		transport.DialContext = modelDial
	}
	client := &http.Client{Timeout: 18 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, unavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, unavailable
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, unavailable
	}
	return b, nil
}

func SendApproved(ctx context.Context, op ModelRequest) (any, error) {
	if op.Managed {
		if n, ok := ModelEndpoint("", op.Endpoint, op.Local); !ok || n != op.Endpoint {
			return nil, unavailable
		}
	}
	p := Provider{endpoint: op.Endpoint, key: op.Key, model: op.Model, managed: op.Managed, local: op.Local}.validated()
	if p.Binding() == "" {
		return nil, unavailable
	}
	address, method, limit := p.endpoint, http.MethodPost, int64(64<<10)
	if op.Models {
		if len(op.Body) != 0 {
			return nil, unavailable
		}
		address = strings.TrimSuffix(p.endpoint, "/chat/completions") + "/models"
		method, limit = http.MethodGet, 1<<20
	}
	req, e := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(op.Body))
	if e != nil {
		return nil, unavailable
	}
	if !op.Models {
		req.Header.Set("Content-Type", "application/json")
	}
	return p.request(req, limit)
}
