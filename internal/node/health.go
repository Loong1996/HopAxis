package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"database/sql"
	"github.com/Loong1996/HopAxis/v2/internal/observe"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Never obtain a permission path, command line, environment or test URL
// from a portal command. Only a locally owned file in the private Node
// directory can authorize independent outbound checks.
func readHealthPermission(dir string) spec.HealthManifest {
	off := spec.HealthManifest{State: "disabled"}
	bad := spec.HealthManifest{State: "invalid"}
	if dir == "" {
		return off
	}
	filename := filepath.Join(dir, "network-tests.json")
	info, e := os.Lstat(filename)
	if errors.Is(e, os.ErrNotExist) {
		return off
	}
	if e != nil || !info.Mode().IsRegular() || !trustedBBRPath(info) || info.Mode().Perm()&0177 != 0 || info.Size() > 32768 {
		return bad
	}
	f, e := os.OpenFile(filename, bbrReadFlags, 0)
	if e != nil {
		return bad
	}
	defer f.Close()
	opened, e := f.Stat()
	if e != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() || opened.Mode().Perm()&0177 != 0 || !trustedBBRPath(opened) {
		return bad
	}
	raw, e := io.ReadAll(io.LimitReader(f, 32769))
	if e != nil || len(raw) > 32768 || !canonicalHealthFields(raw) {
		return bad
	}
	var p spec.HealthPermission
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF || p.Validate() != nil {
		return bad
	}
	m := spec.HealthManifest{State: "ready", Policy: p}
	observe.HealthTools(&m)
	return m
}
func canonicalHealthFields(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	var parse func(int) bool
	parse = func(depth int) bool {
		if depth > 6 {
			return false
		}
		tok, err := d.Token()
		if err != nil || tok == nil {
			return false
		}
		if tok != json.Delim('[') && tok != json.Delim('{') {
			return true
		}
		seen := map[string]bool{}
		for d.More() {
			if tok == json.Delim('{') {
				k, err := d.Token()
				key, ok := k.(string)
				if err != nil || !ok || key != strings.ToLower(key) || seen[key] {
					return false
				}
				seen[key] = true
			}
			if !parse(depth + 1) {
				return false
			}
		}
		_, err = d.Token()
		return err == nil
	}
	return parse(0)
}

type nodeHealth struct {
	at                time.Time
	manifest          spec.HealthManifest
	digest, known, id string
	cancel            context.CancelFunc
	done              chan struct{}
	wake              chan struct{}
	updates           chan spec.HealthResult
	latest            *spec.HealthResult
	wg                sync.WaitGroup
}

func (h *nodeHealth) cancelActive() {
	if h.cancel != nil {
		h.cancel()
		h.cancel = nil
	}
	h.wake = nil
	h.updates = nil
	h.latest = nil
}
func (h *nodeHealth) close() { h.cancelActive(); h.wg.Wait() }
func (n *Node) healthCheckLocal(now time.Time) {
	h := &n.health
	m := readHealthPermission(n.o.Driver.DataDir)
	h.manifest, h.digest = m, m.Fingerprint()
	h.at = now.Add(15 * time.Second)
}
func (n *Node) healthReport(r *spec.Report) {
	if len(r.Status.Drivers) >= spec.MaxNodeCapabilities {
		return
	}
	r.Status.Drivers = append(r.Status.Drivers, spec.HealthFeature)
	if !n.negotiated(spec.HealthFeature) {
		return
	}
	h := &n.health
	now := time.Now()
	if !now.Before(h.at) {
		n.healthCheckLocal(now)
	}
	select {
	case v := <-h.updates:
		h.latest = &v
	default:
	}
	if h.digest != h.known || h.latest != nil {
		report := &spec.HealthReport{Result: h.latest}
		if h.digest != h.known {
			v := h.manifest
			report.Manifest = &v
		}
		r.HealthChecks = report
	}
}
func (n *Node) healthReply(ctx context.Context, reply spec.Reply) {
	h := &n.health
	if !slices.Contains(reply.Features, spec.HealthFeature) || reply.Diverged {
		h.known = ""
		h.cancelActive()
		return
	}
	cmd := reply.HealthChecks
	if cmd != nil && cmd.Known != "" && cmd.Known == h.digest {
		h.known = cmd.Known
	}
	if reply.Target != nil || cmd == nil || cmd.Task == nil {
		h.cancelActive()
		if reply.Target != nil && h.done != nil {
			select {
			case <-h.done:
				h.done = nil
			case <-time.After(time.Second):
			}
		}
		return
	}
	task := *cmd.Task
	if h.cancel != nil && task.ID == h.id {
		if h.latest != nil && h.latest.State == "running" {
			h.latest = nil
		}
		return
	}
	if h.cancel != nil {
		h.cancelActive()
	}
	if h.done != nil {
		select {
		case <-h.done:
			h.done = nil
		default:
			return
		}
	}
	if task.ID == "" || task.ID == h.id {
		return
	}
	now := time.Now()
	if task.Scope != "rule" {
		n.healthCheckLocal(now)
		if task.Policy != h.digest {
			h.known = ""
		}
	}
	if n.o.Driver.ManagementHost != "" {
		task.Protected = append(slices.Clone(task.Protected), n.o.Driver.ManagementHost)
	}
	child, cancel := context.WithCancel(ctx)
	wake := make(chan struct{}, 1)
	updates := make(chan spec.HealthResult, 1)
	done := make(chan struct{})
	h.id, h.wake, h.updates, h.done, h.cancel = task.ID, wake, updates, done, cancel
	applied, local, blocked, node, dir := n.applied, h.manifest, slices.Clone(n.blockedRelays), n.o.ID, n.o.Driver.DataDir
	publish := func(v spec.HealthResult) {
		select {
		case <-updates:
		default:
		}
		v.ID = task.ID
		updates <- v
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	n.communication.quick = true
	if task.Scope == "iperf3" {
		// Claim the identifier before opening a port. A process restart
		// never turns the last authorized one-shot into a second listener.
		var prev string
		err := persist.Load(n.db, "network-tests/last-iperf", &prev)
		if (err != nil && !errors.Is(err, sql.ErrNoRows)) || prev == task.ID || persist.Save(n.db, "network-tests/last-iperf", task.ID) != nil {
			cancel()
			close(done)
			publish(spec.HealthResult{ID: task.ID, State: "unavailable", Code: "cancelled"})
			return
		}
	}
	if task.Scope == "rule" || task.Scope == "station" {
		publish(spec.HealthResult{ID: task.ID, State: "running", Code: "running"})
	}
	h.wg.Go(func() {
		defer close(done)
		defer cancel()
		if task.Scope != "rule" {
			// A revocation on the Node must also cancel a long-running test
			// even if the next controller heartbeat is delayed or lost.
			stopped := make(chan struct{})
			go func() {
				defer close(stopped)
				timer := time.NewTicker(time.Second)
				defer timer.Stop()
				for {
					select {
					case <-child.Done():
						return
					case <-timer.C:
						if readHealthPermission(dir).Fingerprint() != task.Policy {
							cancel()
							return
						}
					}
				}
			}()
			defer func() { cancel(); <-stopped }()
		}
		publish(observe.RunHealth(child, task, local, node, applied, blocked, publish, n.driver))
	})
}
