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
	"net/http/httptrace"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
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
	Updates, UpdateAllowed                          bool
	ProxyFile, PackageDir                           string
	ID, Controller, Fingerprint, TokenFile, Version string
	Driver                                          driver.Options
}
type enrollment struct {
	ID, Pin string
	Pair    identity.Pair
}
type Node struct {
	continuity       continuity
	network          *networkClient
	networkChecked   time.Time
	bbrBridge        bbrConnection
	access           entryAccess
	carrier          nodeCarrier
	power            nodePower
	ingress          ingressRuntime
	support          supportRuntime
	health           nodeHealth
	managedWG        wgRuntime
	entryDigest      string
	communication    communication
	kernels          kernelRuntime
	managementRelay  managementRelayState
	dockerWait       dockerHostWait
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
	if address, err := url.Parse(o.Controller); err == nil {
		o.Driver.ManagementHost = strings.ToLower(strings.TrimSuffix(address.Hostname(), "."))
	}
	m, e := driver.New(o.Driver)
	if e != nil {
		return e
	}
	defer m.Close()
	n := Node{db: db, driver: m, o: o}
	n.initManagedWG()
	defer func() { n.network.close() }()
	n.initIngress()
	defer n.stopIngress()
	n.support.init()
	if err := n.loadPower(); err != nil {
		return err
	}
	if err := persist.Load(db, communicationMeterKey, &n.communication.counter.sample); err != nil && !errors.Is(err, sql.ErrNoRows) {
		log.Print("管理通信统计读取失败，已重新开始观测")
	}
	defer n.communication.counter.save(db, true)
	defer n.observer.close()
	defer n.health.close()
	defer n.carrier.close()
	if err := n.restoreContinuity(); err != nil {
		return err
	}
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
	n.discoverNetwork(true)
	if err = persist.Load(n.db, "assignment", &n.applied); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if n.applied, err = streamAssignment(n.applied, n.auth.Pair.Key, false); err != nil {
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
	if err := n.restoreManagedWG(); err != nil {
		return err
	}
	if err := n.restoreEntryGate(); err != nil {
		return err
	}
	if err := n.loadAccountLimits(); err != nil {
		return err
	}
	if n.applied.Generation > 0 {
		if n.auth.Pair.Cert == "" {
			return errors.New("本机身份丢失，无法启动转发")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := n.awaitFirewall(ctx, n.applied); err != nil {
			return err
		}
		if err := n.restoreAccess(); err != nil {
			return fmt.Errorf("恢复入口访问策略失败: %w", err)
		}
		if e := n.driver.ApplyAccess(n.firewallContext(ctx, n.applied), n.applied.Listeners, n.access.runtime); e != nil {
			return fmt.Errorf("恢复已确认配置失败: %w", e)
		}
		n.network.finish(n.applied.Host)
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
	transport := &http.Transport{TLSClientConfig: config, IdleConnTimeout: 60 * time.Second, ForceAttemptHTTP2: true, DialContext: n.communication.counter.dial, MaxConnsPerHost: 6}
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
	n.communication.countPost(b, body)
	var compressed bool
	if pulse, ok := body.(spec.Pulse); ok {
		b, compressed = compressPulse(b, pulse)
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, n.managementOrigin()+"/api/v2/node/"+path, bytes.NewReader(b))
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", "application/json")
	if compressed {
		req.Header.Set("Content-Encoding", "gzip")
	}
	if path == "exchange" {
		req.Header.Set(spec.HoldHeader, "1")
	}
	stopSampling := n.sampleDuringRequest()
	defer stopSampling()
	n.managementRelay.request = time.Now()
	var managementLink atomic.Pointer[httptrace.GotConnInfo]
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		managementLink.Store(&info)
	}}))
	resp, e := n.client.Do(req)
	link := managementLink.Load()
	if e != nil {
		n.retireTimedOutLink(ctx, link, e)
		n.managementResult(e)
		return e
	}
	defer resp.Body.Close()
	if resp.TLS != nil && n.driver != nil {
		n.driver.RememberManagementPeer(req.URL.Hostname())
		if link != nil && link.Conn != nil && link.Conn.RemoteAddr() != nil {
			n.driver.RememberManagementPeer(link.Conn.RemoteAddr().String())
		}
	}
	n.communication.protocol = resp.Proto
	if path == "pulse" {
		if resp.StatusCode == http.StatusNoContent {
			n.managementResult(nil)
			return nil
		}
		if pulseReset(resp.StatusCode) {
			return errSnapshotRequired
		}
	}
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
	data, e := io.ReadAll(io.LimitReader(resp.Body, 64<<20+1))
	n.communication.counter.add(func(v *spec.ManagementBytes) { v.App.In += uint64(len(data)) })
	if e == nil {
		if len(data) > 64<<20 {
			e = errors.New("管理响应过大")
		} else {
			e = json.Unmarshal(data, dst)
		}
	}
	n.retireTimedOutLink(ctx, link, e)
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
	if n.network != nil {
		if err := n.network.setIdentity(n.auth.Pair); err != nil {
			return err
		}
	}
	n.local.registered()
	return n.transport()
}

func (n *Node) update(ctx context.Context, a spec.Assignment, dns *spec.AccessDNS) error {
	if a.Generation <= n.applied.Generation {
		return errors.New("拒绝旧版本")
	}
	if len(a.AccessGroups) > 0 && !n.negotiated(spec.AccessFeature) {
		return errors.New("控制器未协商入口访问控制")
	}
	if !n.compatibleAdmission(a.Listeners) {
		return errors.New("控制器不支持现有入口限制，请先升级控制器或按原策略停用线路")
	}
	for _, l := range a.Listeners {
		if l.NodeID != n.o.ID {
			return errors.New("收到属于其他节点的监听")
		}
	}
	if e := n.guardIngress(a.Listeners); e != nil {
		return e
	}
	nextAccess, err := prepareEntryAccess(a, dns)
	if err != nil {
		return err
	}
	disk, err := streamAssignment(a, n.auth.Pair.Key, true)
	if err != nil {
		return err
	}
	apply, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := n.driver.ApplyAccess(n.firewallContext(apply, a), a.Listeners, nextAccess.runtime); err != nil {
		return err
	}
	if e := n.saveWithAccess(disk, dns); e != nil {
		undo, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		return errors.Join(e, n.driver.ApplyAccess(n.firewallContext(undo, n.applied), n.applied.Listeners, n.access.runtime))
	}
	n.network.finish(a.Host)
	n.access = nextAccess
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
	n.discoverNetwork(false)
	st := spec.NodeStatus{ID: n.o.ID, Version: n.o.Version, Revision: n.applied.Revision, Drivers: n.networkDrivers(append(n.driver.Capabilities(), spec.RestartFeature)), Error: n.lastError, Interfaces: n.meter.names, RXRate: n.meter.rx, TXRate: n.meter.tx}
	if slices.Contains(n.features, spec.GOSTWireGuardFeature) {
		st.GOSTWGGrants = n.driver.GOSTWGGrants()
	}
	if slices.Contains(n.features, "limits-v1") {
		st.Limits = n.compatibleLimits(n.driver.LimitReport())
		st.Exits = n.driver.ExitStatus()
	}
	if e := n.driver.Health(); e != nil {
		st.Error = e.Error()
	}
	n.network.finish(n.applied.Host)
	// Meter failures are diagnostic only. They must not reject a valid listener.
	st.MeterError = metricError
	report := spec.Report{Status: st, Operation: n.applied.Operation, Applied: n.applied.Generation, Rejected: n.rejected}
	if send {
		var e error
		report.Batch, e = n.batch()
		if e == nil && report.Batch == nil {
			n.backlog, n.meter.business = false, false
		}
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
	n.admissionReport(&report)
	if n.negotiated(spec.AccessFeature) {
		report.AccessDigest = n.access.digest
	}
	n.managedWGReport(&report)
	n.sourceReport(&report)
	n.externalServiceReport(ctx, &report)
	if len(report.Status.Drivers) < spec.MaxNodeCapabilities {
		report.Status.Drivers = append(report.Status.Drivers, spec.CommunicationFeature)
	}
	n.healthReport(&report)
	n.carrierReport(&report)
	n.supportReport(&report)
	n.powerReport(&report, time.Now().UTC())
	n.ingressReport(&report)
	n.queueReport(&report, time.Now())
	if len(report.Status.Drivers) < spec.MaxNodeCapabilities {
		report.Status.Drivers = append(report.Status.Drivers, n.localPermissions())
	}
	n.communication.urgent = n.quotaUrgent(report.Status.Limits, time.Now())
	var reply spec.Reply
	if err := n.sendReport(ctx, report, &reply); err != nil {
		n.support.add("disconnect")
		n.support.online = false
		return false, err
	}
	n.local.heartbeat(st.Drivers, !reply.Diverged && st.Error == "")
	if reply.Diverged {
		if !n.diverged {
			n.support.add("diverged")
			log.Print("控制器版本与本机分歧，保留当前配置和待确认用量")
			n.observeReply(ctx, spec.Reply{})
			n.healthReply(ctx, spec.Reply{})
			n.carrierReply(ctx, spec.Reply{})
		}
		n.diverged = true
		return false, nil
	}
	n.diverged = false
	if err := n.acceptContinuity(reply, report.Queue); err != nil {
		return false, err
	}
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
	n.carrierReply(ctx, reply)
	n.supportReply(reply)
	if err := n.powerReply(ctx, reply, time.Now().UTC()); err != nil {
		return false, err
	}
	n.managementRelayReply(ctx, reply)
	n.ingressReply(reply)
	if reply.Plugin != nil && reply.Plugin.Command != nil || reply.Maintenance != nil && reply.Maintenance.ID != "" {
		n.communication.quick = true
	}
	if err := n.kernelReply(ctx, reply); err != nil {
		return false, err
	}
	if err := n.managedWGReply(reply); err != nil {
		return false, err
	}
	if err := n.admissionReply(reply); err != nil {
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
	n.healthReply(ctx, reply)
	if e := n.pluginReply(reply.Plugin); e != nil {
		log.Printf("插件任务处理失败 %v", e)
	}
	if reply.Ack != "" && report.Batch != nil && reply.Ack == report.Batch.ID {
		n.backlog = len(report.Batch.Usage) >= batchSize
		if err := n.confirmUsage(reply.Ack, time.Now()); err != nil {
			return false, err
		}
		var pending int
		if n.db.QueryRow("SELECT EXISTS(SELECT 1 FROM pending)").Scan(&pending) == nil {
			n.backlog = n.backlog || pending != 0
			n.meter.business = n.backlog
		}
	}
	if !slices.Equal(n.interfaces, reply.Interfaces) {
		if e := persist.Save(n.db, "interfaces", reply.Interfaces); e != nil {
			return false, e
		}
		n.interfaces = reply.Interfaces
	}
	if a := reply.Target; a != nil {
		if err := n.update(ctx, *a, reply.AccessDNS); err != nil {
			n.support.add("rejected")
			if n.rejected != a.Generation {
				n.communication.quick = true
			}
			n.rejected, n.lastError = a.Generation, err.Error()
			log.Printf("应用版本 %d 失败 %v", a.Revision, err)
			return false, nil
		}
		n.support.add("apply")
		n.rejected, n.lastError = 0, ""
		if receipt := n.communication.receipt; receipt != nil {
			receipt.Applied = time.Now().UnixMilli()
		}
		log.Printf("版本 %d 已生效，共 %d 个监听", a.Revision, len(a.Listeners))
		return true, nil
	}
	if err := n.accessReply(reply.AccessDNS); err != nil {
		return false, err
	}
	return false, n.maintain(ctx, reply)
}
func (n *Node) reportPeriod() time.Duration {
	if slices.ContainsFunc(n.applied.Listeners, func(l spec.Listener) bool { return l.Meter && l.Role == "entry" }) {
		return 10 * time.Second
	}
	return 30 * time.Second
}
