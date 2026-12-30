package dnsupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// libdns' Cloudflare Address drops the provider ID and comment. Set reconciliation
// needs both so it can refuse adoption and delete only a verified record by ID.
type cfRecord struct {
	ID      string `json:"id,omitempty"`
	Name    string `json:"name"`
	Type    string `json:"type,omitempty"`
	Content string `json:"content,omitempty"`
	Comment string `json:"comment,omitempty"`
	TTL     int    `json:"ttl,omitempty"`
	Proxied bool   `json:"proxied"`
}

var cfID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func cfRequest(ctx context.Context, client *http.Client, token, method, path string, body *cfRecord, list *[]cfRecord) error {
	var data []byte
	if body != nil {
		data, _ = json.Marshal(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api.cloudflare.com/client/v4/zones"+path, bytes.NewReader(data))
	if err != nil {
		return errors.New("Cloudflare 请求无效")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("Cloudflare 连接失败")
	}
	defer resp.Body.Close()
	var out struct {
		Success bool            `json:"success"`
		Result  json.RawMessage `json:"result"`
		Info    struct {
			Total *int `json:"total_count"`
		} `json:"result_info"`
	}
	if resp.StatusCode/100 != 2 || json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&out) != nil || !out.Success {
		return errors.New("Cloudflare 请求失败，请检查区域、权限或记录冲突")
	}
	if list != nil && (json.Unmarshal(out.Result, list) != nil || *list == nil || out.Info.Total == nil || *out.Info.Total != len(*list)) {
		return errors.New("Cloudflare 返回的列表不完整，已停止同步")
	}
	return nil
}

func syncCloudflare(ctx context.Context, client *http.Client, c Credential, r Rule, family string, ips []netip.Addr) error {
	return reconcileCloudflare(ctx, client, c, r, family, ips, nil)
}

func reconcileCloudflare(ctx context.Context, client *http.Client, c Credential, r Rule, family string, ips []netip.Addr, clear *clearGuard) error {
	if (len(ips) == 0) != (clear != nil) || !r.ManagedSet() || r.ID == "" || !slices.Contains(r.Families(), family) {
		return errors.New("缺少非空的已授权 Cloudflare 记录集")
	}
	var zones []cfRecord
	if err := cfRequest(ctx, client, c.Secret, "GET", "?name="+url.QueryEscape(r.Zone), nil, &zones); err != nil {
		return err
	}
	if len(zones) != 1 || !strings.EqualFold(zones[0].Name, r.Zone) || !cfID.MatchString(zones[0].ID) {
		return errors.New("无法唯一确定 Cloudflare 区域")
	}
	path := "/" + zones[0].ID + "/dns_records"
	owner := "hopaxis:" + r.ID + ":"
	ttls := map[netip.Addr]int{}
	load := func() (map[netip.Addr]string, error) {
		var rows []cfRecord
		if err := cfRequest(ctx, client, c.Secret, "GET", path+"?per_page=100&name="+url.QueryEscape(r.FQDN()), nil, &rows); err != nil {
			return nil, err
		}
		records := map[netip.Addr]string{}
		confirmed := map[netip.Addr]bool{}
		seen := map[string]bool{}
		for _, v := range rows {
			if !strings.EqualFold(v.Name, r.FQDN()) || v.Type == "CNAME" || seen[v.ID] {
				return nil, errors.New("同名 CNAME 或 Cloudflare 记录冲突")
			}
			seen[v.ID] = true
			if v.Type != family && (clear == nil || v.Type != clear.family) {
				continue
			}
			ip, err := netip.ParseAddr(v.Content)
			if err != nil || !Public(ip, v.Type) || !cfID.MatchString(v.ID) || records[ip] != "" || confirmed[ip] || v.Proxied || v.Comment != owner+ip.String() {
				return nil, errors.New("同名同类型存在未授权、已修改、重复或代理记录，拒绝接管")
			}
			if clear != nil {
				// Recheck both sets in the same response immediately before each
				// delete. A retry may encounter a subset of the known old records.
				if v.Type == clear.family {
					if !slices.Contains(clear.active, ip) {
						return nil, errors.New("活动地址已变更，停止清理")
					}
					confirmed[ip] = true
					continue
				}
				if !slices.Contains(clear.expected, ip) {
					return nil, errors.New("缺失地址族的原值已变更，停止清理")
				}
			}
			records[ip] = v.ID
			ttls[ip] = v.TTL
		}
		if clear != nil && len(confirmed) != len(clear.active) {
			return nil, errors.New("活动地址未全部确认，停止清理")
		}
		return records, nil
	}
	before, err := load()
	if err != nil {
		return err
	}
	changed := false
	for _, ip := range ips {
		method, target := "POST", path
		if id := before[ip]; id != "" {
			if r.TTL == 0 || ttls[ip] == r.TTL {
				continue
			}
			current, e := load()
			if e != nil {
				return e
			}
			if current[ip] != id {
				return errOwnership
			}
			method, target = "PATCH", path+"/"+id
		}
		row := cfRecord{Name: r.FQDN(), Type: family, Content: ip.String(), Comment: owner + ip.String(), TTL: r.ttl()}
		if err := cfRequest(ctx, client, c.Secret, method, target, &row, nil); err != nil {
			return err
		}
		changed = true
	}
	// Add first. Re-read even after a successful create. No removal is
	// allowed if an intended address is missing or ownership has changed.
	check := func() (map[netip.Addr]string, error) {
		after, err := load()
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			if after[ip] == "" || (r.TTL != 0 && ttls[ip] != r.TTL) {
				return nil, errors.New("Cloudflare 新地址尚未生效，保留旧记录")
			}
		}
		return after, nil
	}
	for ip, id := range before {
		if slices.Contains(ips, ip) {
			continue
		}
		after, err := check()
		if err != nil {
			return err
		}
		if after[ip] != id {
			return errors.New("Cloudflare 记录归属发生变化，停止移除")
		}
		if err := cfRequest(ctx, client, c.Secret, "DELETE", path+"/"+id, nil, nil); err != nil {
			return err
		}
		changed = true
	}
	if changed {
		after, err := check()
		if err != nil {
			return err
		}
		if len(after) != len(ips) {
			return errors.New("Cloudflare 记录集仍有差异，将重试")
		}
	}
	return nil
}
