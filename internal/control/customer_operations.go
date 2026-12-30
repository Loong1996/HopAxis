package control

import (
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/pquerna/otp/totp"
)

type customerReview struct {
	directoryCustomer
	Revision string        `json:"revision"`
	MFA      bool          `json:"mfa"`
	Verified bool          `json:"verified"`
	Staff    *staffProfile `json:"staff,omitempty"`
	Mail     bool          `json:"mail"`
	Blockers []string      `json:"blockers"`
}

func linkedStaff(db persist.DB, id string) (*staffProfile, error) {
	users, err := readStaff(db)
	if err != nil {
		return nil, err
	}
	var linked *staffProfile
	for name, a := range users {
		if a.Profile.Customer == id {
			if linked != nil || a.Profile.Username != name || !validStaffName(name) {
				return nil, problem(409, "管理员关联异常，请先核对")
			}
			linked = &a.Profile
		}
	}
	return linked, nil
}

func reviewedCustomer(tx *sql.Tx, id string) (customerReview, error) {
	var v customerReview
	var err error
	if v.directoryCustomer, err = customerByID(tx, id); err != nil {
		return v, err
	}
	if v.Verified, err = verifiedEmail(tx, id, v.Email); err != nil {
		return v, err
	}
	if v.Staff, err = linkedStaff(tx, id); err != nil {
		return v, err
	}
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM portal_totp WHERE account=?)", id).Scan(&v.MFA); err != nil {
		return v, err
	}
	var generation string
	if err = tgLoad(tx, "commerce/security/"+id, &generation); err != nil {
		return v, err
	}
	v.Revision = identity.Hash(fmt.Sprintf("%s/%s/%t/%t/%t/%s/%v", id, v.Email, v.Enabled, v.Verified, v.MFA, generation, v.Staff))
	return v, nil
}

func (s *Server) customerDetails(r *http.Request) (any, error) {
	id := r.URL.Query().Get("account")
	if !commerceKey.MatchString(id) {
		return nil, problem(422, "请指定客户 ID")
	}
	var v customerReview
	err := s.db.Update(func(tx *sql.Tx) error {
		var e error
		if v, e = reviewedCustomer(tx, id); e != nil {
			return e
		}
		if !v.Enabled {
			v.Blockers, e = closureBlockers(tx, v)
		}
		return e
	})
	v.Mail = s.authMailAvailable()
	return v, err
}

const customerRelations = `SELECT EXISTS(SELECT 1 FROM commerce_ledger WHERE account=?),
 EXISTS(SELECT 1 FROM commerce_orders WHERE account=?),
 EXISTS(SELECT 1 FROM commerce_withdrawals WHERE account=?),
 EXISTS(SELECT 1 FROM pay_orders WHERE account=?),
 EXISTS(SELECT 1 FROM commerce_code_uses WHERE account=?),
 EXISTS(SELECT 1 FROM commerce_grants WHERE account=?),
 EXISTS(SELECT 1 FROM commerce_subscriptions WHERE account=?),
 EXISTS(SELECT 1 FROM commerce_tickets WHERE account=?),
 EXISTS(SELECT 1 FROM commerce_accounts WHERE sponsor=?)`
const customerOtherRefs = `SELECT EXISTS(SELECT 1 FROM kv WHERE k NOT IN (?,?,?,?,?)
 AND (instr(k,?)>0 OR instr(CAST(v AS TEXT),?)>0))`

func customerPrivateKeys(id string) []string {
	return []string{customerProfileKey + id, customerAvatarKey + id, verifiedEmailKey(id), "commerce/security/" + id, customerMailKey + id}
}

// No cascading business deletes. A historical payment, a commission, a
// pending order and an unidentified module reference all require retention.
func closureBlockers(tx *sql.Tx, v customerReview) ([]string, error) {
	id := v.ID
	blocked := []string{}
	if v.Enabled {
		blocked = append(blocked, "尚未清退")
	}
	if v.Cents != 0 {
		blocked = append(blocked, "账户余额")
	}
	if v.Staff != nil {
		blocked = append(blocked, "管理授权")
	}
	var ledger, orders, withdraw, pay, uses, grants, subs, tickets, invited bool
	if err := tx.QueryRow(customerRelations, id, id, id, id, id, id, id, id, id).Scan(&ledger, &orders, &withdraw, &pay, &uses, &grants, &subs, &tickets, &invited); err != nil {
		return nil, err
	}
	if ledger || orders || withdraw || pay || uses {
		blocked = append(blocked, "流水、订单、提现、支付或券码记录")
	}
	if grants || subs {
		blocked = append(blocked, "套餐授权或订阅")
	}
	if tickets {
		blocked = append(blocked, "工单")
	}
	if invited {
		blocked = append(blocked, "受邀客户")
	}
	var mail customerMailHistory
	if err := tgLoad(tx, customerMailKey+id, &mail); err != nil {
		return nil, err
	}
	for _, m := range mail {
		if m.State == "pending" && m.At > time.Now().Unix()-300 {
			blocked = append(blocked, "邮件正在投递")
			break
		}
	}
	keys := customerPrivateKeys(id)
	var referenced bool
	if err := tx.QueryRow(customerOtherRefs, keys[0], keys[1], keys[2], keys[3], keys[4], id, id).Scan(&referenced); err != nil {
		return nil, err
	}
	if referenced {
		blocked = append(blocked, "仍有模块引用（授权、机器人绑定、推广或其他记录）")
	}
	return blocked, nil
}

func closeCustomer(tx *sql.Tx, v customerReview) error {
	blocked, err := closureBlockers(tx, v)
	if err != nil {
		return err
	}
	if len(blocked) != 0 {
		return problem(409, "不能销户，请保留停用状态。"+strings.Join(blocked, "、"))
	}
	for _, key := range customerPrivateKeys(v.ID) {
		if _, err = tx.Exec("DELETE FROM kv WHERE k=?", key); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("DELETE FROM commerce_sessions WHERE account=?", v.ID); err != nil {
		return err
	}
	// Only external_links and portal_totp have ON DELETE CASCADE.
	res, err := tx.Exec("DELETE FROM commerce_accounts WHERE id=? AND enabled=0 AND cents=0", v.ID)
	if err != nil {
		return err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return problem(409, "账户状态已变更")
	}
	return nil
}

type customerCommand struct {
	botCredentialsCheck
	Account     string `json:"account"`
	Revision    string `json:"revision"`
	Action      string `json:"action"`
	Reason      string `json:"reason"`
	Username    string `json:"username"`
	Role        string `json:"role"`
	NewPassword string `json:"new_password"`
	Email       string `json:"email"`
}

type customerResult struct {
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Secret   string `json:"secret,omitempty"`
}

// The customer has no path to management through a portal cookie. Promotion
// creates a separate staff login with its own password, TOTP and limited role.
func (s *Server) customerOperation(r *http.Request) (any, error) {
	var in customerCommand
	r.Body = http.MaxBytesReader(nil, r.Body, 8192)
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if !commerceKey.MatchString(in.Account) || in.Revision == "" || in.Reason == "" || !profileText(in.Reason, 160) {
		return nil, problem(422, "请核对账户并填写 160 字以内操作原因")
	}
	var result customerResult
	var hash []byte
	var err error
	switch in.Action {
	case "promote":
		if !validStaffName(in.Username) || (in.Role != "observer" && in.Role != "auditor") {
			return nil, problem(422, "请核对子管理员名和只读角色")
		}
		result.Password = identity.Random()
		hash, err = commercePass(result.Password)
	case "password":
		hash, err = commercePass(in.NewPassword)
	case "remove_mfa", "demote", "offboard", "delete":
	default:
		return nil, problem(422, "未知客户操作")
	}
	if err != nil {
		return nil, err
	}
	err = s.botAuthenticate(r, in.botCredentialsCheck, func(tx *sql.Tx, _ string) error {
		v, e := reviewedCustomer(tx, in.Account)
		if e != nil {
			return e
		}
		if !identity.Matches(v.Revision, in.Revision) {
			return problem(409, "账户状态已变化，请重新核对")
		}
		detail := v.ID
		switch in.Action {
		case "promote":
			if !v.Enabled || v.Staff != nil {
				return problem(409, "仅可授权已启用且尚无管理身份的客户")
			}
			users, e := readStaff(tx)
			if e != nil {
				return e
			}
			if _, ok := users[in.Username]; ok || len(users) >= 256 {
				return problem(409, "子管理员名已存在或数量已达上限")
			}
			key, e := totp.Generate(totp.GenerateOpts{Issuer: "HopAxis", AccountName: in.Username})
			if e != nil {
				return e
			}
			result.Secret = key.Secret()
			result.Username = in.Username
			a := staffAccount{Hash: hash, Secret: result.Secret, Profile: staffProfile{Customer: v.ID, Username: in.Username, MFA: true, Version: time.Now().UnixMilli()}}
			if e = (staffGrant{Role: in.Role}).apply(tx, &a); e != nil {
				return e
			}
			users[in.Username] = a
			if e = persist.Save(tx, staffKey, users); e != nil {
				return e
			}
			detail += " staff=" + in.Username + " role=" + in.Role
		case "demote", "offboard":
			if v.Staff == nil && in.Action == "demote" {
				return problem(409, "未关联管理身份")
			}
			if v.Staff != nil {
				name := v.Staff.Username
				users, e := readStaff(tx)
				if e != nil {
					return e
				}
				delete(users, name)
				if e = persist.Save(tx, staffKey, users); e != nil {
					return e
				}
				// botAuthenticate holds s.mu until the database transaction completes.
				s.revokeStaffSessions(name)
				detail += " staff=" + name + " role=" + v.Staff.Role
			}
			if in.Action == "offboard" {
				if _, e = tx.Exec("UPDATE commerce_accounts SET enabled=? WHERE id=?", false, v.ID); e != nil {
					return e
				}
			}
		case "password":
			if _, e = tx.Exec("UPDATE commerce_accounts SET password=? WHERE id=?", hash, v.ID); e != nil {
				return e
			}
		case "remove_mfa":
			if !v.MFA {
				return problem(409, "客户未启用两步验证")
			}
			if _, e = tx.Exec("DELETE FROM portal_totp WHERE account=?", v.ID); e != nil {
				return e
			}
		case "delete":
			if in.Email != v.Email {
				return problem(409, "请核对销户邮箱")
			}
			if e = closeCustomer(tx, v); e != nil {
				return e
			}
		}
		switch in.Action {
		case "offboard", "password", "remove_mfa":
			if _, e = tx.Exec("DELETE FROM commerce_sessions WHERE account=?", v.ID); e != nil {
				return e
			}
			if e = bumpSecurity(tx, v.ID); e != nil {
				return e
			}
		}
		return audit(tx, "admin", "customer_"+in.Action, detail+" "+in.Reason+staffSource(r))
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
