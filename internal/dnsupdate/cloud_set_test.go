package dnsupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Test all three native REST dialects, including the second AliDNS request
// needed to bind a newly created ID to its owner. No request can leave here.
type localZone struct {
	t                    *testing.T
	name                 string
	rows                 map[string]addressRow
	seq, writes, deletes int
	corrupt, missing     bool
}

func (m *localZone) RoundTrip(r *http.Request) (*http.Response, error) {
	m.t.Helper()
	q := r.URL.Query()
	payload := struct {
		Domain, SubDomain, RecordType, RecordLine, Value, Remark, Name, Type, Description, Line string
		RecordID                                                                                uint64
		TTL                                                                                     int
		Records                                                                                 []string
	}{}
	if r.Body != nil {
		if e := json.NewDecoder(r.Body).Decode(&payload); e != nil {
			m.t.Fatal(e)
		}
	}
	result := map[string]any{"RequestId": "local"}
	const fq = "edge.example.org."
	var op, id string
	var row addressRow
	var rows []any
	total := len(m.rows)
	if m.missing {
		total++
	}
	if !strings.Contains(r.Header.Get("Authorization"), "Signature=") || r.URL.Scheme != "https" {
		m.t.Fatal("invalid signed request")
	}
	switch m.name {
	case "alidns":
		if r.URL.Host != "alidns.aliyuncs.com" || r.Method != "GET" || r.Header.Get("X-Acs-Version") != "2015-01-09" || r.Header.Get("X-Acs-Signature-Nonce") == "" {
			m.t.Fatal("Ali receipt")
		}
		id = q.Get("RecordId")
		switch r.Header.Get("X-Acs-Action") {
		case "DescribeSubDomainRecords":
			if q.Get("SubDomain") != "edge.example.org" || q.Get("DomainName") != "example.org" {
				m.t.Fatal("Ali name")
			}
			for i, x := range m.rows {
				rows = append(rows, map[string]any{"RecordId": i, "RR": "edge", "DomainName": "example.org", "Type": x.kind, "Value": x.values[0], "Remark": x.mark, "TTL": x.ttl, "Line": x.line, "Status": "ENABLE"})
			}
			result["DomainRecords"] = map[string]any{"Record": rows}
			result["TotalCount"] = total
		case "UpdateDomainRecord", "AddDomainRecord":
			op = "write"
			ttl, _ := strconv.Atoi(q.Get("TTL"))
			row = addressRow{kind: q.Get("Type"), values: []string{q.Get("Value")}, line: q.Get("Line"), ttl: ttl}
		case "UpdateDomainRecordRemark":
			x, ok := m.rows[id]
			if !ok {
				m.t.Fatal("unknown Ali id")
			}
			x.mark = q.Get("Remark")
			m.rows[id] = x
		case "DeleteDomainRecord":
			op = "delete"
		default:
			m.t.Fatal("unknown Ali operation")
		}
	case "dnspod":
		if r.URL.Host != "dnspod.tencentcloudapi.com" || r.Method != "POST" || payload.Domain != "example.org" || r.Header.Get("X-TC-Version") != "2021-03-23" {
			m.t.Fatal("Tencent request")
		}
		if payload.RecordID > 0 {
			id = strconv.FormatUint(payload.RecordID, 10)
		}
		switch r.Header.Get("X-TC-Action") {
		case "DescribeRecordList":
			if payload.SubDomain != "edge" {
				m.t.Fatal("subdomain")
			}
			for i, x := range m.rows {
				n, _ := strconv.Atoi(i)
				rows = append(rows, map[string]any{"RecordId": n, "Name": "edge", "Type": x.kind, "Line": x.line, "Value": x.values[0], "Remark": x.mark, "TTL": x.ttl, "Status": "ENABLE"})
			}
			result["RecordList"] = rows
			result["RecordCountInfo"] = map[string]int{"ListCount": total}
		case "CreateRecord", "ModifyRecord":
			op = "write"
			row = addressRow{kind: payload.RecordType, values: []string{payload.Value}, line: payload.RecordLine, ttl: payload.TTL, mark: payload.Remark}
		case "DeleteRecord":
			op = "delete"
		default:
			m.t.Fatal("unknown Tencent operation")
		}
	case "huaweicloud":
		if r.URL.Host != "dns.cn-south-1.myhuaweicloud.com" {
			m.t.Fatal("Huawei request")
		}
		const base = "/v2.1/zones/zone/recordsets"
		if r.URL.Path == "/v2/zones" {
			result["zones"] = []any{map[string]string{"id": "zone", "name": "example.org."}}
		} else {
			if !strings.HasPrefix(r.URL.Path, base) {
				m.t.Fatal(r.URL.Path)
			}
			id = strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, base), "/")
			switch r.Method {
			case "GET":
				if q.Get("name") != fq {
					m.t.Fatal(q)
				}
				for i, x := range m.rows {
					rows = append(rows, map[string]any{"id": i, "name": fq, "type": x.kind, "records": x.values, "description": x.mark, "ttl": x.ttl, "line": x.line, "status": "ACTIVE"})
				}
				result["recordsets"] = rows
				result["metadata"] = map[string]int{"total_count": total}
			case "PUT", "POST":
				if payload.Name != fq || len(payload.Records) == 0 || (id == "") != (r.Method == "POST") {
					m.t.Fatal("invalid Huawei change")
				}
				line := payload.Line
				if id != "" {
					line = m.rows[id].line
				}
				op = "write"
				row = addressRow{kind: payload.Type, line: line, values: payload.Records, ttl: payload.TTL, mark: payload.Description}
			case "DELETE":
				op = "delete"
			default:
				m.t.Fatal("unknown Huawei operation")
			}
		}
	}
	if op == "write" {
		m.writes++
		if id == "" {
			m.seq++
			id = strconv.Itoa(m.seq)
		}
		row.id = id
		if m.corrupt {
			return nil, fmt.Errorf("upstream-secret")
		}
		m.rows[id] = row
		result["RecordId"] = id
	}
	if op == "delete" {
		if _, ok := m.rows[id]; !ok {
			m.t.Fatal("unknown DNS deletion")
		}
		delete(m.rows, id)
		m.deletes++
		result["RecordId"] = id
	}
	if m.name == "dnspod" {
		if id != "" {
			result["RecordId"], _ = strconv.Atoi(id)
		}
		result = map[string]any{"Response": result}
	}
	data, _ := json.Marshal(result)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
}
func TestCloudProviderSets(t *testing.T) {
	for _, v := range []string{"alidns", "dnspod", "huaweicloud"} {
		t.Run(v, func(t *testing.T) {
			ctx := context.Background()
			zone := &localZone{name: v, t: t, rows: map[string]addressRow{}}
			prior := http.DefaultTransport
			http.DefaultTransport = zone
			t.Cleanup(func() { http.DefaultTransport = prior })
			r := managedRule()
			r.TTL = 600
			r.SameMember, r.AllAddresses, r.ClearMissing = true, true, true
			c := Credential{Key: "demo", Secret: "local-test-only", Provider: v}
			one, two, three, v6 := netip.MustParseAddr("192.0.2.18"), netip.MustParseAddr("192.0.2.19"), netip.MustParseAddr("192.0.2.20"), netip.MustParseAddr("2001:db8::2")
			do := func(f string, ips ...netip.Addr) {
				t.Helper()
				if e := ApplySet(ctx, c, r, f, ips); e != nil {
					t.Fatal(e)
				}
			}
			do("A", one, two)
			do("AAAA", v6)
			n := zone.writes
			do("A", two, one)
			if zone.writes != n || zone.deletes != 0 {
				t.Fatal("non-idempotent")
			}
			zone.missing = true
			if ApplySet(ctx, c, r, "A", []netip.Addr{two}) == nil || zone.writes != n {
				t.Fatal("partial list")
			}
			zone.missing = false
			zone.corrupt = true
			err := ApplySet(ctx, c, r, "A", []netip.Addr{two, three})
			if err == nil || strings.Contains(err.Error(), "upstream") || zone.deletes != 0 {
				t.Fatal("replacement not safe")
			}
			zone.corrupt = false
			do("A", two, three)
			r.TTL = 900
			do("A", two, three)
			for _, x := range zone.rows {
				if x.kind == "A" && (x.ttl != 900 || slices.Contains(x.values, one.String())) {
					t.Fatal("stale", x)
				}
			}
			if e := ClearMissing(ctx, c, r, "A", []netip.Addr{one, two}, []netip.Addr{v6}); e == nil {
				t.Fatal("clear mismatch")
			}
			if e := ClearMissing(ctx, c, r, "A", []netip.Addr{two, three}, []netip.Addr{v6}); e != nil {
				t.Fatal(e)
			}
			if len(zone.rows) != 1 {
				t.Fatal("last family changed")
			}
			for id, x := range zone.rows {
				x.mark = "owned-by-someone-else"
				zone.rows[id] = x
			}
			if ApplySet(ctx, c, r, "AAAA", []netip.Addr{v6}) == nil {
				t.Fatal("adopted foreign records")
			}
		})
	}
}
func TestDNSStandaloneScope(t *testing.T) {
	r := managedRule()
	r.Probe, r.ServiceID = "", ""
	if r.Valid() {
		t.Fatal("unacknowledged unbound task")
	}
	r.AddressOnly = true
	if !r.Valid() {
		t.Fatal(r)
	}
	r.SameMember, r.ClearMissing, r.AllAddresses = true, true, true
	if r.Valid() {
		t.Fatal("unbound deletion allowed")
	}
	c := Credential{Provider: "webhook", Secret: "https://hooks.example.test/dns", Method: "PUT", Headers: map[string]string{"X-App": "test"}}
	if e := c.Check(Rule{}); e != nil {
		t.Fatal(e)
	}
	for _, h := range []string{"X-Forwarded-For", "Host", "Connection", "Content-Length", "Cookie"} {
		c.Headers = map[string]string{h: "bad"}
		if c.Check(Rule{}) == nil {
			t.Fatal(h)
		}
	}
}
