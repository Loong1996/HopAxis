package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

type customerTestRequest struct {
	Station  string `json:"station,omitempty"`
	Method   string `json:"method,omitempty"`
	Target   string `json:"target,omitempty"`
	Port     int    `json:"port,omitempty"`
	Client   string `json:"client,omitempty"`
	ID       string `json:"id,omitempty"`
	Account  string `json:"account"`
	Action   string `json:"action"`
	Key      string `json:"key"`
	Service  string `json:"service,omitempty"`
	Revision int64  `json:"revision,omitempty"`
}
type customerTestRef struct {
	ID, Key, Scope, Service, Binding string
	At                               int64
}
type customerTestBook struct {
	At, Hour int64
	Count    int
	Tests    []customerTestRef
}

func customerTestKey(account string) string { return "customer-test/index/" + identity.Hash(account) }
func readCustomerTests(tx *sql.Tx, account string) (customerTestBook, error) {
	var book customerTestBook
	e := tgLoad(tx, customerTestKey(account), &book)
	return book, e
}
func (b *customerTestBook) allow(now int64) error {
	if b.Hour != now/3600 {
		b.Count = 0
		b.Hour = now / 3600
	}
	if now-b.At < 10 || b.Count >= 60 {
		return problem(429, "检测过于频繁，请稍后再试")
	}
	b.Count++
	b.At = now
	return nil
}
func (b *customerTestBook) remember(tx *sql.Tx, account string, ref customerTestRef) error {
	b.Tests = append(b.Tests, ref)
	for len(b.Tests) > 64 {
		id := b.Tests[0].ID
		b.Tests = b.Tests[1:]
		if _, e := tx.Exec("DELETE FROM kv WHERE k=?", diagnosisKey(id)); e != nil {
			return e
		}
	}
	return persist.Save(tx, customerTestKey(account), b)
}
func init() { register(module{App: "observe", Routes: (*Server).customerNetworkRoutes}) }
func (s *Server) customerNetworkRoutes(mux *http.ServeMux) {
	for _, method := range []string{"GET", "POST"} {
		mux.HandleFunc(method+" /api/v2/portal/network-tests", func(w http.ResponseWriter, r *http.Request) {
			if !s.appEnabled("commerce") || supportMode(r) != nil {
				write(w, nil, problem(403, "当前会话不可使用网络检测"))
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			r.Body = http.MaxBytesReader(w, r.Body, 4096)
			result, e := s.customerNetworkRequest(r)
			write(w, result, e)
		})
	}
}
func (s *Server) customerNetworkRequest(r *http.Request) (any, error) {
	var cmd customerTestRequest
	var view string
	if r.Method == "POST" {
		typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if typ != "application/json" {
			return nil, problem(415, "需发送 application/json")
		}
		if r.URL.RawQuery != "" {
			return nil, problem(400, "此操作不接受附加查询参数")
		}
		raw, e := selfJSON(r.Body)
		if e != nil {
			return nil, e
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if d.Decode(&cmd) != nil || !commerceKey.MatchString(cmd.Key) || !checkStationFields(raw, cmd) {
			return nil, problem(400, "请核对检测编号与操作字段")
		}
	} else {
		params, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			return nil, problem(400, "请核对查询条件")
		}
		view = params.Get("view")
		for k, v := range params {
			if len(v) != 1 || v[0] == "" || k != "account" && k != "view" && k != "service" && k != "station" {
				return nil, problem(400, "请核对查询条件")
			}
		}
		cmd.Account = params.Get("account")
		cmd.Service = params.Get("service")
		cmd.Station = params.Get("station")
		if len(cmd.Station) > 100 || (view == "" && cmd.Station != "") || (view == "client" && len(params) != 2) ||
			(view == "inspect" && (cmd.Service == "") == (cmd.Station == "")) || view != "" && view != "client" && view != "inspect" {
			return nil, problem(400, "请核对查询条件")
		}
	}
	if cmd.Account == "" || len(cmd.Account) > 128 || len(cmd.Service) > 100 {
		return nil, problem(400, "请核对当前账户与规则")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var response any
	e := s.db.Update(func(tx *sql.Tx) error {
		account, e := commercePrincipal(tx, r)
		if e != nil {
			return e
		}
		if account != cmd.Account {
			return problem(401, "登录状态已变更")
		}
		if r.Method == "GET" {
			if view == "client" {
				response = customerPeer(account, r.RemoteAddr)
			} else if view == "inspect" {
				response, e = s.customerInspection(tx, cmd)
			} else if cmd.Service != "" {
				response, e = s.customerRuleHistory(tx, account, cmd.Service)
			} else {
				response, e = s.customerNetworkList(tx, account)
			}
			return e
		}
		if cmd.Action != "diagnose" {
			response, e = s.customerStartStation(tx, cmd)
			return e
		}
		if cmd.Service == "" {
			return problem(400, "请选择本人获权规则")
		}
		response, e = s.customerStartDiagnosis(tx, cmd)
		return e
	})
	return response, e
}

type customerRuleTest struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Paused bool   `json:"paused"`
}

func (s *Server) customerNetworkList(tx *sql.Tx, account string) (any, error) {
	cur, e := current(tx)
	if e != nil {
		return nil, e
	}
	rec, e := selfLoad(tx, account)
	if e != nil {
		return nil, e
	}
	enabled, e := customerAccessEnabled(tx, account)
	if e != nil {
		return nil, e
	}
	eligible := map[string]bool{}
	var rows = []customerRuleTest{}
	for _, v := range cur.Catalog.Services {
		if !rec.owns(account, v) {
			continue
		}
		src := rec.source(selfSourceID(v))
		valid, known := eligible[src.ID]
		if !known {
			valid = rec.Pending == nil && src.Grant.AllowTest && src.usable(cur.Catalog)
			eligible[src.ID] = valid
		}
		if !valid || !selfRuleAllowed(cur.Catalog, src.Grant, v) || selfIndependentExpired(v) {
			continue
		}
		rows = append(rows, customerRuleTest{ID: v.ID, Name: v.Name, Paused: !enabled || v.Disabled || targetExpired(v)})
	}
	stations, e := s.customerStations(tx, cur, account)
	if e != nil {
		return nil, e
	}
	tests, e := stationHistory(tx, account, stations)
	if e != nil {
		return nil, e
	}
	return map[string]any{"account": account, "revision": cur.Revision, "rules": rows, "stations": stations, "tests": tests}, nil
}
func (s *Server) customerRuleHistory(tx *sql.Tx, account, service string) (any, error) {
	cur, v, binding, e := diagnosisRule(tx, account, service)
	if e != nil {
		return nil, e
	}
	tests, e := readCustomerTests(tx, account)
	if e != nil {
		return nil, e
	}
	rows := []diagnosisView{}
	for _, ref := range slices.Backward(tests.Tests) {
		if ref.Scope != "rule" || ref.Service != service || ref.Binding != binding || ref.At < time.Now().Add(-7*24*time.Hour).Unix() {
			continue
		}
		var item customerDiagnosis
		if e := persist.Load(tx, diagnosisKey(ref.ID), &item); e != nil {
			if errors.Is(e, sql.ErrNoRows) {
				continue
			}
			return nil, e
		}
		if item.ID != ref.ID || item.Account != account || item.Binding != binding || item.Service != service {
			continue
		}
		rows = append(rows, item.view())
		if len(rows) >= 24 {
			break
		}
	}
	return map[string]any{"account": account, "service": service, "name": v.Name, "revision": cur.Revision, "history": rows}, nil
}
func (s *Server) customerStartDiagnosis(tx *sql.Tx, cmd customerTestRequest) (any, error) {
	cur, v, binding, e := diagnosisRule(tx, cmd.Account, cmd.Service)
	if e != nil {
		return nil, e
	}
	tests, e := readCustomerTests(tx, cmd.Account)
	if e != nil {
		return nil, e
	}
	now := time.Now().Unix()
	for _, ref := range slices.Backward(tests.Tests) {
		if ref.Key == cmd.Key {
			if ref.Scope != "rule" || ref.Service != cmd.Service || ref.Binding != binding {
				return nil, problem(409, "该请求编号不可用于当前检测")
			}
			var item customerDiagnosis
			if e = persist.Load(tx, diagnosisKey(ref.ID), &item); e != nil {
				return nil, e
			}
			if item.ID != ref.ID || item.Account != cmd.Account || item.Binding != binding || item.Service != cmd.Service {
				return nil, problem(403, "该检测已失效")
			}
			return item.view(), nil
		}
	}
	if cmd.Revision != cur.Revision {
		return nil, problem(409, "路径已变化，请刷新后重新检查")
	}
	if dep, e := active(tx); e != nil || dep.Job.ID != "" {
		return nil, problem(409, "请等待线路变更确认后再检测")
	}
	if e := tests.allow(now); e != nil {
		return nil, e
	}
	for _, prev := range slices.Backward(tests.Tests) {
		if now-prev.At > 90 {
			break
		}
		if prev.Scope != "rule" {
			continue
		}
		var prior customerDiagnosis
		if e := persist.Load(tx, diagnosisKey(prev.ID), &prior); e != nil {
			return nil, e
		}
		prior.state(now)
		if slices.Contains([]string{"queued", "running", "issued"}, prior.Status) {
			return nil, problem(429, "已有规则自测，请等待本次完成")
		}
	}
	d, e := s.prepareDiagnosis(tx, cur, cmd.Account, v, binding)
	if e != nil {
		return nil, e
	}
	if e = tests.remember(tx, cmd.Account, customerTestRef{ID: d.ID, Key: cmd.Key, Scope: "rule", Service: v.ID, Binding: d.Binding, At: now}); e != nil {
		return nil, e
	}
	return d.view(), audit(tx, "selfservice:portal:"+cmd.Account, "customer_rule_test", v.ID+"/"+d.ID)
}
