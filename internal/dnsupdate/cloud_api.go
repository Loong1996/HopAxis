//go:build !hopaxis_lite

package dnsupdate

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/libdns/huaweicloud"
	"github.com/libdns/tencentcloud"
)

// Responses may contain credentials, request signatures, vendor traces or
// records for other tenants. Never include response bodies in errors/audit.
func (a *cloudSet) do(req *http.Request, v any) error {
	resp, e := a.client.Do(req)
	if e != nil {
		return errCloud
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return errCloud
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if e != nil || len(b) > 2<<20 {
		return errCloud
	}
	if v != nil && json.Unmarshal(b, v) != nil {
		return errCloud
	}
	return nil
}

type aliResponse struct {
	Code          string
	RequestID     string
	RecordID      string
	TotalCount    *int
	DomainRecords struct {
		Record []struct {
			RecordID, RR, DomainName, Type, Value, Remark, Line, Status string
			TTL                                                         int
			Locked                                                      bool
		}
	}
}

// Alibaba Cloud RPC API, ACS3 signed request. The endpoint, service and
// version are fixed. Only the controller-provided DNS resource is variable.
func (a *cloudSet) ali(action string, q url.Values) (aliResponse, error) {
	var response aliResponse
	host := "alidns.aliyuncs.com"
	query := strings.ReplaceAll(q.Encode(), "+", "%20")
	r, err := http.NewRequestWithContext(a.ctx, "GET", "https://"+host+"/?"+query, nil)
	if err != nil {
		return response, errCloud
	}
	digest := func(b string) string { h := sha256.Sum256([]byte(b)); return hex.EncodeToString(h[:]) }
	hashed := digest("")
	r.Header.Set("X-Acs-Action", action)
	r.Header.Set("X-Acs-Version", "2015-01-09")
	r.Header.Set("X-Acs-Date", time.Now().UTC().Format("2006-01-02T15:04:05Z"))
	r.Header.Set("X-Acs-Signature-Nonce", rand.Text())
	r.Header.Set("X-Acs-Content-Sha256", hashed)
	const keys = "host;x-acs-action;x-acs-content-sha256;x-acs-date;x-acs-signature-nonce;x-acs-version"
	var canonical strings.Builder
	for _, k := range strings.Split(keys, ";") {
		v := r.Header.Get(k)
		if k == "host" {
			v = host
		}
		canonical.WriteString(k + ":" + v + "\n")
	}
	mac := hmac.New(sha256.New, []byte(a.c.Secret))
	io.WriteString(mac, "ACS3-HMAC-SHA256\n"+digest("GET\n/\n"+query+"\n"+canonical.String()+"\n"+keys+"\n"+hashed))
	r.Header.Set("Authorization", "ACS3-HMAC-SHA256 Credential="+a.c.Key+",SignedHeaders="+keys+",Signature="+hex.EncodeToString(mac.Sum(nil)))
	r.Header.Set("Accept", "application/json")
	if a.do(r, &response) != nil || response.Code != "" {
		return response, errCloud
	}
	return response, nil
}
func (a *cloudSet) aliList() ([]addressRow, error) {
	res, e := a.ali("DescribeSubDomainRecords", url.Values{"DomainName": {a.r.Zone}, "SubDomain": {a.r.FQDN()}, "PageNumber": {"1"}, "PageSize": {"100"}})
	if e != nil {
		return nil, e
	}
	records := res.DomainRecords.Record
	if res.TotalCount == nil || *res.TotalCount != len(records) {
		return nil, errInventory
	}
	var out []addressRow
	for _, r := range records {
		if !strings.EqualFold(r.RR, a.r.Name) || !strings.EqualFold(r.DomainName, a.r.Zone) {
			return nil, errInventory
		}
		out = append(out, addressRow{id: r.RecordID, line: r.Line, kind: r.Type, ttl: r.TTL, values: []string{r.Value}, mark: r.Remark, disabled: !strings.EqualFold(r.Status, "ENABLE") || r.Locked})
	}
	return out, nil
}

func (a *cloudSet) aliWrite(kind, id string, ip netip.Addr) error {
	q := url.Values{"RR": {a.r.Name}, "Type": {kind}, "Value": {ip.String()}, "Line": {a.line()}, "TTL": {strconv.Itoa(a.r.ttl())}}
	action := "AddDomainRecord"
	if id != "" {
		action = "UpdateDomainRecord"
		q.Set("RecordId", id)
	} else {
		q.Set("DomainName", a.r.Zone)
	}
	res, e := a.ali(action, q)
	if e != nil || !cfID.MatchString(res.RecordID) || id != "" && res.RecordID != id {
		return errCloud
	}
	// The API separates creation from remark updates. If the remark is
	// rejected the new value stays unowned, blocking all subsequent removals.
	mark := a.marker(kind, []netip.Addr{ip})
	res2, e := a.ali("UpdateDomainRecordRemark", url.Values{"RecordId": {res.RecordID}, "Remark": {mark}})
	if e != nil || res2.RequestID == "" || res2.RecordID != "" && res2.RecordID != res.RecordID {
		return errOwnership
	}
	return nil
}
func (a *cloudSet) aliRemove(id string) error {
	res, e := a.ali("DeleteDomainRecord", url.Values{"RecordId": {id}})
	if e != nil || res.RecordID != id {
		return errCloud
	}
	return nil
}

type tcResult struct {
	Error           *struct{ Code string }
	RequestId       string
	RecordId        uint64
	RecordCountInfo struct{ ListCount *int }
	RecordList      []struct {
		RecordId                                        uint64
		Name, Type, Line, LineId, Value, Remark, Status string
		TTL                                             int
	}
}

func (a *cloudSet) tc(action string, fields map[string]any) (tcResult, error) {
	var res struct{ Response tcResult }
	fields["Domain"] = a.r.Zone
	body, _ := json.Marshal(fields)
	req, e := http.NewRequestWithContext(a.ctx, "POST", "https://dnspod.tencentcloudapi.com/", bytes.NewReader(body))
	if e != nil {
		return res.Response, errCloud
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-TC-Version", "2021-03-23")
	if a.c.Region != "" {
		req.Header.Set("X-TC-Region", a.c.Region)
	}
	tencentcloud.SignRequest(a.c.Key, a.c.Secret, "", req, action, string(body))
	if a.do(req, &res) != nil || res.Response.RequestId == "" {
		return res.Response, errCloud
	}
	if failure := res.Response.Error; failure != nil {
		if failure.Code == "ResourceNotFound.NoDataOfRecord" && action == "DescribeRecordList" {
			n := 0
			res.Response.RecordCountInfo.ListCount = &n
		} else {
			return res.Response, errCloud
		}
	}
	return res.Response, nil
}
func (a *cloudSet) tencentList() ([]addressRow, error) {
	res, e := a.tc("DescribeRecordList", map[string]any{"SubDomain": a.r.Name, "Limit": 100, "Offset": 0})
	if e != nil {
		return nil, e
	}
	n := res.RecordCountInfo.ListCount
	if n == nil || *n != len(res.RecordList) || *n >= 100 {
		return nil, errInventory
	}
	var out []addressRow
	for _, r := range res.RecordList {
		if r.RecordId == 0 || !strings.EqualFold(r.Name, a.r.Name) {
			return nil, errInventory
		}
		out = append(out, addressRow{id: strconv.FormatUint(r.RecordId, 10), line: r.Line, lineID: r.LineId, kind: r.Type, ttl: r.TTL, values: []string{r.Value}, mark: r.Remark, disabled: !strings.EqualFold(r.Status, "ENABLE")})
	}
	return out, nil
}
func (a *cloudSet) tencentWrite(kind, id string, ip netip.Addr) error {
	data := map[string]any{"SubDomain": a.r.Name, "RecordType": kind, "RecordLine": a.line(), "Value": ip.String(), "TTL": a.r.ttl(), "Remark": a.marker(kind, []netip.Addr{ip})}
	if a.r.LineID != "" {
		data["RecordLineId"] = a.r.LineID
	}
	op := "CreateRecord"
	if id != "" {
		n, e := strconv.ParseUint(id, 10, 64)
		if e != nil || n == 0 {
			return errInventory
		}
		data["RecordId"], op = n, "ModifyRecord"
	}
	_, e := a.tc(op, data)
	return e
}
func (a *cloudSet) tencentRemove(id string) error {
	n, e := strconv.ParseUint(id, 10, 64)
	if e != nil || n == 0 {
		return errInventory
	}
	_, e = a.tc("DeleteRecord", map[string]any{"RecordId": n})
	return e
}

type hwResponse struct {
	Zones    []struct{ ID, Name string }
	Metadata struct {
		Total *int `json:"total_count"`
	}
	Rows []struct {
		ID, Name, Type, Description, Line, Status string
		TTL                                       int
		Records                                   []string
	} `json:"recordsets"`
}

func (a *cloudSet) hw(method, path string, payload any, v *hwResponse) error {
	region := a.c.Region
	if region == "" {
		region = "cn-south-1"
	}
	var body io.Reader
	if payload != nil {
		raw, _ := json.Marshal(payload)
		body = bytes.NewReader(raw)
	}
	r, e := http.NewRequestWithContext(a.ctx, method, "https://dns."+region+".myhuaweicloud.com"+path, body)
	if e != nil {
		return errCloud
	}
	r.Header.Set("Host", r.Host)
	r.Header.Set("Content-Type", "application/json")
	sig := huaweicloud.Signer{Key: a.c.Key, Secret: a.c.Secret}
	if sig.Sign(r) != nil {
		return errCloud
	}
	if v == nil {
		return a.do(r, nil)
	}
	return a.do(r, v)
}
func (a *cloudSet) huaweiList() ([]addressRow, error) {
	if a.zoneID == "" {
		var zones hwResponse
		if e := a.hw("GET", "/v2/zones?name="+url.QueryEscape(a.r.Zone)+"&type=public&search_mode=equal", nil, &zones); e != nil {
			return nil, e
		}
		if len(zones.Zones) != 1 || !strings.EqualFold(strings.TrimSuffix(zones.Zones[0].Name, "."), a.r.Zone) || !cfID.MatchString(zones.Zones[0].ID) {
			return nil, errInventory
		}
		a.zoneID = zones.Zones[0].ID
	}
	var v hwResponse
	fq := a.r.FQDN() + "."
	e := a.hw("GET", "/v2.1/zones/"+a.zoneID+"/recordsets?name="+url.QueryEscape(fq)+"&search_mode=equal&limit=100", nil, &v)
	if e != nil {
		return nil, e
	}
	if v.Metadata.Total == nil || *v.Metadata.Total != len(v.Rows) {
		return nil, errInventory
	}
	var out []addressRow
	for _, r := range v.Rows {
		if !strings.EqualFold(r.Name, fq) {
			return nil, errInventory
		}
		if r.Status == "PENDING_CREATE" || r.Status == "PENDING_UPDATE" || r.Status == "PENDING_DELETE" {
			return nil, errVerify
		}
		out = append(out, addressRow{id: r.ID, line: r.Line, kind: r.Type, ttl: r.TTL, values: r.Records, mark: r.Description, disabled: r.Status != "ACTIVE"})
	}
	return out, nil
}
func (a *cloudSet) huaweiWrite(kind, id string, ips []netip.Addr) error {
	path := "/v2.1/zones/" + a.zoneID + "/recordsets"
	op := "POST"
	if id != "" {
		path += "/" + id
		op = "PUT"
	}
	if len(ips) == 0 {
		if id == "" {
			return errOwnership
		}
		return a.hw("DELETE", path, nil, nil)
	}
	q := map[string]any{"name": a.r.FQDN() + ".", "type": kind, "description": a.marker(kind, ips), "ttl": a.r.ttl(), "records": ips}
	if id == "" {
		q["line"] = a.line()
	}
	return a.hw(op, path, q, nil)
}
