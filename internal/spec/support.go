package spec

import (
	"regexp"
	"runtime"
	"slices"
	"time"
)

const SupportFeature = "support-pack-v1"

type SupportEvent struct {
	At   int64  `json:"at"`
	Code string `json:"code"`
}
type SupportRequest struct {
	ID    string `json:"id"`
	Until int64  `json:"until"`
}
type SupportReceipt struct {
	ID           string         `json:"id"`
	Platform     string         `json:"platform"`
	Architecture string         `json:"architecture"`
	Workers      int            `json:"workers"`
	Routines     int            `json:"routines"`
	Heap         uint64         `json:"heap"`
	Mode         string         `json:"mode"`
	Events       []SupportEvent `json:"events"`
	Failed       bool           `json:"failed,omitempty"`
}

func SupportSnapshot(id string) SupportReceipt {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return SupportReceipt{ID: id, Platform: runtime.GOOS, Architecture: runtime.GOARCH, Workers: runtime.GOMAXPROCS(0), Routines: runtime.NumGoroutine(), Heap: stats.HeapAlloc}
}

var localProbeID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

func (c SupportRequest) Valid(now time.Time) bool {
	return localProbeID.MatchString(c.ID) && c.Until > now.Unix() && c.Until <= now.Add(2*time.Minute).Unix()
}
func (v SupportReceipt) Valid(now time.Time) bool {
	if !localProbeID.MatchString(v.ID) || len(v.Events) > 32 || v.Workers <= 0 || v.Workers > 65536 || v.Routines < 1 || v.Routines > 10000000 || v.Heap > 1<<55 {
		return false
	}
	if !slices.Contains([]string{"linux", "darwin", "windows", "freebsd", "openbsd", "netbsd", "android"}, v.Platform) ||
		!slices.Contains([]string{"amd64", "arm64", "arm", "386", "riscv64", "mips", "mipsle", "mips64le", "ppc64le", "s390x"}, v.Architecture) ||
		!slices.Contains([]string{"poll", "sse", "legacy", ""}, v.Mode) {
		return false
	}
	for _, x := range v.Events {
		if x.At < now.Add(-24*time.Hour).Unix() || x.At > now.Add(time.Minute).Unix() || !slices.Contains([]string{"online", "disconnect", "apply", "rejected", "diverged", "driver", "meter", "maintenance", "probe", "registered", "recovered"}, x.Code) {
			return false
		}
	}
	return true
}
