package control

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/commerce/xlsx"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

var statementSlots = make(chan struct{}, 2)

const statementMIME = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

var statementHeaders = map[string][2]string{
	"summary":     {"分类|币种|笔数|合计|统计口径", "Category|Currency|Rows|Amount|Note"},
	"payments":    {"支付单编号|账号 ID|用途|渠道|模式|状态|权益状态|创建 UTC|结算 UTC|原币种|支付金额|原币精确值|权益金额 CNY|手续费 CNY|汇率（元）|业务单编号|通道交易号", "Payment ID|Account ID|Purpose|Provider|Mode|State|Delivery|Created UTC|Settled UTC|Currency|Amount|Exact amount|Value CNY|Fee CNY|Rate CNY per unit|Business order ID|Reference"},
	"ledger":      {"流水编号|账号 ID|类型|状态|入账 UTC|币种|变动|变动后余额|关联编号|摘要", "Ledger ID|Account ID|Type|State|Posted UTC|Currency|Change|Balance after|Reference|Note"},
	"orders":      {"业务单编号|账号 ID|套餐 ID|套餐名称|类型|状态|创建 UTC|业务期限 UTC|币种|订单金额|支付单编号|订阅编号|每期天数|期数|单价", "Order ID|Account ID|Plan ID|Plan name|Type|State|Created UTC|Expiry UTC|Currency|Order value|Payment ID|Subscription ID|Days per unit|Quantity|Unit price"},
	"commissions": {"佣金流水编号|账号 ID|类型|状态|入账 UTC|币种|涉及金额|可用变动|待确认变动|预留变动|可用佣金|关联订单|提现申请编号", "Entry ID|Account ID|Type|State|Posted UTC|Currency|Amount|Available change|Pending change|Held change|Available after|Order reference|Payout ID"},
}
var statementTitles = map[string][2]string{
	"summary":            {"账单汇总", "Summary"},
	"payments":           {"支付单", "Payments"},
	"ledger":             {"余额流水", "Balance"},
	"orders":             {"订阅订单", "Subscriptions"},
	"commissions":        {"佣金流水", "Commissions"},
	"receipts":           {"实际收款", "Cash receipts"},
	"balance_in":         {"余额入账", "Balance credits"},
	"balance_out":        {"余额支出", "Balance debits"},
	"order_value":        {"已完成订阅金额", "Completed orders"},
	"commission_earn":    {"新计佣金", "Commissions earned"},
	"commission_reverse": {"冲正佣金", "Commissions reversed"},
}

func writeStatement(ctx context.Context, summary statementSummary, source io.Reader, dst io.Writer) error {
	lang := 0
	if summary.Filter.Language == "en" {
		lang = 1
	}
	book := xlsx.New(dst)
	header := func(key string) error {
		if _, ok := statementHeaders[key]; !ok {
			return errors.New("unknown statement type")
		}
		return book.Sheet(statementTitles[key][lang], strings.Split(statementHeaders[key][lang], "|"))
	}
	if e := header("summary"); e != nil {
		return e
	}
	t := xlsx.Text
	info := func(name, value string) error { return book.Row([]xlsx.Cell{t(name), t(""), t(""), t(""), t(value)}) }
	q := summary.Filter
	fallback := func(value string) string {
		if value == "" {
			return "*"
		}
		return value
	}
	if e := info([2]string{"账号范围", "Account ID"}[lang], fallback(q.Account)); e != nil {
		return e
	}
	if e := info([2]string{"日期范围 UTC", "Dates UTC"}[lang], fallback(q.From)+" — "+fallback(q.To)); e != nil {
		return e
	}
	if e := info([2]string{"筛选", "Filters"}[lang], fallback(q.Type)+" / "+fallback(q.Kind)+" / "+fallback(q.State)+" / "+fallback(q.Currency)); e != nil {
		return e
	}
	if q.Min != nil || q.Max != nil {
		price := func(v *int64) string {
			if v == nil {
				return "*"
			}
			return centsCell(*v).Value
		}
		if e := info("CNY", price(q.Min)+" — "+price(q.Max)); e != nil {
			return e
		}
	}
	for _, key := range statementTypes[1:] {
		if count, ok := summary.Count[key]; ok {
			if e := book.Row([]xlsx.Cell{t(statementTitles[key][lang]), t(""), intCell(count), t(""), t([2]string{"全部匹配记录", "All matching rows"}[lang])}); e != nil {
				return e
			}
		}
	}
	for _, row := range summary.Totals {
		note := [2]string{"仅供核对，不另计收入", "Reconciliation only. Excluded from receipts."}[lang]
		if row.Type == "receipts" {
			note = [2]string{"仅已收款的正式支付单，含手续费", "Live settled payments, including fees."}[lang]
		}
		if e := book.Row([]xlsx.Cell{t(statementTitles[row.Type][lang]), t(row.Currency), intCell(row.Count), xlsx.Amount(row.Amount, row.Precision), t(note)}); e != nil {
			return e
		}
	}
	decoder := json.NewDecoder(bufio.NewReaderSize(source, 64*1024))
	previous := ""
	for {
		if e := ctx.Err(); e != nil {
			return e
		}
		var row statementRow
		if e := decoder.Decode(&row); e != nil {
			if errors.Is(e, io.EOF) {
				break
			}
			return e
		}
		if len(row.Cells) == 0 {
			previous = row.Section
			if e := header(previous); e != nil {
				return e
			}
		} else {
			if row.Section != previous {
				return errors.New("statement sections out of order")
			}
			if e := book.Row(row.Cells); e != nil {
				return e
			}
		}
	}
	return book.Close()
}

func (s *Server) statementOwner(r *http.Request, admin bool, account string) (string, string, error) {
	if !s.appEnabled("commerce") || r.Header.Get("Authorization") != "" || supportMode(r) != nil || r.Header.Get(supportHeader) != "" {
		return "", "", problem(403, "仅限当前登录的管理员或客户本人导出")
	}
	user := "admin"
	cookie := cookieName
	if admin {
		p, ok := s.authenticate(r)
		if !ok {
			return "", "", problem(401, "管理员会话已过期")
		}
		if p.scope != "admin" || p.staff != nil {
			return "", "", problem(403, "只有主管理员可导出全站账单")
		}
	} else {
		id, e := commercePrincipal(s.db, r)
		if e != nil {
			return "", "", e
		}
		if id == "" || id != account {
			return "", "", problem(401, "登录状态已变更，请重新登录")
		}
		user, cookie = id, commerceCookie
	}
	c, e := r.Cookie(cookie)
	if e != nil {
		return "", "", problem(401, "导出会话已失效")
	}
	return user, identity.Hash("bills/v1/" + cookie + "/" + c.Value), nil
}
func anonymousStatement() (*os.File, error) {
	f, e := os.CreateTemp("", "hopaxis-statement-*")
	if e != nil {
		return nil, e
	}
	// Unlink while open. A killed process cannot leave a private workbook
	// available to a future session through a predictable download URL.
	if e = os.Remove(f.Name()); e != nil {
		f.Close()
		return nil, e
	}
	return f, nil
}
func (s *Server) statementHTTP(w http.ResponseWriter, r *http.Request, admin, download bool) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		write(w, nil, problem(403, "仅可在本控制器下载"))
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && !strings.EqualFold(origin, "https://"+r.Host) {
		write(w, nil, problem(403, "仅可在本控制器下载"))
		return
	}
	var in statementQuery
	if e := portalJSON(w, r, &in); e != nil {
		write(w, nil, e)
		return
	}
	user, id, e := s.statementOwner(r, admin, in.Account)
	if e != nil {
		write(w, nil, e)
		return
	}
	if _, _, e = in.period(); e != nil {
		write(w, nil, e)
		return
	}
	if download && !commerceKey.MatchString(in.Preview) || !download && in.Preview != "" {
		write(w, nil, problem(400, "请先预览导出范围"))
		return
	}
	if !s.portalAuth.allow("statement/"+user, 18, time.Minute) {
		write(w, nil, problem(429, "账单查询过于频繁，请稍后再试"))
		return
	}
	select {
	case statementSlots <- struct{}{}:
		defer func() { <-statementSlots }()
	default:
		write(w, nil, problem(429, "其他账单正在生成，请稍后重试"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Minute))
	if !download {
		summary, digest, err := s.statementSnapshot(ctx, in.statementFilter, admin, io.Discard)
		if err != nil {
			write(w, nil, err)
			return
		}
		if _, again, err := s.statementOwner(r, admin, in.Account); err != nil || again != id {
			write(w, nil, problem(401, "导出会话已失效"))
			return
		}
		summary.Token = identity.Random() + identity.Random()
		summary.Expires = time.Now().Add(5 * time.Minute).Unix()
		e = s.portalAuth.issue("billing/"+identity.Hash(summary.Token), portalProof{Purpose: "billing", Account: user, Browser: id, Digest: digest, Expires: summary.Expires})
		write(w, summary, e)
		return
	}
	token := "billing/" + identity.Hash(in.Preview)
	proof, ok := s.portalAuth.lookup(token, false)
	if !ok || proof.Purpose != "billing" || proof.Account != user || proof.Browser != id {
		write(w, nil, problem(409, "下载授权已失效，请重新预览"))
		return
	}
	spool, e := anonymousStatement()
	if e != nil {
		write(w, nil, problem(503, "临时账单存储不可用"))
		return
	}
	defer spool.Close()
	summary, digest, e := s.statementSnapshot(ctx, in.statementFilter, admin, spool)
	if e != nil {
		write(w, nil, e)
		return
	}
	if proof.Digest != digest {
		write(w, nil, problem(409, "账单或筛选已更新，请重新预览"))
		return
	}
	if _, e = spool.Seek(0, io.SeekStart); e != nil {
		write(w, nil, e)
		return
	}
	out, e := anonymousStatement()
	if e != nil {
		write(w, nil, problem(503, "临时账单存储不可用"))
		return
	}
	defer out.Close()
	if e = writeStatement(ctx, summary, spool, out); e != nil {
		write(w, nil, problem(503, "账单生成失败，请稍后重试"))
		return
	}
	info, e := out.Stat()
	if e != nil {
		write(w, nil, e)
		return
	}
	if _, e = out.Seek(0, io.SeekStart); e != nil {
		write(w, nil, e)
		return
	}
	if _, again, e := s.statementOwner(r, admin, in.Account); e != nil || again != id {
		write(w, nil, problem(401, "下载会话已失效"))
		return
	}
	if _, ok = s.portalAuth.lookup(token, true); !ok {
		write(w, nil, problem(409, "下载授权已失效，请重新预览"))
		return
	}
	if e = s.db.Update(func(tx *sql.Tx) error {
		actor := "admin"
		if !admin {
			actor = "portal:" + user
		}
		return audit(tx, actor, "bill_export", fmt.Sprintf("%s/%s/%s", in.Type, in.Account, digest[:16]))
	}); e != nil {
		write(w, nil, e)
		return
	}
	w.Header().Set("Content-Type", statementMIME)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.Header().Set("Content-Disposition", `attachment; filename="hopaxis-statement-`+time.Now().UTC().Format("20060102-150405")+`.xlsx"`)
	_, _ = io.Copy(w, out)
}
func init() {
	register(module{App: "commerce", Routes: func(s *Server, m *http.ServeMux) {
		for _, route := range []string{"portal", "commerce"} {
			for _, action := range []string{"preview", "export"} {
				m.HandleFunc("POST /api/v2/"+route+"/statements/"+action, func(w http.ResponseWriter, r *http.Request) {
					s.statementHTTP(w, r, route == "commerce", action == "export")
				})
			}
		}
	}})
}
