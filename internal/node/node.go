// Package node runs a local forwarding executor. Its last accepted assignment
// and durable statistics queue do not depend on availability of the controller.
package node

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updater"
)

type Options struct {
	AllowManagementRelays                           bool
	AllowKernels                                    bool
	KernelActions, KernelManifest                   string
	LocalStatus                                     bool
	UpdateBridge                                    string
	Announce, DisplayName                           string
	Updates                                         bool
	ProxyFile, PackageDir                           string
	ID, Controller, Fingerprint, TokenFile, Version string
	Driver                                          driver.Options
}
type enrollment struct {
	ID, Pin string
	Pair    identity.Pair
}
type Node struct {
	kernels          kernelRuntime
	managementRelay  managementRelayState
	local            *localStatus
	externalServices externalServiceReporter
	accountLimits    []spec.AccountLimit
	blockedRelays    []string
	proxy            string
	features         []string
	observer         observation
	o                Options
	db               *persist.Store
	driver           *driver.Manager
	auth             enrollment
	client           *http.Client
	interfaces       []string
	meter            meter
	applied          spec.Assignment
	rejected         int64
	lastError        string
	renewAfter       time.Time
	diverged         bool
	backlog          bool
	batchError       string
}

func Run(ctx context.Context, o Options) error {
	u, e := url.Parse(o.Controller)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || o.ID == "" {
		return errors.New("请设置 --controller https://主机:端口 和 --id 节点标识")
	}
	db, e := persist.Open(o.Driver.DataDir, "node", nodeSchema)
	if e != nil {
		return e
	}
	defer db.Close()
	o.Driver.LimitDB = db.DB
	configureNICLimits(&o.Driver)
	m, e := driver.New(o.Driver)
	if e != nil {
		return e
	}
	defer m.Close()
	n := Node{db: db, driver: m, o: o}
	defer n.observer.close()
	if err := n.start(); err != nil {
		return err
	}
	defer n.stopKernels()
	defer n.closeManagementRelay()
	if o.LocalStatus {
		if local, err := listenLocal(o, n.auth.Pair.Cert != ""); err != nil {
			log.Print("本机状态接口暂不可用，请检查数据目录的路径长度与权限")
		} else {
			n.local = local
			defer local.close()
		}
	}
	defer func() {
		n.client.CloseIdleConnections()
		if e := n.sample(); e != nil {
			log.Printf("最后一次采样失败 %v", e)
		}
	}()
	log.Printf("Node %s 已启动，可用驱动 %s", o.ID, strings.Join(m.Capabilities(), ", "))
	return n.loop(ctx)
}
func (n *Node) start() error {
	err := persist.Load(n.db, "identity", &n.auth)
	if errors.Is(err, sql.ErrNoRows) {
		if n.o.TokenFile == "" {
			return errors.New("首次登记需要 --token-file")
		}
		_, priv, e := identity.CSR(n.o.ID, "")
		if e != nil {
			return e
		}
		n.auth = enrollment{n.o.ID, n.o.Fingerprint, identity.Pair{Key: priv}}
		if _, e = identity.Pin(n.auth.Pin); e != nil {
			return e
		}
		err = persist.Save(n.db, "identity", n.auth)
	}
	if err != nil {
		return err
	}
	if n.auth.ID != n.o.ID || n.auth.Pin != n.o.Fingerprint {
		return errors.New("数据目录绑定的节点 ID 或控制器指纹不符，请检查配置")
	}
	if e := n.loadProxy(); e != nil {
		return e
	}
	n.loadManagementRelay()
	if e := n.transport(); e != nil {
		return e
	}
	if err = persist.Load(n.db, "assignment", &n.applied); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err = persist.Load(n.db, "interfaces", &n.interfaces); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err = persist.Load(n.db, "baselines", &n.meter.previous); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err = persist.Load(n.db, "blocked-relays", &n.blockedRelays); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	n.driver.SetBlockedRelays(n.blockedRelays)
	if err := n.loadAccountLimits(); err != nil {
		return err
	}
	if n.applied.Generation > 0 {
		if n.auth.Pair.Cert == "" {
			return errors.New("本机身份丢失，无法启动转发")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if e := n.driver.Apply(ctx, n.applied.Listeners); e != nil {
			return fmt.Errorf("恢复已确认配置失败: %w", e)
		}
	}
	return nil
}
func (n *Node) transport() error {
	config, e := identity.Pin(n.auth.Pin)
	if e != nil {
		return e
	}
	if n.auth.Pair.Cert != "" {
		cert, e := n.auth.Pair.TLS()
		if e != nil {
			return e
		}
		config.Certificates = []tls.Certificate{cert}
		n.renewAfter = cert.Leaf.NotAfter.AddDate(0, -2, 0)
	}
	if n.client != nil {
		n.client.CloseIdleConnections()
	}
	transport := &http.Transport{TLSClientConfig: config, IdleConnTimeout: 60 * time.Second}
	if err := proxyTransport(transport, n.managementOrigin(), n.managementProxy(), nil); err != nil {
		return err
	}
	n.client = &http.Client{Transport: transport, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return nil
}
func (n *Node) post(ctx context.Context, path string, body, dst any) error {
	b, e := json.Marshal(body)
	if e != nil {
		return e
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, n.managementOrigin()+"/api/v2/node/"+path, bytes.NewReader(b))
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", "application/json")
	if path == "exchange" {
		req.Header.Set(spec.HoldHeader, "1")
	}
	n.managementRelay.request = time.Now()
	resp, e := n.client.Do(req)
	if e != nil {
		n.managementResult(e)
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// A controller may have rolled back in place. Its strict decoder can
		// reject fields it negotiated before restarting. Re-negotiate on the
		// next scheduled heartbeat without discarding identities, receipts,
		// applied policy, usage or the existing reconnect backoff.
		if path == "exchange" && resp.StatusCode == http.StatusBadRequest {
			n.features = nil
		}
		if path == "enroll" && resp.StatusCode == http.StatusForbidden {
			return errRejected
		}
		return fmt.Errorf("%s 返回 HTTP %d", path, resp.StatusCode)
	}
	e = json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(dst)
	n.managementResult(e)
	return e
}
func (n *Node) register(ctx context.Context) error {
	csr, _, err := identity.CSR(n.o.ID, n.auth.Pair.Key)
	if err != nil {
		return err
	}
	req := spec.Enrollment{ID: n.o.ID, CSR: csr}
	path := "renew"
	var attempt uint64
	if n.auth.Pair.Cert == "" {
		path = "enroll"
		req.Address, req.Name = n.o.Announce, n.o.DisplayName
		req.Token, attempt = n.local.credential()
		if req.Token == "" {
			b, e := os.ReadFile(n.o.TokenFile)
			if e != nil {
				return fmt.Errorf("无法读取一次性登记文件: %w", e)
			}
			req.Token = strings.TrimSpace(string(b))
			clear(b)
			if req.Token == "" {
				return errWaitingToken
			}
		}
	}
	var result struct{ Cert string }
	if e := n.post(ctx, path, req, &result); e != nil {
		if errors.Is(e, errRejected) {
			n.local.reject(attempt)
		}
		return e
	}
	auth := n.auth
	auth.Pair.Cert = result.Cert
	cert, e := auth.Pair.TLS()
	if e != nil {
		return e
	}
	if cert.Leaf.Subject.CommonName != n.o.ID {
		return errors.New("节点证书名称不匹配")
	}
	if e = persist.Save(n.db, "identity", auth); e != nil {
		return e
	}
	n.auth = auth
	n.local.registered()
	return n.transport()
}

func (n *Node) update(ctx context.Context, a spec.Assignment) error {
	if a.Generation <= n.applied.Generation {
		return errors.New("拒绝旧版本")
	}
	for _, l := range a.Listeners {
		if l.NodeID != n.o.ID {
			return errors.New("收到属于其他节点的监听")
		}
	}
	apply, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := n.driver.Apply(apply, a.Listeners); err != nil {
		return err
	}
	if e := persist.Save(n.db, "assignment", a); e != nil {
		undo, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		return errors.Join(e, n.driver.Apply(undo, n.applied.Listeners))
	}
	n.applied = a
	return nil
}
func (n *Node) exchange(ctx context.Context, send bool, metricError string) (bool, error) {
	if n.auth.Pair.Cert == "" {
		if e := n.register(ctx); e != nil {
			return false, e
		}
	} else if time.Now().After(n.renewAfter) {
		if e := n.register(ctx); e != nil {
			n.renewAfter = time.Now().Add(time.Hour)
			log.Printf("证书续期失败 %v", e)
		}
	}
	st := spec.NodeStatus{ID: n.o.ID, Version: n.o.Version, Revision: n.applied.Revision, Drivers: append(n.driver.Capabilities(), spec.RestartFeature), Error: n.lastError, Interfaces: n.meter.names, RXRate: n.meter.rx, TXRate: n.meter.tx}
	if slices.Contains(n.features, spec.GOSTWireGuardFeature) {
		st.GOSTWGGrants = n.driver.GOSTWGGrants()
	}
	if slices.Contains(n.features, "limits-v1") {
		st.Limits = n.driver.LimitReport()
		if st.Limits != nil && !slices.Contains(n.features, spec.NICLimitFeature) {
			st.Limits.NIC = nil
		}
		st.Exits = n.driver.ExitStatus()
	}
	if e := n.driver.Health(); e != nil {
		st.Error = e.Error()
	}
	// Meter failures are diagnostic only. They must not reject a valid listener.
	st.MeterError = metricError
	report := spec.Report{Status: st, Operation: n.applied.Operation, Applied: n.applied.Generation, Rejected: n.rejected}
	if send {
		var e error
		report.Batch, e = n.batch()
		n.batchError = ""
		if e != nil {
			n.batchError = "统计批次读取失败，请检查本地存储"
			log.Printf("%s %v", n.batchError, e)
		}
	}
	if n.batchError != "" {
		report.Status.MeterError = n.batchError
	}
	if slices.Contains(n.features, "observe-v1") {
		n.observeReport(&report)
	}
	n.kernelReport(&report)
	n.maintenanceReport(&report)
	n.managementRelayReport(&report)
	report.Plugin = n.pluginReport(&report.Status)
	n.accountLimitReport(&report)
	n.sourceReport(&report)
	n.externalServiceReport(ctx, &report)
	var reply spec.Reply
	if err := n.post(ctx, "exchange", report, &reply); err != nil {
		return false, err
	}
	n.local.heartbeat(st.Drivers, !reply.Diverged && st.Error == "")
	if reply.Diverged {
		if !n.diverged {
			log.Print("控制器版本与本机分歧，保留当前配置和待确认用量")
			n.observeReply(ctx, spec.Reply{})
		}
		n.diverged = true
		return false, nil
	}
	n.diverged = false
	if n.o.UpdateBridge != "" {
		n.dockerHealth(ctx, reply)
	}
	n.sourceReply(reply)
	if n.o.Updates && st.Error == "" {
		if e := updater.ReadyVersion(n.o.Driver.DataDir, n.o.Version); e != nil {
			return false, e
		}
	}
	n.features = reply.Features
	n.managementRelayReply(ctx, reply)
	if err := n.kernelReply(ctx, reply); err != nil {
		return false, err
	}
	if err := n.accountLimitReply(reply); err != nil {
		return false, err
	}
	if slices.Contains(reply.Features, "dispatch-v1") && !slices.Equal(reply.BlockedRelays, n.blockedRelays) {
		if e := persist.Save(n.db, "blocked-relays", reply.BlockedRelays); e != nil {
			return false, e
		}
		n.driver.SetBlockedRelays(reply.BlockedRelays)
		n.blockedRelays = reply.BlockedRelays
	}
	n.observeReply(ctx, reply)
	if e := n.pluginReply(reply.Plugin); e != nil {
		log.Printf("插件任务处理失败 %v", e)
	}
	if reply.Ack != "" && report.Batch != nil && reply.Ack == report.Batch.ID {
		n.backlog = len(report.Batch.Usage) >= 2000
		if _, err := n.db.Exec("DELETE FROM outbox WHERE seq=1"); err != nil {
			return false, err
		}
	}
	if !slices.Equal(n.interfaces, reply.Interfaces) {
		if e := persist.Save(n.db, "interfaces", reply.Interfaces); e != nil {
			return false, e
		}
		n.interfaces = reply.Interfaces
	}
	if a := reply.Target; a != nil {
		if err := n.update(ctx, *a); err != nil {
			n.rejected, n.lastError = a.Generation, err.Error()
			log.Printf("应用版本 %d 失败 %v", a.Revision, err)
			return false, nil
		}
		n.rejected, n.lastError = 0, ""
		log.Printf("版本 %d 已生效，共 %d 个监听", a.Revision, len(a.Listeners))
		return true, nil
	}
	return false, n.maintain(ctx, reply)
}
func (n *Node) reportPeriod() time.Duration {
	if slices.ContainsFunc(n.applied.Listeners, func(l spec.Listener) bool { return l.Meter && l.Role == "entry" }) {
		return 10 * time.Second
	}
	return 30 * time.Second
}
func (n *Node) loop(ctx context.Context) error {
	var nextSync, nextSample, nextBatch time.Time
	var metricError string
	delay := time.Second
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		now := time.Now()
		if now.After(nextSample) {
			metricError = ""
			if e := n.sample(); e != nil {
				metricError = e.Error()
				log.Printf("用量采样失败 %v", e)
			}
			nextSample = now.Add(5 * time.Second)
		}
		if now.After(nextSync) {
			send := now.After(nextBatch)
			updated, e := n.exchange(ctx, send, metricError)
			switch {
			case errors.Is(e, updater.ErrRestart):
				return e
			case ctx.Err() != nil:
				return nil
			case errors.Is(e, errWaitingToken):
				nextSync = now.Add(10 * time.Second)
			case e != nil:
				log.Printf("管理连接异常，保留已确认版本 %v", e)
				nextSync = now.Add(delay)
				delay = min(30*time.Second, delay*2)
			default:
				delay = time.Second
				if send {
					nextBatch = now.Add(n.reportPeriod())
					if n.backlog {
						nextBatch = now
						n.backlog = false
					}
				}
				if updated {
					if nextBatch.After(now.Add(n.reportPeriod())) {
						nextBatch = now.Add(n.reportPeriod())
					}
					nextSync = time.Time{}
					nextSample = time.Time{}
					continue
				}
				nextSync = now.Add(2 * time.Second)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		case <-n.local.wakeup():
			nextSync = time.Time{}
			delay = time.Second
		case <-n.observer.wakeup():
			// A progress report must not bypass management reconnect backoff.
			if delay == time.Second {
				nextSync = time.Time{}
			}
		}
	}
	return nil
}
