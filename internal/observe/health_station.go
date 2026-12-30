package observe

import (
	"context"
	"math"
	"net"
	"net/netip"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func init() { healthMethods["station"] = runStation }
func runStation(ctx context.Context, run healthRun) spec.HealthResult {
	task := run.task
	ep := task.Endpoint
	host := ep.Host()
	if ep.Kind == "mtr" || ep.Kind == "traceroute" {
		host = ep.Target
	}
	if task.Expected != 0 || task.Family != 0 || task.Binding != nil || task.Iperf != nil || task.TimeoutMS > 15000 || ep.Address != "" || healthDenied(task, host) {
		return healthUnavailable("authorization")
	}
	allowed := slices.ContainsFunc(run.local.Policy.Stations, func(st spec.HealthStation) bool {
		if st.Address != host || !slices.Contains(st.Methods, ep.Kind) {
			return false
		}
		if ep.Kind == "tcping" {
			return ep.Target == net.JoinHostPort(host, strconv.Itoa(st.Port))
		}
		return ep.Target == host
	})
	if !allowed {
		return healthUnavailable("authorization")
	}
	if ep.Kind == "traceroute" || ep.Kind == "mtr" {
		return stationTrace(ctx, ep.Kind, netip.MustParseAddr(host))
	}
	if ep.Validate() != nil {
		return healthUnavailable("authorization")
	}
	hop := spec.HealthHop{Index: 1}
	result := healthFailure("timeout")
	var sum, delta, previous float64
	for i := 0; i < 3; i++ {
		if i != 0 {
			select {
			case <-ctx.Done():
				return healthNetworkError(ctx, ctx.Err())
			case <-time.After(160 * time.Millisecond):
			}
		}
		child, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
		start := time.Now()
		sample := healthMeasure(child, ep, 0, (&net.Dialer{}).DialContext, nil)
		ms := float64(time.Since(start).Microseconds()) / 1000
		cancel()
		if sample.State == "unavailable" {
			return sample
		}
		hop.Sent++
		if sample.State != "ok" {
			result = sample
			continue
		}
		if hop.Received == 0 {
			hop.MinMS = ms
		} else {
			delta += math.Abs(ms - previous)
		}
		hop.Received++
		sum += ms
		previous = ms
		hop.MinMS, hop.MaxMS = min(hop.MinMS, ms), max(hop.MaxMS, ms)
	}
	if hop.Received != 0 {
		hop.AverageMS = sum / float64(hop.Received)
		if hop.Received > 1 {
			hop.JitterMS = delta / float64(hop.Received-1)
		}
		result = spec.HealthResult{State: "ok", Code: "reachable", LatencyMS: int64(math.Round(hop.AverageMS))}
	}
	result.Hops = []spec.HealthHop{hop}
	return result
}

// Only an exact, locally approved literal reaches these fixed-argument
// Linux tools. Keep the existing administrator's binary checks and isolated
// process group. Neither raw hop addresses nor command output leave the Node.
func stationTrace(ctx context.Context, kind string, ip netip.Addr) spec.HealthResult {
	binary := traceBinary(kind)
	if binary == "" {
		return healthUnavailable("unsupported")
	}
	args := traceArgs(kind, ip)
	if len(args) == 0 {
		return healthUnavailable("unsupported")
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/usr/sbin", "LC_ALL=C", "HOME=/nonexistent"}
	cmd.WaitDelay = time.Second
	var buf traceOutput
	cmd.Stdout = &buf
	err := runTraceCommand(cmd)
	if ctx.Err() != nil {
		return healthNetworkError(ctx, ctx.Err())
	}
	if buf.overflow {
		return healthUnavailable("invalid")
	}
	if err != nil {
		return healthUnavailable("permission")
	}
	return traceHealthResult(kind, ip, buf.String())
}
func traceHealthResult(kind string, ip netip.Addr, raw string) spec.HealthResult {
	if len(raw) > spec.TraceOutputLimit {
		return healthUnavailable("invalid")
	}
	result := healthFailure("timeout")
	parse := func(v string) float64 {
		x, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(x) || math.IsInf(x, 0) || x < 0 || x > 60000 {
			return -1
		}
		return x
	}
	for line := range strings.SplitSeq(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		index, e := strconv.Atoi(strings.TrimSuffix(fields[0], ".|--"))
		if e != nil {
			continue
		}
		if index <= len(result.Hops) || index > 12 {
			return healthUnavailable("invalid")
		}
		h := spec.HealthHop{Index: index, Sent: 1}
		target, e := netip.ParseAddr(fields[1])
		if kind == "traceroute" {
			if fields[1] != "*" {
				if e != nil || len(fields) < 4 || fields[3] != "ms" {
					return healthUnavailable("invalid")
				}
				h.Received = 1
				h.AverageMS = parse(fields[2])
				h.MinMS, h.MaxMS = h.AverageMS, h.AverageMS
			}
		} else {
			if len(fields) < 9 || !strings.HasSuffix(fields[2], "%") {
				return healthUnavailable("invalid")
			}
			loss := parse(strings.TrimSuffix(fields[2], "%"))
			sent, err := strconv.Atoi(fields[3])
			if loss < 0 || loss > 100 || err != nil || sent <= 0 || sent > 3 {
				return healthUnavailable("invalid")
			}
			h.Sent = sent
			h.Received = int(math.Round((100 - loss) * float64(sent) / 100))
			if h.Received > 0 {
				if e != nil {
					return healthUnavailable("invalid")
				}
				h.AverageMS, h.MinMS, h.MaxMS, h.JitterMS = parse(fields[5]), parse(fields[6]), parse(fields[7]), parse(fields[8])
			}
		}
		if h.MinMS < 0 || h.AverageMS < 0 || h.MaxMS < 0 || h.JitterMS < 0 || h.MaxMS < h.MinMS {
			return healthUnavailable("invalid")
		}
		result.Hops = append(result.Hops, h)
		if e == nil && target.Unmap() == ip && h.Received > 0 {
			result.State, result.Code, result.LatencyMS = "ok", "reachable", int64(math.Round(h.AverageMS))
			break
		}
	}
	if len(result.Hops) == 0 {
		return healthUnavailable("invalid")
	}
	return result
}
