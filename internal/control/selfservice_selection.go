package control

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"math/big"
	"net"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A preview is an offer, never a reservation. Only the latest selection
// survives for each account and role. Bind the entire draft (including the
// idempotency key and both revisions) and the issuing browser session.
type selfPortReview struct {
	Digest, Token string
	Port          int
	Expires       int64
}

func (cmd selfCommand) reviewKey(admin bool) string {
	if admin {
		return "self-selection/admin/" + cmd.Account
	}
	return "self-selection/portal/" + cmd.Account
}

func (cmd selfCommand) portReview(tx *sql.Tx, r *http.Request, admin bool) (*selfPortReview, error) {
	if !slices.Contains([]string{"create", "update", "copy", "move"}, cmd.Action) {
		return nil, nil
	}
	if r == nil || cmd.Key == "" || !cmd.Preview && cmd.Ticket == "" {
		if cmd.Random || cmd.Ticket != "" || cmd.Action == "move" {
			return nil, problem(409, "请在当前会话中先预览入口并确认")
		}
		return nil, nil
	}
	session := browserHash(r, commerceCookie)
	if admin {
		session = sshSession(r)
	}
	if session == "" || !commerceKey.MatchString(cmd.Key) {
		return nil, problem(400, "请核对会话与请求标识")
	}
	draft := cmd
	draft.Preview, draft.Ticket = false, ""
	digest := memberHash([]any{session, admin, draft})
	if cmd.Ticket == "" {
		return &selfPortReview{Digest: digest}, nil
	}
	var p selfPortReview
	err := persist.Load(tx, cmd.reviewKey(admin), &p)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if p.Expires <= time.Now().Unix() || p.Digest != digest || !identity.Matches(p.Token, identity.Hash(cmd.Ticket)) {
		return nil, problem(409, "入口预览已失效或内容已变更，请重新预览")
	}
	return &p, nil
}

func (p *selfPortReview) finish(tx *sql.Tx, cmd selfCommand, admin bool, result any) error {
	if p == nil {
		return nil
	}
	if !cmd.Preview {
		return persist.Save(tx, cmd.reviewKey(admin), selfPortReview{})
	}
	out, ok := result.(map[string]any)
	port, valid := out["port"].(int)
	if !ok || !valid || port < 1 || port > 65535 {
		return problem(409, "请核对入口池或 NAT 映射")
	}
	token := identity.Random()
	p.Token = identity.Hash(token)
	p.Expires = time.Now().Add(5 * time.Minute).Unix()
	p.Port = port
	out["ticket"], out["expires"] = token, p.Expires
	return persist.Save(tx, cmd.reviewKey(admin), p)
}

func (cmd selfCommand) pickPort(cur snapshot, src selfSource, t spec.Template, proto, skip string, prior int, review *selfPortReview) (int, error) {
	g := src.Grant
	if !cmd.Auto && !cmd.Random {
		if !g.manual() && (cmd.Action != "update" || cmd.Port != prior) {
			return 0, problem(403, "本资源不允许手动选择入口端口")
		}
		if review == nil {
			return cmd.Port, nil
		}
		if cmd.Port < g.First || cmd.Port > g.Last || src.ReservedFirst > 0 && (cmd.Port < src.ReservedFirst || cmd.Port > src.ReservedLast) {
			return 0, problem(403, "入口端口超出授权范围")
		}
		if !planner.SelfManualPort(cur.Catalog, cur.Plan, t, proto, g.First, g.Last, skip, src.ID, cmd.Port) {
			return 0, problem(409, "端口不可用，请更换端口")
		}
		return cmd.Port, nil
	}
	if cmd.Port != 0 || cmd.Auto && (!g.Auto || cmd.Random) || cmd.Random && (!g.Random || review == nil) {
		return 0, problem(403, "请单独选择已获授权的选号方式，不能同时指定端口")
	}
	ports, err := planner.SelfCandidatePorts(cur.Catalog, cur.Plan, t, proto, g.First, g.Last, skip, src.ID)
	if err != nil {
		return 0, problem(409, "请核对入口池或 NAT 映射")
	}
	ports = src.filterPorts(ports)
	if cmd.Random {
		// A reroll must never silently return the current number or the
		// previous proposal. Both exclusions are server-derived.
		ports = slices.DeleteFunc(ports, func(n int) bool { return cmd.Action == "update" && n == prior || cmd.Preview && n == review.Port })
	}
	if review != nil && !cmd.Preview {
		if !slices.Contains(ports, review.Port) {
			return 0, problem(409, "预览端口已不可用，请刷新后重新预览")
		}
		return review.Port, nil
	}
	if len(ports) == 0 {
		return 0, problem(409, "没有其他共同可用端口，请核对入口池、映射和占用")
	}
	if cmd.Random {
		n, e := rand.Int(rand.Reader, big.NewInt(int64(len(ports))))
		if e != nil {
			return 0, e
		}
		return ports[n.Int64()], nil
	}
	if slices.Contains(ports, prior) {
		return prior, nil
	}
	return ports[0], nil
}

// Only port numbers are safe to expose before node acknowledgement.
func selfReviewPorts(plan spec.Plan, id string) []int {
	var ports []int
	for _, route := range plan.Routes {
		if route.ServiceID == id {
			_, raw, err := net.SplitHostPort(route.Endpoint)
			if port, e := strconv.Atoi(raw); err == nil && e == nil {
				ports = append(ports, port)
			}
		}
	}
	return ports
}

func selfCanMove(v spec.Service) bool {
	if v.Self != nil && v.Self.Managed || v.SharedQuota != nil {
		return false
	}
	for _, reason := range selfReasonList(v) {
		switch reason {
		case "user", "revoked", "grant", "expired", "subscription":
		default:
			return false
		}
	}
	return true
}

// Moving replaces the service in one deployment. Usage and delayed samples
// are indexed by service ID, so reusing it would shift historical traffic
// into the new grant. Keep old group links until the job is acknowledged.
func (rec *selfRecord) moveGroups(cur snapshot, cmd selfCommand, id string) {
	rec.cleanGroups(cur.Catalog, cmd.Account)
	for i, g := range rec.Groups {
		if slices.Contains(g.Rules, cmd.ID) {
			rec.Groups[i].Rules = append(g.Rules, id)
		}
	}
}

func checkSelfSelection(tx *sql.Tx, cmd selfCommand, rec selfRecord, cur snapshot, v spec.Service) error {
	if !slices.Contains([]string{"create", "update", "copy", "move", "start", "restart"}, cmd.Action) {
		return nil
	}
	if !v.Disabled || cmd.Action == "move" {
		paused, e := selfAccountQuotaPaused(tx, cmd.Account)
		if e != nil {
			return e
		}
		if paused {
			return problem(409, "账户总额度已用尽")
		}
		if q := v.GrantQuota; q != nil {
			id := planner.GrantQuotaID(v.Owner, q.PoolID, q.Epoch)
			view, e := selfQuotaSummary(tx, id, *q, time.Now())
			if e != nil {
				return e
			}
			if view.Exhausted || view.Gap {
				return problem(409, "授权额度已用尽或待核实")
			}
		}
	}
	if cmd.Action != "move" && cmd.Action != "copy" {
		return nil
	}
	stops, e := loadTargetStops(tx)
	if e != nil {
		return e
	}
	if stops.Stopped[cmd.ID] != "" {
		return problem(403, "目标策略停用期间不能迁移或复制")
	}
	for _, old := range cur.Catalog.Services {
		if old.ID != cmd.ID || selfSourceID(old) == selfSourceID(v) {
			continue
		}
		before, after := rec.source(selfSourceID(old)), rec.source(selfSourceID(v))
		if before.Kind != "metered" && after.Kind != "metered" {
			break
		}
		book, e := selfBillingBook(tx)
		if e != nil {
			return e
		}
		// A paused move has no listener for selfMeterChanged to check.
		if after.Kind == "metered" && v.Disabled {
			wallet, e := meteredBalance(tx, cmd.Account)
			if e != nil {
				return e
			}
			if !wallet.enabled || wallet.available(after.ID) <= 0 {
				return problem(409, "按量余额不足、授权已失效或用量待核实")
			}
		}
		for _, src := range []selfSource{before, after} {
			if src.Kind != "metered" {
				continue
			}
			seat := book.Seats[src.ID]
			if seat == nil || seat.Account != cmd.Account || seat.Due > 0 || seat.Gap || seat.ClosedAt != 0 || !seat.Started && seat.HeldUntil <= time.Now().Unix() {
				return problem(409, "按量授权已失效、欠费或用量待核实")
			}
		}
		break
	}
	return nil
}
