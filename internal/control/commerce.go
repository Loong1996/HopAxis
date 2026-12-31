package control

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"golang.org/x/crypto/bcrypt"
)

// Credits, debit reservations and settlement records share one SQLite transaction.
// Money is integer CNY fen. Only the gateway can translate verified provider events
// into credits; neither browser redirects nor order status queries touch money.
const commerceSchema = `
CREATE TABLE IF NOT EXISTS commerce_accounts(
 id TEXT PRIMARY KEY,email TEXT NOT NULL UNIQUE, password BLOB NOT NULL,
 enabled INTEGER NOT NULL CHECK(enabled IN (0,1)), invite TEXT NOT NULL UNIQUE,
 sponsor TEXT REFERENCES commerce_accounts(id), cents INTEGER NOT NULL DEFAULT 0 CHECK(cents>=0),
 created INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS commerce_sessions(
 digest TEXT PRIMARY KEY,account TEXT NOT NULL REFERENCES commerce_accounts(id),expires INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS commerce_login ON commerce_sessions(account,expires);
CREATE TABLE IF NOT EXISTS commerce_plans(id TEXT PRIMARY KEY, enabled INTEGER NOT NULL, body BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS commerce_grants(
 account TEXT NOT NULL REFERENCES commerce_accounts(id),plan TEXT NOT NULL REFERENCES commerce_plans(id),PRIMARY KEY(account,plan));
CREATE TABLE IF NOT EXISTS commerce_ledger(
 seq INTEGER PRIMARY KEY,ref TEXT NOT NULL UNIQUE,account TEXT NOT NULL REFERENCES commerce_accounts(id),
 kind TEXT NOT NULL,delta INTEGER NOT NULL, balance INTEGER NOT NULL,note TEXT NOT NULL,at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS commerce_ledger_account ON commerce_ledger(account,seq);
CREATE TABLE IF NOT EXISTS commerce_codes(
 id TEXT PRIMARY KEY,digest TEXT NOT NULL UNIQUE,kind TEXT NOT NULL,amount INTEGER NOT NULL,
 remaining INTEGER NOT NULL,expires INTEGER NOT NULL,created INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS commerce_code_uses(
 coupon TEXT NOT NULL REFERENCES commerce_codes(id),account TEXT NOT NULL REFERENCES commerce_accounts(id),
 ref TEXT NOT NULL UNIQUE,PRIMARY KEY(coupon,account));
CREATE TABLE IF NOT EXISTS commerce_subscriptions(
 account TEXT NOT NULL REFERENCES commerce_accounts(id),plan TEXT NOT NULL REFERENCES commerce_plans(id),
 service TEXT NOT NULL UNIQUE,expires INTEGER NOT NULL,PRIMARY KEY(account,plan));
CREATE TABLE IF NOT EXISTS commerce_orders(
 id TEXT PRIMARY KEY,digest TEXT NOT NULL,account TEXT NOT NULL REFERENCES commerce_accounts(id),
 plan TEXT NOT NULL REFERENCES commerce_plans(id),service TEXT NOT NULL,kind TEXT NOT NULL,charged INTEGER NOT NULL,
 expires INTEGER NOT NULL,created INTEGER NOT NULL,state TEXT NOT NULL,commission INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS commerce_orders_state ON commerce_orders(state,created);
CREATE TABLE IF NOT EXISTS commerce_tickets(
 id TEXT PRIMARY KEY,account TEXT NOT NULL REFERENCES commerce_accounts(id),subject TEXT NOT NULL,
 state TEXT NOT NULL,updated INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS commerce_replies(
 seq INTEGER PRIMARY KEY,ticket TEXT NOT NULL REFERENCES commerce_tickets(id),actor TEXT NOT NULL,
 body TEXT NOT NULL,at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS commerce_messages ON commerce_replies(ticket,seq);
CREATE TABLE IF NOT EXISTS commerce_withdrawals(
 id TEXT PRIMARY KEY,account TEXT NOT NULL REFERENCES commerce_accounts(id),amount INTEGER NOT NULL,
 state TEXT NOT NULL,created INTEGER NOT NULL,updated INTEGER NOT NULL);
`

func init() {
	register(module{App: "commerce", Schema: commerceSchema, Routes: (*Server).commerceRoutes, Run: func(ctx context.Context, s *Server) {
		tick := time.NewTicker(4 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := s.commerceReconcile(); err != nil {
					log.Printf("商城自动结算失败，稍后重试，%v", err)
				}
				if err := s.commissionMaturities(); err != nil {
					log.Print("佣金确认延后，请核对未结算记录")
				}
				if err := s.processPlanQueue(); err != nil {
					log.Print("存量套餐更新延后，请核对任务回执")
				}
				if err := s.expirePayments(time.Now().Unix()); err != nil {
					log.Print("过期支付单释放延后")
				}
				if err := s.deliverPaidBatch(); err != nil {
					log.Print("已收款权益发放延后，请检查存储和在途作业")
				}
			}
		}
	}})
}

type commerceSettings struct {
	DiscountsDisabled bool  `json:"discounts_disabled,omitempty"`
	Registration      bool  `json:"registration"`
	AffiliateBPS      int64 `json:"affiliate_bps"`
	Tickets           bool  `json:"tickets"`
	Withdrawal        bool  `json:"withdrawal"`
}

func commerceConfig(db persist.DB) (commerceSettings, error) {
	var c commerceSettings
	e := persist.Load(db, "commerce-config", &c)
	if errors.Is(e, sql.ErrNoRows) {
		return c, nil
	}
	return c, e
}

const commerceMaxCents int64 = 100_000_000_000

var commerceKey = regexp.MustCompile(`^[a-zA-Z0-9_-]{12,96}$`)

func commerceText(s string, limit int) bool {
	return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= limit && !strings.ContainsRune(s, 0)
}
func commerceEmail(s string) (string, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	a, e := mail.ParseAddress(s)
	if e != nil || a.Address != s || len(s) > 254 {
		return "", problem(422, "请填写有效的邮箱地址")
	}
	return s, nil
}

func commercePass(pass string) ([]byte, error) {
	if len(pass) < 12 || len(pass) > 72 || strings.TrimSpace(pass) == "" {
		return nil, problem(422, "密码长度需为 12–72 字节")
	}
	return bcrypt.GenerateFromPassword([]byte(pass), 12)
}
func commerceCreate(tx *sql.Tx, email string, password []byte, invite string) (string, error) {
	sponsor, err := registrationSponsor(tx, invite)
	if err != nil {
		return "", err
	}
	var count int
	if e := tx.QueryRow("SELECT count(*) FROM commerce_accounts WHERE email=?", email).Scan(&count); e != nil {
		return "", e
	}
	if count != 0 {
		return "", problem(409, "该邮箱无法用于注册")
	}
	id := identity.Random()
	_, e := tx.Exec("INSERT INTO commerce_accounts(id,email,password,enabled,invite,sponsor,created) VALUES(?,?,?,1,?,?,?)", id, email, password, identity.Random(), sponsor, time.Now().Unix())
	return id, e
}

func commerceMove(tx *sql.Tx, account, ref, kind, note string, delta int64) error {
	if delta < -commerceMaxCents || delta > commerceMaxCents || len(ref) > 300 || account == "" || ref == "" {
		return problem(422, "金额或流水标识无效")
	}
	var prevAccount, prevKind, prevNote string
	var prev int64
	e := tx.QueryRow("SELECT account,delta,kind,note FROM commerce_ledger WHERE ref=?", ref).Scan(&prevAccount, &prev, &prevKind, &prevNote)
	if e == nil {
		if prevAccount != account || prev != delta || prevKind != kind || prevNote != note {
			return problem(409, "重复流水与原记录不一致")
		}
		return nil
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	var current int64
	if e = tx.QueryRow("SELECT cents FROM commerce_accounts WHERE id=?", account).Scan(&current); e != nil {
		return e
	}
	if delta < 0 && current+delta >= 0 {
		if e := guardMeterHolds(tx, account, current+delta); e != nil {
			return e
		}
	}
	if current+delta < 0 {
		return problem(409, "可用余额不足")
	}
	if current > commerceMaxCents-delta {
		return problem(409, "账户余额将超过上限")
	}
	// A refund or a rejected withdrawal consumes its own reservation. Every
	// other credit (including a commission or an adjustment) must leave room
	// to reverse all outstanding debits. Debits can always free capacity.
	if delta > 0 && kind != "refund" && kind != "release" {
		var held int64
		if e = tx.QueryRow(`SELECT
			(SELECT COALESCE(SUM(charged),0) FROM commerce_orders WHERE account=? AND state='pending' AND kind<>'online') +
			(SELECT COALESCE(SUM(amount),0) FROM commerce_withdrawals WHERE account=? AND state='pending')`, account, account).Scan(&held); e != nil {
			return e
		}
		if held > commerceMaxCents-current-delta {
			return problem(409, "请为待结算订单和待处理提现保留退款额度")
		}
	}
	if _, e = tx.Exec("UPDATE commerce_accounts SET cents=cents+? WHERE id=?", delta, account); e != nil {
		return e
	}
	_, e = tx.Exec("INSERT INTO commerce_ledger(ref,account,kind,delta,balance,note,at) VALUES(?,?,?,?,?,?,?)", ref, account, kind, delta, current+delta, note, time.Now().Unix())
	return e
}

func commerceCredit(tx *sql.Tx, userID, provider, orderID, currency string, cents int64) error {
	if provider == "" || len(provider) > 40 || strings.ContainsAny(provider, "/\x00") || !commerceText(orderID, 200) || currency != "CNY" || cents <= 0 {
		return problem(422, "支付币种、金额或订单无效")
	}
	return commerceMove(tx, userID, "payment/"+provider+"/"+orderID, "payment", provider, cents)
}
