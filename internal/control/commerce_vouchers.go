package control

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

type voucherRequest struct {
	Fixed       bool     `json:"fixed,omitempty"`
	PerAccount  *int     `json:"per_account,omitempty"`
	Key         string   `json:"key"`
	Name        string   `json:"name"`
	Kind        string   `json:"kind"`
	Amount      int64    `json:"amount"`
	Plan        string   `json:"plan"`
	PlanVersion int64    `json:"plan_version"`
	Days        int      `json:"days"`
	PeriodDays  int      `json:"period_days"`
	Quantity    int      `json:"quantity"`
	Starts      int64    `json:"starts"`
	Expires     int64    `json:"expires"`
	Uses        int      `json:"uses"`
	Count       int      `json:"count"`
	Codes       []string `json:"codes"`
}
type voucherPolicy struct {
	Fixed      bool          `json:"fixed,omitempty"`
	PerAccount *int          `json:"per_account,omitempty"`
	Unlimited  bool          `json:"unlimited,omitempty"`
	Batch      string        `json:"batch"`
	Name       string        `json:"name"`
	Starts     int64         `json:"starts"`
	Plan       string        `json:"plan,omitempty"`
	PlanName   string        `json:"plan_name,omitempty"`
	Version    int64         `json:"plan_version,omitempty"`
	Term       *commerceTerm `json:"term,omitempty"`
}
type voucherReceipt struct {
	Policy   voucherPolicy `json:"policy"`
	Count    int           `json:"count"`
	Replayed bool          `json:"replayed"`
	Codes    []string      `json:"codes,omitempty"`
}
type voucherBatch struct {
	Policy      voucherPolicy
	Count       int
	RequestHash string
}
type voucherItem struct {
	commerceCode
	Policy voucherPolicy `json:"policy"`
	State  string        `json:"state"`
}

func (c *commerceCode) fields() []any {
	return []any{&c.ID, &c.Kind, &c.Amount, &c.Remaining, &c.Expires, &c.Created}
}
func (c commerceCode) status(config voucherPolicy, now int64) string {
	switch {
	case c.Expires == 0:
		return "revoked"
	case c.Expires <= now:
		return "expired"
	case config.Starts > now:
		return "scheduled"
	case c.Remaining < 1:
		return "used"
	default:
		return "active"
	}
}
func (in voucherRequest) policy(tx *sql.Tx, now time.Time) (voucherPolicy, error) {
	var c voucherPolicy
	if !commerceKey.MatchString(in.Key) || !selfName(in.Name) || in.Count < 1 || in.Count > 500 || in.Uses < 0 || in.Uses == 0 && in.Kind != "discount" || in.Uses > 10_000 ||
		in.Starts < 0 || in.Starts >= in.Expires || in.Expires <= now.Unix() || in.Expires > now.AddDate(10, 0, 0).Unix() ||
		len(in.Codes) != 0 && len(in.Codes) != in.Count {
		return c, problem(422, "请核对批次名、1–500 个券码、有效期和每码使用次数")
	}
	c.Batch, c.Name, c.Starts = identity.Random(), in.Name, in.Starts
	if in.Kind != "discount" && (in.Fixed || in.PerAccount != nil) {
		return c, problem(422, "只有抵扣码支持减免方式和每户限次")
	}
	if in.Kind == "discount" {
		if e := discountEnabled(tx); e != nil {
			return c, e
		}
		if in.Amount < 1 || in.Amount > commerceMaxCents || !in.Fixed && in.Amount > 10000 || in.Days != 0 || in.PeriodDays != 0 || in.Quantity != 0 || in.PerAccount != nil && (*in.PerAccount < 0 || *in.PerAccount > 10000) {
			return c, problem(422, "请核对抵扣金额、比例和每户使用次数")
		}
		c.Fixed, c.Unlimited, c.PerAccount = in.Fixed, in.Uses == 0, in.PerAccount
		if in.Plan == "" {
			if in.PlanVersion != 0 {
				return c, problem(422, "请核对指定套餐")
			}
			return c, nil
		}
		if !commerceKey.MatchString(in.Plan) {
			return c, problem(422, "请核对指定套餐")
		}
	} else if in.Kind == "credit" {
		if in.Amount <= 0 || in.Amount > commerceMaxCents || in.Plan != "" || in.PlanVersion != 0 || in.Days != 0 || in.PeriodDays != 0 || in.Quantity != 0 {
			return c, problem(422, "余额码额度无效或同时指定了套餐")
		}
		return c, nil
	} else if in.Kind != "subscription" || !commerceKey.MatchString(in.Plan) || in.Amount != 0 {
		return c, problem(422, "请选择兑换套餐")
	}
	plan, e := salePlan(tx, in.Plan)
	if e != nil {
		return c, e
	}
	var enabled bool
	if err := tx.QueryRow("SELECT enabled FROM commerce_plans WHERE id=?", plan.ID).Scan(&enabled); err != nil {
		return c, err
	}
	if !enabled || in.PlanVersion != plan.Revision {
		return c, problem(409, "套餐已更新或停用，请重新选择")
	}
	if in.Kind == "discount" {
		c.Plan, c.PlanName, c.Version = plan.ID, plan.Name, plan.Revision
		return c, nil
	}
	term := commerceTerm{PeriodDays: in.Days, Quantity: 1, Days: in.Days}
	if in.Days != 0 {
		if in.Days < 1 || in.Days > 3650 || in.Quantity != 0 || in.PeriodDays != 0 {
			return c, problem(422, "请只填写兑换天数或套餐周期")
		}
	} else {
		if in.PeriodDays <= 0 || in.Quantity <= 0 {
			return c, problem(422, "请选择套餐周期和数量")
		}
		price := plan.Price
		for _, option := range plan.Periods {
			if option.Days == in.PeriodDays && option.Price != nil {
				price = *option.Price
			}
		}
		standard, err := plan.term(commerceSelection{PeriodDays: &in.PeriodDays, Quantity: &in.Quantity, UnitPrice: &price})
		if err != nil {
			return c, err
		}
		term = *standard
		term.UnitPrice, term.Subtotal = 0, 0
	}
	c.Plan, c.PlanName, c.Version, c.Term = plan.ID, plan.Name, plan.Revision, &term
	return c, nil
}

func issueVouchers(tx *sql.Tx, in voucherRequest, now time.Time) (voucherReceipt, error) {
	var out voucherReceipt
	if !commerceKey.MatchString(in.Key) || len(in.Codes) > 500 {
		return out, problem(422, "请核对生成请求和数量")
	}
	key := "commerce/code-batch/" + identity.Hash(in.Key)
	digest := paymentFingerprint(in)
	var old voucherBatch
	if e := persist.Load(tx, key, &old); e == nil {
		if !identity.Matches(old.RequestHash, digest) {
			return out, problem(409, "请求编号已用于其他批次")
		}
		return voucherReceipt{Policy: old.Policy, Count: old.Count, Replayed: true}, nil
	} else if !errors.Is(e, sql.ErrNoRows) {
		return out, e
	}
	spec, e := in.policy(tx, now)
	if e != nil {
		return out, e
	}
	out.Policy, out.Count = spec, in.Count
	seen := map[string]bool{}
	for i := range in.Count {
		raw := identity.Random()
		if len(in.Codes) != 0 {
			raw = in.Codes[i]
		}
		if !commerceKey.MatchString(raw) || raw[0] == '-' || seen[raw] {
			return out, problem(422, "券码须为 12–96 个英文字母、数字、下划线或短横线，不能以短横线开头或重复")
		}
		seen[raw] = true
		var c commerceCode
		hash := identity.Hash(raw)
		if e = tx.QueryRow("SELECT id,kind,amount,remaining,expires,created FROM commerce_codes WHERE digest=?", hash).Scan(c.fields()...); e == nil {
			return out, problem(409, "批次包含已存在的券码，未生成或覆盖任何记录")
		} else if !errors.Is(e, sql.ErrNoRows) {
			return out, e
		}
		id := identity.Random()
		if _, e = tx.Exec("INSERT INTO commerce_codes VALUES(?,?,?,?,?,?,?)", id, hash, in.Kind, in.Amount, max(1, in.Uses), in.Expires, now.Unix()); e != nil {
			return out, e
		}
		if e = persist.Save(tx, "commerce/code-policy/"+id, spec); e != nil {
			return out, e
		}
		out.Codes = append(out.Codes, raw)
	}
	if e = persist.Save(tx, key, voucherBatch{Policy: spec, Count: in.Count, RequestHash: digest}); e != nil {
		return out, e
	}
	return out, audit(tx, "admin", "voucher_issue", spec.Batch+"/"+in.Kind+"/"+strconv.Itoa(in.Count))
}

func loadVoucher(db persist.DB, id string) (voucherPolicy, error) {
	var policy voucherPolicy
	err := persist.Load(db, "commerce/code-policy/"+id, &policy)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return policy, err
}
func activeVoucher(db persist.DB, id string) error {
	p, e := loadVoucher(db, id)
	if e != nil {
		return e
	}
	if p.Starts > time.Now().Unix() {
		return problem(409, "券码尚未生效")
	}
	return nil
}
func findVoucher(tx *sql.Tx, raw string) (commerceCode, voucherPolicy, error) {
	var c commerceCode
	if !commerceKey.MatchString(raw) {
		return c, voucherPolicy{}, problem(422, "请检查兑换码")
	}
	if e := tx.QueryRow("SELECT id,kind,amount,remaining,expires,created FROM commerce_codes WHERE digest=?", identity.Hash(raw)).Scan(c.fields()...); e != nil {
		return c, voucherPolicy{}, problem(409, "券码无效、过期或已用完")
	}
	policy, e := loadVoucher(tx, c.ID)
	return c, policy, e
}

func voucherList(tx *sql.Tx, r *http.Request) (any, error) {
	q := r.URL.Query()
	batch, filter, kind := q.Get("batch"), q.Get("state"), q.Get("kind")
	if !slices.Contains([]string{"", "scheduled", "active", "revoked", "expired", "used"}, filter) || !slices.Contains([]string{"", "credit", "discount", "subscription"}, kind) || batch != "" && !commerceKey.MatchString(batch) {
		return nil, problem(400, "请核对批次、类型或状态")
	}
	created := int64(1 << 62)
	id := ""
	if cursor := q.Get("before"); cursor != "" {
		stamp, prior, ok := strings.Cut(cursor, ".")
		n, e := strconv.ParseInt(stamp, 10, 64)
		if !ok || e != nil || n < 1 || !commerceKey.MatchString(prior) {
			return nil, problem(400, "分页位置已失效")
		}
		created, id = n, prior
	}
	now := time.Now().Unix()
	items := []voucherItem{}
	next := ""
	rows, e := tx.Query("SELECT id,kind,amount,remaining,expires,created FROM commerce_codes WHERE created<? OR (created=? AND id<?) ORDER BY created DESC,id DESC LIMIT 512", created, created, id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var codes []commerceCode
	for rows.Next() {
		var c commerceCode
		if e = rows.Scan(c.fields()...); e != nil {
			return nil, e
		}
		codes = append(codes, c)
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	for index, c := range codes {
		policy, e := loadVoucher(tx, c.ID)
		if e != nil {
			return nil, e
		}
		state := c.status(policy, now)
		if (filter == "" || filter == state) && (kind == "" || kind == c.Kind) && (batch == "" || batch == policy.Batch) {
			items = append(items, voucherItem{commerceCode: c, Policy: policy, State: state})
		}
		if len(items) >= 100 || index == 511 {
			if index+1 < len(codes) || len(codes) == 512 {
				next = strconv.FormatInt(c.Created, 10) + "." + c.ID
			}
			break
		}
	}
	return map[string]any{"items": items, "before": next}, nil
}

type voucherPreview struct {
	Kind    string `json:"kind"`
	Amount  int64  `json:"amount,omitempty"`
	Plan    string `json:"plan,omitempty"`
	Days    int    `json:"days,omitempty"`
	Renewal bool   `json:"renewal,omitempty"`
	Version string `json:"subscription_version,omitempty"`
}

func previewVoucher(tx *sql.Tx, user, raw string) (voucherPreview, error) {
	var result voucherPreview
	code, policy, err := findVoucher(tx, raw)
	if err != nil {
		return result, err
	}
	now := time.Now().UTC()
	if code.status(policy, now.Unix()) != "active" {
		return result, problem(409, "该券码尚未生效、已用完或已失效")
	}
	if code.Kind == "discount" {
		return result, problem(422, "请在购买套餐时使用抵扣码")
	}
	var count int
	if err = tx.QueryRow("SELECT count(*) FROM commerce_code_uses WHERE coupon=? AND account=?", code.ID, user).Scan(&count); err != nil {
		return result, err
	}
	if count != 0 {
		return result, problem(409, "该账号已使用此券")
	}
	result.Kind, result.Amount = code.Kind, code.Amount
	if code.Kind == "credit" {
		return result, nil
	}
	if code.Kind != "subscription" || policy.Term == nil {
		return result, problem(409, "券码配置不完整，请联系管理员")
	}
	plan, err := salePlan(tx, policy.Plan)
	if err != nil {
		return result, err
	}
	sid, until, version, err := readSubscription(tx, user, policy.Plan)
	if err != nil {
		return result, err
	}
	permission, err := plan.permission(tx, user, sid, until, now.Unix())
	if err != nil {
		return result, err
	}
	if !permission.Allowed || plan.Revision != policy.Version {
		return result, problem(409, "当前账户无法兑换此套餐，请核对授权和套餐版本")
	}
	result.Plan, result.Days, result.Renewal, result.Version = policy.PlanName, policy.Term.Days, until > 0, version
	return result, nil
}

// A new request key may retry a compensated failure, while a committed use
// of this code by this customer always resolves to the original order.
func redeemVoucher(tx *sql.Tx, user, raw, key, expected string) (any, error) {
	code, policy, err := findVoucher(tx, raw)
	if err != nil {
		return nil, err
	}
	if code.Kind == "credit" {
		return map[string]string{"kind": "credit"}, commerceRedeem(tx, user, raw)
	}
	if code.Kind != "subscription" || policy.Term == nil {
		return nil, problem(422, "请使用余额码或套餐兑换码")
	}
	if key == "" {
		key = identity.Hash("voucher/" + code.ID)
	}
	if !commerceKey.MatchString(key) {
		return nil, problem(400, "请求编号无效")
	}
	ref := identity.Hash("voucher/" + user + "/" + key)
	digest := identity.Hash("subscription/" + code.ID)
	prior, stored, e := commerceLookupOrder(tx, ref)
	if e == nil {
		if prior.Account != user || prior.Kind != "redeem" || stored != digest {
			return nil, problem(409, "请求编号已用于另一笔兑换")
		}
		prior.Term = policy.Term
		return prior, nil
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return nil, e
	}
	var used string
	if e = tx.QueryRow("SELECT ref FROM commerce_code_uses WHERE coupon=? AND account=?", code.ID, user).Scan(&used); e == nil {
		prior, stored, e = commerceLookupOrder(tx, used)
		if e != nil || prior.Account != user || prior.Kind != "redeem" || stored != digest {
			return nil, problem(409, "此券已使用，请核对原订单")
		}
		prior.Term = policy.Term
		return prior, nil
	} else if !errors.Is(e, sql.ErrNoRows) {
		return nil, e
	}
	now := time.Now().UTC()
	if code.status(policy, now.Unix()) != "active" {
		return nil, problem(409, "该券码尚未生效、已用完或已失效")
	}
	if ok, e := tgEnabled(tx, user); e != nil || !ok {
		return nil, problem(403, "账户不可用")
	}
	running, e := active(tx)
	if e != nil {
		return nil, e
	}
	if running.Job.ID != "" {
		return nil, problem(409, "其他变更尚未结束，请稍后重试")
	}
	if e = availableSubscription(tx, user, policy.Plan); e != nil {
		return nil, e
	}
	plan, e := salePlan(tx, policy.Plan)
	if e != nil {
		return nil, e
	}
	if plan.Revision != policy.Version {
		return nil, problem(409, "当前套餐版本与发码时不同，请联系管理员核对")
	}
	cur, e := current(tx)
	if e != nil {
		return nil, e
	}
	sid, until, version, e := readSubscription(tx, user, policy.Plan)
	if e != nil {
		return nil, e
	}
	if expected != "" && expected != version {
		return nil, problem(409, "原订阅已变化，请重新核对")
	}
	plan, e = authorizedProduct(tx, cur, user, plan, sid, until, "redeem", now)
	if e != nil {
		return nil, e
	}
	svc, e := subscriptionService(tx, cur, plan, user, sid, until, "redeem")
	if e != nil {
		return nil, e
	}
	through := time.Unix(max(now.Unix(), until), 0).UTC().AddDate(0, 0, policy.Term.Days)
	if through.After(now.AddDate(25, 0, 0)) {
		return nil, problem(422, "累计期限过长")
	}
	o := commerceOrder{ID: ref, Kind: "redeem", Account: user, Plan: plan.ID, Term: policy.Term, Service: svc.ID, State: "pending", Created: now.Unix(), Expires: through.Unix()}
	if e = plan.reserve(tx, o, until, now.Unix()); e != nil {
		return nil, e
	}
	if _, e = commerceUseCode(tx, user, raw, "subscription", ref); e != nil {
		return nil, e
	}
	if plan.Self == nil {
		svc = applyFixedTerm(svc, plan, o.Expires)
	}
	return provisionSubscription(tx, cur, plan, o, svc, renewalQuote{}, until, now, digest, false)
}

func (s *Server) commerceBotRedeem(tx *sql.Tx, user, raw, key string) (any, error) {
	if !s.appEnabled("bots") || !s.appEnabled("commerce") {
		return nil, problem(403, "私聊兑换未启用")
	}
	if ok, e := tgEnabled(tx, user); e != nil || !ok {
		return nil, problem(403, "账户不可用")
	}
	result, err := redeemVoucher(tx, user, raw, key, "")
	if err != nil {
		return nil, err
	}
	return result, audit(tx, "portal:"+user, "bot_redeem", user)
}

func init() {
	register(module{App: "commerce", Routes: func(s *Server, mux *http.ServeMux) {
		mux.HandleFunc("POST /api/v2/portal/codes/discount", s.discountPreview)
		s.adminRoute(mux, "GET /commerce/codes", func(r *http.Request) (any, error) {
			var out any
			err := s.db.Update(func(tx *sql.Tx) error { var err error; out, err = voucherList(tx, r); return err })
			return out, err
		})
		s.adminRoute(mux, "POST /commerce/codes/issue", func(r *http.Request) (any, error) {
			var req voucherRequest
			if err := decode(r, &req); err != nil {
				return nil, err
			}
			var out voucherReceipt
			err := s.db.Update(func(tx *sql.Tx) error { var err error; out, err = issueVouchers(tx, req, time.Now().UTC()); return err })
			return out, err
		})
		s.adminRoute(mux, "POST /commerce/codes/revoke", func(r *http.Request) (any, error) {
			var in struct {
				IDs     []string `json:"ids"`
				Confirm bool     `json:"confirm"`
				Key     string   `json:"key"`
			}
			if e := decode(r, &in); e != nil {
				return nil, e
			}
			if !in.Confirm || len(in.IDs) < 1 || len(in.IDs) > 500 || !commerceKey.MatchString(in.Key) {
				return nil, problem(400, "请确认撤销 1–500 个券码")
			}
			slices.Sort(in.IDs)
			return nil, s.db.Update(func(tx *sql.Tx) error {
				key := "commerce/code-revoke/" + identity.Hash(in.Key)
				var digest string
				if err := persist.Load(tx, key, &digest); err == nil {
					if digest != paymentFingerprint(in.IDs) {
						return problem(409, "重复请求内容已变化")
					}
					return nil
				} else if !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				for i, id := range in.IDs {
					if !commerceKey.MatchString(id) || i > 0 && in.IDs[i-1] == id {
						return problem(422, "券码编号无效或重复")
					}
					var c commerceCode
					if err := tx.QueryRow("SELECT id,kind,amount,remaining,expires,created FROM commerce_codes WHERE id=?", id).Scan(c.fields()...); err != nil {
						return err
					}
					if _, err := tx.Exec("UPDATE commerce_codes SET expires=0 WHERE id=?", id); err != nil {
						return err
					}
					if err := audit(tx, "admin", "voucher_revoke", id); err != nil {
						return err
					}
				}
				return persist.Save(tx, key, paymentFingerprint(in.IDs))
			})
		})
		mux.HandleFunc("POST /api/v2/portal/codes/preview", func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				Account string `json:"account"`
				Coupon  string `json:"coupon"`
			}
			if err := portalJSON(w, r, &in); err != nil {
				write(w, nil, err)
				return
			}
			var preview voucherPreview
			err := s.db.Update(func(tx *sql.Tx) error {
				user, e := commercePrincipal(tx, r)
				if e != nil {
					return e
				}
				if user != in.Account {
					return problem(401, "登录状态已变更")
				}
				if !s.portalAuth.allow("redeem/"+user, 24, time.Minute) {
					return problem(429, "兑换尝试过于频繁")
				}
				preview, e = previewVoucher(tx, user, in.Coupon)
				return e
			})
			write(w, preview, err)
		})
	}})
}
