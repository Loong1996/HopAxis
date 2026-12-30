package control

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

type payoutView struct {
	ID        string `json:"id"`
	Account   string `json:"account"`
	State     string `json:"state"`
	Amount    int64  `json:"amount"`
	Recipient string `json:"recipient"`
	Created   int64  `json:"created"`
	Updated   int64  `json:"updated"`
	Revision  int64  `json:"revision"`
	Reason    string `json:"reason,omitempty"`
	Evidence  bool   `json:"evidence,omitempty"`
}
type commissionPayout struct {
	Item               payoutView
	Destination, Proof string
}
type commissionCommand struct {
	InviteLimit *int              `json:"invite_limit,omitempty"`
	Action      string            `json:"action"`
	Key         string            `json:"key"`
	Account     string            `json:"account"`
	ID          string            `json:"id"`
	Revision    int64             `json:"revision"`
	Amount      int64             `json:"amount"`
	BPS         *int64            `json:"bps"`
	Inherit     bool              `json:"inherit"`
	Policy      *commissionPolicy `json:"policy"`
	Recipient   string            `json:"recipient"`
	Reason      string            `json:"reason"`
	Proof       string            `json:"proof"`
	Label       string            `json:"label"`
	Code        string            `json:"code"`
	Confirm     bool              `json:"confirm"`
}
type commissionReceipt struct {
	ID       string `json:"id"`
	Action   string `json:"action"`
	Revision int64  `json:"revision"`
}
type commissionReplay struct {
	Digest  string
	Receipt commissionReceipt
}

// A separate local key protects payout instructions and the operator's
// receipt. The database contains only sealed payloads and a short suffix.
func payoutMaterial() string {
	path := os.Getenv("HOPAXIS_COMMISSION_KEY_FILE")
	if path == "" {
		return ""
	}
	info, e := os.Lstat(path)
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() != 32 {
		return ""
	}
	f, e := os.Open(path)
	if e != nil {
		return ""
	}
	defer f.Close()
	current, e := f.Stat()
	if e != nil || !os.SameFile(info, current) || current.Mode().Perm()&0077 != 0 {
		return ""
	}
	value, e := io.ReadAll(io.LimitReader(f, 33))
	defer clear(value)
	if e != nil || len(value) != 32 {
		return ""
	}
	return string(value)
}
func payoutScope(v payoutView, purpose string) string {
	return "commission/v1/" + v.Account + "/" + v.ID + "/" + strconv.FormatInt(v.Amount, 10) + "/" + purpose
}
func payoutText(value string, max int) bool {
	return commerceText(value, max) && len([]rune(value)) >= 6 && strings.TrimSpace(value) == value && strings.IndexFunc(value, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf) }) < 0
}
func payoutRecipient(ctx string, v payoutView, encrypted string) (string, error) {
	text, e := identity.OpenMaterial(ctx, payoutScope(v, "destination"), encrypted)
	if e != nil {
		return "", problem(409, "收款信息不可用，请核对原本机提现密钥")
	}
	return text, nil
}
func (c commissionCommand) digest(root string) string {
	c.Code = ""
	if c.Proof == "" && c.Recipient == "" {
		return paymentFingerprint(c)
	}
	mac := hmac.New(sha256.New, []byte(root))
	mac.Write([]byte("commission/request/v1\x00"))
	payload, _ := json.Marshal(c)
	defer clear(payload)
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}
func commissionCash(tx *sql.Tx, account string, c commissionCommand, id string, root string, now int64) (commissionReceipt, error) {
	receipt := commissionReceipt{ID: id, Action: c.Action}
	p, e := commissionTermsFor(tx)
	if e != nil {
		return receipt, e
	}
	if c.Action == "transfer" && !p.Transfer || c.Action == "withdraw" && (!p.Withdraw || root == "") {
		return receipt, problem(409, "此结算方式未开启或本机提现密钥不可用")
	}
	w, e := commissionWalletFor(tx, account)
	if e != nil {
		return receipt, e
	}
	if w.Sequence != c.Revision {
		return receipt, problem(409, "可用佣金已变化，请刷新后重新确认")
	}
	if c.Amount < 1 || c.Amount > commerceMaxCents || c.Amount > w.Available || c.Action == "withdraw" && c.Amount < p.Minimum {
		return receipt, problem(409, "可用佣金不足或未达到最低提现额")
	}
	if e = requireFactor(tx, account, c.Code); e != nil {
		return receipt, e
	}
	move := commissionMove{Account: account, Action: c.Action, Reference: c.Action + "/" + id, Created: now, Amount: c.Amount, Available: -c.Amount}
	if c.Action == "transfer" {
		if e = commerceMove(tx, account, "commission-transfer/"+id, "commission_transfer", "推广佣金转余额", c.Amount); e != nil {
			return receipt, e
		}
	} else {
		if !payoutText(c.Recipient, 240) {
			return receipt, problem(422, "请填写 6–240 个字符的完整收款方式与收款账号")
		}
		if c.Proof != "" {
			return receipt, problem(400, "打款凭证仅限管理员记录")
		}
		name := []rune(c.Recipient)
		item := payoutView{ID: id, Account: account, State: "requested", Amount: c.Amount, Recipient: "•••• " + string(name[len(name)-3:]), Created: now, Updated: now, Revision: 1}
		sealed, err := identity.SealMaterial(root, payoutScope(item, "destination"), c.Recipient)
		if err != nil {
			return receipt, problem(409, "本机无法保护收款信息")
		}
		if e = persist.Save(tx, commissionCaseKey(id), commissionPayout{Item: item, Destination: sealed}); e != nil {
			return receipt, e
		}
		move.Reserved, move.Payout = c.Amount, id
	}
	if e = postCommission(tx, move); e != nil {
		return receipt, e
	}
	receipt.Revision = w.Sequence + 1
	return receipt, audit(tx, "portal:"+account, "commission_"+c.Action, id)
}

func payoutReview(tx *sql.Tx, c commissionCommand, root string, now int64) (commissionReceipt, error) {
	receipt := commissionReceipt{ID: c.ID, Action: c.Action}
	if !commerceKey.MatchString(c.ID) {
		return receipt, problem(422, "请确认提现申请编号")
	}
	var stored commissionPayout
	if e := persist.Load(tx, commissionCaseKey(c.ID), &stored); e != nil {
		return receipt, e
	}
	v := &stored.Item
	if v.ID != c.ID || v.Revision != c.Revision || v.Account != c.Account || v.Amount != c.Amount || !commerceKey.MatchString(v.Account) {
		return receipt, problem(409, "提现申请已变化，请核实账号和金额")
	}
	if v.State != "requested" && v.State != "approved" {
		return receipt, problem(409, "该提现申请已完成处理")
	}
	move := commissionMove{Account: v.Account, Payout: c.ID, Action: c.Action, Amount: v.Amount, Created: now, Reference: c.Action + "/" + v.ID}
	switch c.Action {
	case "approve":
		if v.State != "requested" {
			return receipt, problem(409, "请勿重复审核")
		}
		if _, e := payoutRecipient(root, *v, stored.Destination); e != nil {
			return receipt, e
		}
		w, e := commissionWalletFor(tx, v.Account)
		if e != nil {
			return receipt, e
		}
		enabled, e := tgEnabled(tx, v.Account)
		if e != nil {
			return receipt, e
		}
		if !enabled || w.Reserved < v.Amount || w.Available < 0 {
			return receipt, problem(409, "账户已禁用或发生冲正，请先复核预留金额")
		}
		v.State = "approved"
	case "paid":
		if v.State != "approved" || !payoutText(c.Proof, 180) {
			return receipt, problem(422, "请先审核，再填写可供客户核对的真实打款流水号")
		}
		if _, e := payoutRecipient(root, *v, stored.Destination); e != nil {
			return receipt, e
		}
		sealed, e := identity.SealMaterial(root, payoutScope(*v, "proof"), c.Proof)
		if e != nil {
			return receipt, problem(409, "无法保存打款凭证")
		}
		probe := hmac.New(sha256.New, []byte(root))
		probe.Write([]byte("commission/proof/v1\x00" + c.Proof))
		key := commissionRoot + "proof/" + hex.EncodeToString(probe.Sum(nil))
		var prior string
		if err := persist.Load(tx, key, &prior); err == nil {
			return receipt, problem(409, "该打款凭证已用于其他申请")
		} else if !errors.Is(err, sql.ErrNoRows) {
			return receipt, err
		}
		if e = persist.Save(tx, key, v.ID); e != nil {
			return receipt, e
		}
		v.State, v.Evidence = "paid", true
		stored.Proof = sealed
		stored.Destination = ""
		move.Reserved = -v.Amount
	case "reject":
		if !commerceText(c.Reason, 160) {
			return receipt, problem(422, "请填写可告知客户的驳回原因")
		}
		v.State, v.Reason = "rejected", strings.TrimSpace(c.Reason)
		stored.Destination = ""
		move.Reserved, move.Available = -v.Amount, v.Amount
	default:
		return receipt, problem(422, "不支持的审核操作")
	}
	v.Revision++
	v.Updated = now
	receipt.Revision = v.Revision
	if e := postCommission(tx, move); e != nil {
		return receipt, e
	}
	if e := persist.Save(tx, commissionCaseKey(v.ID), stored); e != nil {
		return receipt, e
	}
	return receipt, audit(tx, "admin", "commission_"+c.Action, v.ID)
}

func inspectPayout(tx *sql.Tx, actor string, c commissionCommand, root string) (any, error) {
	if !c.Confirm || !commerceKey.MatchString(c.ID) || actor != "admin" && c.Action != "evidence" {
		return nil, problem(403, "未获授权查看此项资料")
	}
	var stored commissionPayout
	if e := persist.Load(tx, commissionCaseKey(c.ID), &stored); e != nil {
		return nil, e
	}
	v := stored.Item
	if actor != "admin" && v.Account != actor {
		return nil, problem(404, "未找到此提现记录")
	}
	if v.Revision != c.Revision || v.Account != c.Account || v.ID != c.ID {
		return nil, problem(409, "提现记录已更新")
	}
	var text string
	var e error
	if c.Action == "evidence" {
		if v.State != "paid" || stored.Proof == "" {
			return nil, problem(409, "尚未登记凭证")
		}
		text, e = identity.OpenMaterial(root, payoutScope(v, "proof"), stored.Proof)
	} else {
		if actor != "admin" || v.State != "approved" || !commerceText(c.Reason, 120) {
			return nil, problem(403, "请先审核并填写查看收款信息的用途")
		}
		text, e = payoutRecipient(root, v, stored.Destination)
	}
	if e != nil || text == "" {
		return nil, problem(409, "资料不可用，请恢复原本机提现密钥")
	}
	return map[string]string{"value": text}, audit(tx, actor, "commission_"+c.Action, c.ID)
}
