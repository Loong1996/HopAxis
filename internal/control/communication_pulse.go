package control

import (
	"bytes"
	"compress/gzip"
	"crypto/x509"
	"encoding/json"
	"mime"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func decodePulse(w http.ResponseWriter, r *http.Request, p *spec.Pulse) error {
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind != "application/json" {
		return problem(415, "请求须使用 application/json")
	}
	// Bound both compressed and decompressed data. The second JSON EOF
	// check in decode also verifies the gzip checksum and any trailing data.
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	switch r.Header.Get("Content-Encoding") {
	case "gzip":
		z, e := gzip.NewReader(r.Body)
		if e != nil {
			return problem(400, "压缩上报损坏")
		}
		defer z.Close()
		r.Body = http.MaxBytesReader(w, z, 8<<20)
	case "", "identity":
	default:
		return problem(415, "不支持该压缩方式")
	}
	return decode(r, p)
}

func (s *Server) nodePulse(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.VerifiedChains[0]) == 0 || r.URL.RawQuery != "" {
		write(w, nil, problem(403, "未验证节点证书"))
		return
	}
	peer := r.TLS.VerifiedChains[0][0]
	var p spec.Pulse
	if e := decodePulse(w, r, &p); e != nil {
		write(w, nil, e)
		return
	}
	result, e := s.processPulseVia(peer, p, viaNodeChannel(r))
	if e != nil {
		write(w, nil, e)
		return
	}
	if result.Changed == nil && result.Delta == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	body, e := json.Marshal(result)
	if e != nil {
		write(w, nil, e)
		return
	}
	// Never co-compress assignment or maintenance secrets with data a
	// client can influence. Large measurement uploads are compressed by
	// the Node only when they actually shrink.
	if len(body) > 2048 && result.Delta == nil && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		var buf bytes.Buffer
		z, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		_, _ = z.Write(body)
		_ = z.Close()
		if buf.Len() < len(body)*7/8 {
			body = buf.Bytes()
			w.Header().Set("Content-Encoding", "gzip")
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}
func recentTraffic(v *spec.ManagementSample) bool {
	if v == nil {
		return true
	}
	if len(v.Relays) > spec.MaxManagementRelays || len(v.Mode) > 16 {
		return false
	}
	for id := range v.Relays {
		if !spec.ValidManagementRelayID(id) {
			return false
		}
	}
	if len(v.Day) != 10 || len(v.Stream) > 24 || len(v.Reason) > 64 || len(v.Protocol) > 12 || v.Interval < 1 || v.Interval > 10 {
		return false
	}
	_, e := time.Parse(time.DateOnly, v.Day)
	return e == nil
}
func (s *Server) processPulse(peer *x509.Certificate, p spec.Pulse) (spec.PulseReply, error) {
	return s.processPulseVia(peer, p, false)
}
func (s *Server) processPulseVia(peer *x509.Certificate, p spec.Pulse, channel bool) (spec.PulseReply, error) {
	var response spec.PulseReply
	if len(p.Configuration) > 64 || len(p.Boot) < 12 || len(p.Boot) > 64 || len(p.Known) > 64 || p.Applied < 0 || len(p.Live) > 256 || !recentTraffic(p.Traffic) ||
		(p.Usage != nil && (len(p.Usage.Rows) == 0 || len(p.Usage.Rows) > 2000)) {
		return response, problem(400, "增量上报格式错误")
	}
	id := peer.Subject.CommonName
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureCommunication(); err != nil {
		return response, err
	}
	if !time.Now().Before(peer.NotAfter) {
		return response, problem(403, "节点凭据无效")
	}
	t := &s.traffic
	cache := t.nodes[id]
	cert := identity.Fingerprint(peer)
	// Build into a local copy. Never acknowledge or reuse a cache entry
	// from a failed transaction, certificate replacement or Node reboot.
	var next communicationBaseline
	if cache != nil && cache.boot == p.Boot && cache.cert == cert {
		next = *cache
	}
	reset := problem(409, "需要完整节点快照")
	if p.Base != nil {
		if len(p.Base.CPUModel) > 160 || p.Base.Status.ID != id || !slices.Contains(p.Base.Status.Drivers, spec.CommunicationFeature) ||
			p.Base.Status.LastSeen != nil || p.Base.Status.Enrolled || p.Base.Status.Online {
			return response, problem(400, "无效的状态基线")
		}
		next.base = *p.Base
		next.boot, next.cert, next.applied = p.Boot, cert, p.Applied
	} else if next.boot == "" || next.applied != p.Applied || time.Since(next.last) > 11*time.Minute {
		return response, reset
	}

	var r spec.Report
	if p.Delta != nil {
		r = *p.Delta
		if r.Applied != 0 || r.Batch != nil || r.Queue != nil || r.Operation != "" || !reflect.DeepEqual(r.Status, spec.NodeStatus{}) {
			return response, problem(400, "增量字段冲突")
		}
	}
	r.Operation = next.base.Operation
	r.Status = next.base.Status
	r.Applied = p.Applied
	r.Queue = p.Queue
	r.Batch = p.Usage.Expand(id)
	if p.KernelChecked != nil {
		if next.kernel == nil || r.Kernels != nil {
			return response, reset
		}
		k := *next.kernel
		k.Checked = *p.KernelChecked
		r.Kernels = &k
	}
	if r.Kernels != nil {
		if r.Kernels.Receipt != nil || r.Kernels.Running != "" {
			next.kernel = nil
		} else {
			next.kernel = r.Kernels
		}
	}
	if p.ExternalChecked {
		if next.external == nil || r.ExternalServices != nil {
			return response, reset
		}
		r.ExternalServices = next.external
	}
	if r.ExternalServices != nil {
		next.external = r.ExternalServices
	}
	if p.Rates != nil {
		next.rates = p.Rates
	}
	if next.rates != nil {
		r.Status.RXRate, r.Status.TXRate = next.rates.RX, next.rates.TX
	}
	if p.Resources != nil {
		next.resources = p.Resources
	}
	if next.base.Status.Resources == nil {
		next.resources = nil
	}
	if next.resources != nil {
		resources := *next.resources
		spec.MergeResourceInventory(&resources, next.base.Status.Resources)
		r.Status.Resources = &resources
	}
	r.Status.ViaWSS = channel
	reply, e := s.exchangeLocked(peer, r, &p)
	if e != nil {
		return response, e
	}
	next.last = time.Now().UTC()
	if p.Traffic != nil {
		next.traffic = p.Traffic
	}
	if len(p.Live) > 0 {
		next.live = map[string]spec.LiveSample{}
		for _, sample := range p.Live {
			if until := t.viewers[id][sample.Service]; sample.Service != "" && until.After(next.last) {
				next.live[sample.Service] = sample
			}
		}
	}
	if reply.Target != nil && p.Receipt != nil && p.Receipt.Event > 0 {
		event := t.events.sent(id, p.Receipt.Event)
		if !event.ready.IsZero() && event.assignment {
			next.pending = &deliveryTrace{Ready: event.ready.UnixMilli(), Revision: reply.Target.Revision, DeliveryReceipt: *p.Receipt}
		}
	}
	if next.pending != nil && p.Receipt != nil && p.Receipt.Event == next.pending.Event && p.Receipt.Applied > 0 &&
		r.Status.Revision == next.pending.Revision && r.Status.Error == "" && !reply.Diverged {
		trace := *next.pending
		trace.DeliveryReceipt = *p.Receipt
		trace.Ack = next.last.UnixMilli()
		next.traces = append(next.traces, trace)
		if len(next.traces) > 64 {
			next.traces = slices.Clone(next.traces[len(next.traces)-64:])
		}
		next.pending = nil
	}
	if t.nodes == nil {
		t.nodes = map[string]*communicationBaseline{}
	}
	if len(t.nodes) >= maxManagementStreams && cache == nil {
		// An evicted Node will be asked for a snapshot, never treated as
		// cleared. Keep the fast path constant-time at the normal limit.
		var oldest string
		for name, item := range t.nodes {
			if oldest == "" || item.last.Before(t.nodes[oldest].last) {
				oldest = name
			}
		}
		delete(t.nodes, oldest)
		delete(t.viewers, oldest)
	}
	t.nodes[id] = &next
	stable := reply.Stable()
	if p.Known == "" || p.Reconcile || p.Known != stable.Digest() {
		response.Changed = &stable
	}
	reply.SetStable(spec.StableReply{})
	if !reflect.DeepEqual(reply, spec.Reply{}) {
		response.Delta = &reply
	}
	return response, nil
}

// Preserve the last real observation across short heartbeats. Suppressing
// a metric neither records a fresh point nor rewrites an unknown as zero.
func sampleForPulse(p *spec.Pulse) bool { return p == nil || p.Resources != nil }
