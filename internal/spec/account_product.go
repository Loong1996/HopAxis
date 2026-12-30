package spec

import "errors"

const AccountPolicyFeature = "account-policy-v2"

// RateShares is filled only by the controller after resolving active paths.
// Zero keeps pre-existing fixed products per-entry and self-service shared.
type ProductRate struct {
	RateMode        string `json:"rate_mode,omitempty"`
	RateShares      int    `json:"rate_shares,omitempty"`
	TriggerMbps     int    `json:"trigger_mbps,omitempty"`
	LimitMbps       int    `json:"limit_mbps,omitempty"`
	ReleaseMbps     int    `json:"release_mbps,omitempty"`
	TriggerSeconds  int    `json:"trigger_seconds,omitempty"`
	ReleaseSeconds  int    `json:"release_seconds,omitempty"`
	CooldownSeconds int    `json:"cooldown_seconds,omitempty"`
}

func (p ProductRate) Validate() error {
	if p.RateMode != "" && p.RateMode != "shared" && p.RateMode != "entry" || p.RateShares < 0 || p.RateShares > 125000 || p.RateShares > 0 && p.RateMode == "entry" {
		return errors.New("商品带宽分配方式或入口份数无效")
	}
	if p.TriggerMbps == 0 && p.LimitMbps == 0 && p.ReleaseMbps == 0 && p.TriggerSeconds == 0 && p.ReleaseSeconds == 0 && p.CooldownSeconds == 0 {
		return nil
	}
	if p.CooldownSeconds < 0 || p.CooldownSeconds > 86400 {
		return errors.New("商品限速冷却时间须为 0–86400 秒")
	}
	return (&NodeLimits{Dynamic: &DynamicLimit{TriggerMbps: p.TriggerMbps, LimitMbps: p.LimitMbps, ReleaseMbps: p.ReleaseMbps, TriggerSeconds: p.TriggerSeconds, ReleaseSeconds: p.ReleaseSeconds}}).Validate()
}

func (l Listener) UsesProductRate() bool {
	return l.Limits != nil && l.Limits.ProductRate != (ProductRate{})
}
