//go:build !hopaxis_lite

package dnsupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// Cloud providers expose either one object per address, or one object for
// the entire RRset. Only records bearing this rule's content-bound marker
// may be changed or deleted. Never silently adopt a customer's record.
type addressRow struct {
	id, kind, line, lineID, mark string
	values                       []string
	ttl                          int
	disabled                     bool
}
type cloudSet struct {
	ctx    context.Context
	client *http.Client
	c      Credential
	r      Rule
	zoneID string
}

var errCloud = errors.New("云 DNS 请求失败，请检查凭据、区域、线路与配额")
var errInventory = errors.New("云 DNS 记录列表不完整、包含冲突或无法核实归属，停止写入")
var errVerify = errors.New("云 DNS 尚未确认全部变更，将在下次同步复核")
var errOwnership = errors.New("专用记录存在非本任务的值、手工改动或已暂停，拒绝接管")

func (r Rule) ttl() int {
	if r.TTL == 0 {
		return 300
	}
	return r.TTL
}
func (a cloudSet) line() string {
	if a.r.Line != "" {
		return a.r.Line
	}
	switch a.c.Provider {
	case "dnspod":
		return "默认"
	case "huaweicloud":
		return "default_view"
	}
	return "default"
}
func (a cloudSet) matchLine(r addressRow) bool {
	if a.r.LineID != "" {
		return a.r.LineID == r.lineID
	}
	return r.line == a.line() || (a.r.Line == "" && r.line == "" && r.lineID == "") || (a.c.Provider == "dnspod" && a.r.Line == "" && r.lineID == "0")
}
func (a cloudSet) marker(family string, ips []netip.Addr) string {
	v := slices.Clone(ips)
	slices.SortFunc(v, netip.Addr.Compare)
	input := []string{a.r.ID, a.r.FQDN(), family, a.c.Provider, a.line(), a.r.LineID}
	for _, ip := range v {
		input = append(input, ip.String())
	}
	hash := sha256.Sum256([]byte(strings.Join(input, "\x00")))
	return "hopaxis" + hex.EncodeToString(hash[:12])
}

type cloudRecords struct {
	ips   map[netip.Addr]addressRow
	other map[netip.Addr]bool
}

func (a *cloudSet) read(family string, clear *clearGuard) (cloudRecords, error) {
	out := cloudRecords{ips: map[netip.Addr]addressRow{}, other: map[netip.Addr]bool{}}
	var records []addressRow
	var err error
	switch a.c.Provider {
	case "alidns":
		records, err = a.aliList()
	case "dnspod":
		records, err = a.tencentList()
	case "huaweicloud":
		records, err = a.huaweiList()
	default:
		return out, errCloud
	}
	if err != nil {
		return out, err
	}
	seen := map[string]bool{}
	set := map[string]bool{}
	for _, row := range records {
		if row.kind == "CNAME" {
			return out, errInventory
		}
		if !a.matchLine(row) || row.kind != family && (clear == nil || row.kind != clear.family) {
			continue
		}
		if !cfID.MatchString(row.id) || seen[row.id] || len(row.values) == 0 || row.disabled || a.c.Provider == "huaweicloud" && set[row.kind] {
			return out, errInventory
		}
		seen[row.id], set[row.kind] = true, true
		var ips []netip.Addr
		for _, v := range row.values {
			ip, e := netip.ParseAddr(v)
			if e != nil || !Public(ip, row.kind) || ip.Is4In6() || out.ips[ip].id != "" || out.other[ip] {
				return out, errInventory
			}
			ips = append(ips, ip)
			if row.kind == family {
				if clear != nil && !slices.Contains(clear.expected, ip) {
					return out, errOwnership
				}
				out.ips[ip] = row
			} else {
				if !slices.Contains(clear.active, ip) {
					return out, errOwnership
				}
				out.other[ip] = true
			}
		}
		if row.mark != a.marker(row.kind, ips) {
			return out, errOwnership
		}
	}
	if clear != nil && len(out.other) != len(clear.active) {
		return out, errVerify
	}
	return out, nil
}

func syncCloudSet(ctx context.Context, client *http.Client, c Credential, r Rule, family string, ips []netip.Addr, clear *clearGuard) error {
	if r.ID == "" || (len(ips) == 0) != (clear != nil) {
		return errInventory
	}
	a := &cloudSet{ctx: ctx, client: client, c: c, r: r, zoneID: c.ZoneID}
	before, e := a.read(family, clear)
	if e != nil {
		return e
	}
	matches := func(rs cloudRecords) bool {
		for _, ip := range ips {
			if row := rs.ips[ip]; row.id == "" || row.ttl != r.ttl() {
				return false
			}
		}
		return true
	}
	if len(before.ips) == len(ips) && matches(before) {
		return nil
	}
	if c.Provider == "huaweicloud" {
		// The API replaces an RRset as one unit. Read the original again before
		// replacement. A different id or content must be checked in a fresh run.
		check, e := a.read(family, clear)
		if e != nil {
			return e
		}
		if len(check.ips) != len(before.ips) {
			return errOwnership
		}
		var id string
		for ip, row := range before.ips {
			if check.ips[ip].id != row.id {
				return errOwnership
			}
			id = row.id
		}
		if e = a.huaweiWrite(family, id, ips); e != nil {
			return e
		}
	} else {
		for _, ip := range ips {
			prev := before.ips[ip]
			if prev.id != "" && prev.ttl == r.ttl() {
				continue
			}
			if prev.id != "" {
				fresh, e := a.read(family, nil)
				if e != nil {
					return e
				}
				if fresh.ips[ip].id != prev.id {
					return errOwnership
				}
			}
			if c.Provider == "dnspod" {
				e = a.tencentWrite(family, prev.id, ip)
			} else {
				e = a.aliWrite(family, prev.id, ip)
			}
			if e != nil {
				return e
			}
		}
		for ip, old := range before.ips {
			if slices.Contains(ips, ip) {
				continue
			}
			fresh, e := a.read(family, clear)
			if e != nil {
				return e
			}
			if fresh.ips[ip].id != old.id || !matches(fresh) {
				return errVerify
			}
			if c.Provider == "dnspod" {
				e = a.tencentRemove(old.id)
			} else {
				e = a.aliRemove(old.id)
			}
			if e != nil {
				return e
			}
		}
	}
	after, e := a.read(family, clear)
	if e != nil {
		return e
	}
	if len(after.ips) != len(ips) || !matches(after) {
		return errVerify
	}
	return nil
}
